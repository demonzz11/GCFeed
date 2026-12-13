package test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	embed "GCFeed/internal/application/embedding"
	search "GCFeed/internal/application/search"
	app "GCFeed/internal/application/semantic"
	av "GCFeed/internal/application/video"
	sem "GCFeed/internal/domain/semantic"
	video "GCFeed/internal/domain/video"
	cache "GCFeed/internal/infra/cache"
	cfg "GCFeed/internal/infra/config"
	mq "GCFeed/internal/infra/mq"
	vectors "GCFeed/internal/infra/persistence/embedding"
	feed "GCFeed/internal/infra/persistence/feed"
	keyword "GCFeed/internal/infra/persistence/search"
	store "GCFeed/internal/infra/persistence/semantic"
	videos "GCFeed/internal/infra/persistence/video"
	provider "GCFeed/internal/infra/semantic"
	router "GCFeed/internal/interfaces/http/router"
	api "GCFeed/internal/interfaces/http/search"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

func indexTask(t *testing.T, db *gorm.DB, id int64, version string) store.Task {
	t.Helper()
	var row store.Task
	requireFollowingOK(t, db.Where("video_id=? AND model_version=?", id, version).Take(&row).Error)
	return row
}

func executor(t *testing.T, db *gorm.DB, c cfg.SemanticConfig) app.Executor {
	t.Helper()
	p, err := provider.New(c, nil)
	requireFollowingOK(t, err)
	return app.Executor{Config: c, Jobs: store.New(db, c.Space()), Provider: p}
}

func TestSemanticDelivery(t *testing.T) {
	db := followingMySQL(t)
	c := cfg.DefaultSemantic()
	e := executor(t, db, c)
	b := brokerConfig(t)
	broker, err := mq.NewRabbitMQ(b)
	requireFollowingOK(t, err)
	defer broker.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := embed.NewVideoEmbeddingWorker(embed.New(vectors.New(db), nil), nil).WithTasks(e.Jobs)
	handler := av.PublishedOnly(videos.New(db), w.HandleVideoPublished)
	done := make(chan error, 4)
	// A failed durable task write must NACK. Remove the fault before retry.
	requireFollowingOK(t, db.Exec("CREATE TRIGGER reject_task BEFORE INSERT ON video_index_task FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test fault'").Error)
	var attempts atomic.Int32
	requireFollowingOK(t, broker.ConsumeVideoPublishedForEmbedding(ctx, func(ctx context.Context, event *av.PublishedEvent) error {
		err := handler(ctx, event)
		if attempts.Add(1) == 1 {
			if fault := db.Exec("DROP TRIGGER reject_task").Error; fault != nil {
				done <- fault
			}
		}
		select {
		case done <- err:
		case <-ctx.Done():
		}
		return err
	}))
	id := createOutboxVideo(t, db, 7, "index")
	dispatch(t, testRelay(t, db, b), 2)
	for i := range 2 {
		select {
		case err := <-done:
			if (err != nil) != (i == 0) {
				t.Fatalf("delivery %d: %v", i, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("delivery timeout")
		}
	}
	if row := indexTask(t, db, id, c.Space().Version()); row.Status != sem.Pending || row.Attempts != 0 {
		t.Fatal(row)
	}
	ok, err := e.Once(ctx)
	requireFollowingOK(t, err)
	if !ok {
		t.Fatal("not processed")
	}
	requireFollowingOK(t, handler(ctx, &av.PublishedEvent{VideoID: id, AuthorID: 7, Title: "test", Description: "text"}))
	if row := indexTask(t, db, id, c.Space().Version()); row.Status != sem.Ready || row.ContentRevision != 1 || row.Attempts != 1 {
		t.Fatal(row)
	}
	c.Revision = "v2"
	e2 := executor(t, db, c)
	requireFollowingOK(t, e2.Jobs.Ensure(ctx, id))
	_, err = e2.Once(ctx)
	requireFollowingOK(t, err)
	var models []string
	requireFollowingOK(t, db.Table("video_embedding").Where("video_id=?", id).Pluck("model", &models).Error)
	if len(models) != 3 || !slices.Contains(models, "hash-ngram-v1") || !slices.Contains(models, c.Space().Version()) || !slices.Contains(models, e.Provider.Space().Version()) {
		t.Fatal(models)
	}
}

func TestSemanticLeaseAndFencing(t *testing.T) {
	db := followingMySQL(t)
	c := cfg.DefaultSemantic()
	ctx := t.Context()
	id := createOutboxVideo(t, db, 7, "lease")
	e := executor(t, db, c)
	jobs := e.Jobs
	version := c.Space().Version()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := jobs.Ensure(ctx, id); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	claim := func() *sem.Job {
		j, err := jobs.Claim(ctx, c.Lease, 5)
		requireFollowingOK(t, err)
		if j == nil {
			t.Fatal("missing claim")
		}
		return j
	}
	old := claim()
	requireFollowingOK(t, db.Exec("UPDATE video_index_task SET lease_until=NOW(3)-INTERVAL 1 SECOND").Error)
	newer := claim()
	v := make([]float32, c.Dimension)
	v[0] = 1
	if old.Token == newer.Token || newer.Attempts != 2 || jobs.Complete(ctx, old, v) != sem.Stale {
		t.Fatal("stale lease")
	}
	requireFollowingOK(t, db.Exec("UPDATE video SET title='new text' WHERE id=?", id).Error)
	if jobs.Complete(ctx, newer, v) != sem.Stale {
		t.Fatal("old text committed")
	}
	current := claim()
	if current.Revision != 2 || current.Hash == old.Hash || current.Attempts != 1 {
		t.Fatal(current)
	}
	requireFollowingOK(t, db.Exec("CREATE TRIGGER reject_vector BEFORE INSERT ON video_embedding FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test fault'").Error)
	if jobs.Complete(ctx, current, v) == nil || indexTask(t, db, id, version).Status != sem.Processing {
		t.Fatal("non-atomic READY")
	}
	requireFollowingOK(t, db.Exec("DROP TRIGGER reject_vector").Error)
	requireFollowingOK(t, jobs.Complete(ctx, current, v))
	if jobs.Complete(ctx, newer, v) != sem.Stale || indexTask(t, db, id, version).Status != sem.Ready {
		t.Fatal("old task overwrote READY")
	}
	requireFollowingOK(t, db.Exec("UPDATE video SET description='edit'").Error)
	requireFollowingOK(t, jobs.Ensure(ctx, id))
	j := claim()
	requireFollowingOK(t, videos.New(db).UpdateStatus(ctx, &video.Video{ID: id, Status: video.StatusDeleted}))
	if jobs.Complete(ctx, j, v) != sem.Stale {
		t.Fatal("deleted video")
	}
	requireFollowingOK(t, jobs.Ensure(ctx, id))
	if indexTask(t, db, id, version).Status != sem.Deleted {
		t.Fatal("resurrected")
	}
}

type faultProvider struct {
	sem.SemanticEmbedder
	err   error
	calls int
}

func (f *faultProvider) Embed(ctx context.Context, k sem.Kind, txt []string) (sem.Result, error) {
	f.calls++
	if f.err != nil {
		return sem.Result{}, f.err
	}
	return f.SemanticEmbedder.Embed(ctx, k, txt)
}

func TestSemanticRecovery(t *testing.T) {
	db := followingMySQL(t)
	ctx := t.Context()
	c := cfg.DefaultSemantic()
	e := executor(t, db, c)
	f := &faultProvider{SemanticEmbedder: e.Provider}
	e.Provider = f
	id := createOutboxVideo(t, db, 1, "retry")
	requireFollowingOK(t, e.Jobs.Ensure(ctx, id))
	for _, failure := range []error{context.DeadlineExceeded, sem.Throttled} {
		f.err = failure
		if _, err := e.Once(ctx); !errors.Is(err, failure) {
			t.Fatal(err)
		}
		row := indexTask(t, db, id, c.Space().Version())
		if row.Status != sem.Pending || row.NextRetryAt == nil || row.LastError != string(sem.Class(failure)) {
			t.Fatal(row)
		}
		if j, err := e.Jobs.Claim(ctx, c.Lease, 5); j != nil || err != nil {
			t.Fatal("backoff ignored")
		}
		requireFollowingOK(t, db.Exec("UPDATE video_index_task SET next_retry_at=NOW(3)").Error)
	}
	f.err = nil
	_, err := e.Once(ctx)
	requireFollowingOK(t, err)
	if row := indexTask(t, db, id, c.Space().Version()); row.Status != sem.Ready || row.Attempts != 3 {
		t.Fatal(row)
	}
	id = createOutboxVideo(t, db, 1, "auth")
	requireFollowingOK(t, e.Jobs.Ensure(ctx, id))
	f.err = sem.Authentication
	if _, err := e.Once(ctx); err != sem.Authentication {
		t.Fatal(err)
	}
	requireFollowingOK(t, e.Jobs.Ensure(ctx, id))
	if row := indexTask(t, db, id, c.Space().Version()); row.Status != sem.Failed || row.Attempts != 1 {
		t.Fatal(row)
	}
}

func TestSemanticBudget(t *testing.T) {
	db := followingMySQL(t)
	c := cfg.DefaultSemantic()
	ctx := t.Context()
	var wg sync.WaitGroup
	var admitted atomic.Int64
	c.MaxMicroCNY = 3 * store.Cost(sem.MaxTokens, c.PricePerK)
	for range 20 {
		wg.Go(func() {
			ledger := store.Ledger{DB: db.Session(&gorm.Session{NewDB: true})}
			if err := ledger.Reserve(ctx, 1, c); err == nil {
				admitted.Add(1)
			} else if err != sem.Budget {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if admitted.Load() != 3 {
		t.Fatal(admitted.Load())
	}
	l := store.Ledger{DB: db}
	requireFollowingOK(t, l.Settle(ctx, 1, 20, c))
	var row store.Budget
	requireFollowingOK(t, db.First(&row).Error)
	if row.Calls != 3 || row.Tokens != 2*sem.MaxTokens+20 || row.MicroCNY != 8202 {
		t.Fatal(row)
	}
	c.MaxMicroCNY = 100000
	c.MaxCalls = 3
	if l.Reserve(ctx, 1, c) != sem.Budget {
		t.Fatal("call cap")
	}
	c.MaxCalls = 100
	c.MaxTokens = row.Tokens + 10
	if l.Reserve(ctx, 1, c) != sem.Budget {
		t.Fatal("token cap")
	}
	c.MaxTokens = 100000
	requireFollowingOK(t, db.Exec("UPDATE semantic_budget SET paused=1 WHERE id=1").Error)
	if l.Reserve(ctx, 1, c) != sem.Budget {
		t.Fatal("manual pause")
	}
}

func TestSemanticSearch(t *testing.T) {
	db := followingMySQL(t)
	client := followingRedis(t)
	ctx := t.Context()
	seedLessons(t, db)
	c := cfg.DefaultSemantic()
	e := executor(t, db, c)
	src := store.New(db, c.Space())
	f := &faultProvider{SemanticEmbedder: e.Provider}
	idx := app.NewIndex(src, f, 24, 2)
	svc := search.New(keyword.New(db), feed.New(db), cache.NewSearchSnapshots(client), "test").WithIndex(idx)
	g := gin.New()
	g.GET("/api/search/videos", api.New(svc).Videos)
	var cookie *http.Cookie
	type page struct {
		searchPage
		Actual  string `json:"actual_mode"`
		Version string `json:"model_version"`
		Index   string `json:"index_version"`
		Reason  string `json:"fallback_reason"`
	}
	get := func(mode, cursor string, code int) page {
		path := fmt.Sprintf("/api/search/videos?mode=%s&q=Redis&limit=2&cursor=%s", mode, url.QueryEscape(cursor))
		req := httptest.NewRequest("GET", path, nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, req)
		requireStatus(t, w, code)
		if cs := w.Result().Cookies(); len(cs) > 0 {
			cookie = cs[0]
		}
		var out page
		if code == 200 {
			decodeJSON(t, w, &out)
		}
		return out
	}
	get("unknown", "", 400)
	if p := get("semantic", "", 200); p.Actual != "keyword" || p.Reason != "not_ready" || len(p.Items) != 2 {
		t.Fatal(p)
	}
	for id := int64(1); id <= 24; id++ {
		requireFollowingOK(t, src.Ensure(ctx, id))
		_, err := e.Once(ctx)
		requireFollowingOK(t, err)
	}
	requireFollowingOK(t, idx.Refresh(ctx))
	first := get("semantic", "", 200)
	if first.Actual != "mock" || first.Version != c.Space().Version() || first.Index == "" || !first.More {
		t.Fatal(first)
	}
	get("keyword", first.Cursor, 400)
	next := get("semantic", first.Cursor, 200)
	if next.Index != first.Index || f.calls != 1 {
		t.Fatal("recomputed query")
	}
	requireFollowingOK(t, videos.New(db).UpdateStatus(ctx, &video.Video{ID: next.Items[0].ID, Status: video.StatusOffline}))
	requireFollowingOK(t, db.Exec("UPDATE video SET title='edit' WHERE id=?", next.Items[1].ID).Error)
	after := get("semantic", first.Cursor, 200)
	for _, id := range after.ids() {
		if slices.Contains(next.ids(), id) {
			t.Fatal("stale row returned")
		}
	}
	if len(after.Items) != 2 {
		t.Fatal("no refill")
	}
	requireFollowingOK(t, src.Ensure(ctx, next.Items[1].ID))
	_, err := e.Once(ctx)
	requireFollowingOK(t, err)
	requireFollowingOK(t, idx.Refresh(ctx))
	changed := get("semantic", "", 200)
	if changed.Index == first.Index {
		t.Fatal("no snapshot switch")
	}
	hits, _, err := idx.Retrieve(ctx, "Redis", 24)
	requireFollowingOK(t, err)
	if len(hits) != 23 {
		t.Fatal(len(hits))
	}
	for _, hit := range hits {
		if hit.VideoID == next.Items[0].ID || hit.VideoID == next.Items[1].ID && hit.Revision != 2 {
			t.Fatal(hit)
		}
	}
	for _, failure := range []sem.Failure{sem.Budget, sem.Throttled, sem.Transient} {
		f.err = failure
		p := get("semantic", "", 200)
		if p.Actual != "keyword" || p.Reason != string(failure) || !p.More {
			t.Fatal(p)
		}
		f.err = nil
		if get("semantic", p.Cursor, 200).Actual != "keyword" {
			t.Fatal("fallback switched mid-page")
		}
	}
	other := c.Space()
	other.Revision = "v3"
	if err := app.NewIndex(store.New(db, other), f, 24, 1).Refresh(ctx); err != sem.Invalid {
		t.Fatal("mixed models accepted")
	}
	tiny := app.NewIndex(src, f, 2, 2)
	if tiny.Refresh(ctx) != sem.Capacity {
		t.Fatal("silent truncation")
	}
	if _, _, err := tiny.Retrieve(ctx, "Redis", 2); err != sem.Capacity {
		t.Fatal(err)
	}
	dead := redis.NewClient(&redis.Options{Addr: client.Options().Addr})
	requireFollowingOK(t, dead.Close())
	down := search.New(keyword.New(db), feed.New(db), cache.NewSearchSnapshots(dead), "test").WithIndex(idx)
	p, err := down.SearchMode(ctx, "Redis", "guest:x", "", 2, "semantic")
	requireFollowingOK(t, err)
	if len(p.Items) != 2 || !p.PagingUnavailable || p.NextCursor != "" || p.Actual != "mock" {
		t.Fatal("Redis outage")
	}
}

func TestSemanticStartup(t *testing.T) {
	db := followingMySQL(t)
	client := followingRedis(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	conf := cfg.Config{Semantic: cfg.DefaultSemantic()}
	conf.JWT.Secret = "in-process-test"
	conf.Redis.Addr = client.Options().Addr
	conf.Redis.DB = 15
	conf.Semantic.Search = true
	conf.Semantic.Indexing = true
	conf.Semantic.Refresh = time.Second
	e := executor(t, db, conf.Semantic)
	id := createOutboxVideo(t, db, 1, "startup")
	requireFollowingOK(t, e.Jobs.Ensure(ctx, id))
	_, err := e.Once(ctx)
	requireFollowingOK(t, err)
	sqlDB, err := db.DB()
	requireFollowingOK(t, err)
	g := gin.New()
	requireFollowingOK(t, router.RegisterContext(ctx, g, &conf, sqlDB))
	check := func(mode string) {
		deadline := time.Now().Add(4 * time.Second)
		for {
			w := performJSONRequest(g, "GET", "/api/search/videos?q=test&mode=semantic", "", "")
			requireStatus(t, w, 200)
			var result struct {
				Actual string `json:"actual_mode"`
				searchPage
			}
			decodeJSON(t, w, &result)
			if result.Actual == mode {
				if mode == "mock" && !slices.Equal(result.ids(), []int64{id}) {
					t.Fatal(result)
				}
				if mode == "keyword" && len(result.Items) != 0 {
					t.Fatal(result)
				}
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("no background refresh", result)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	check("mock")
	requireFollowingOK(t, videos.New(db).UpdateStatus(ctx, &video.Video{ID: id, Status: video.StatusDeleted}))
	check("keyword")
}
