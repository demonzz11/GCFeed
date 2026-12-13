package test

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	search "GCFeed/internal/application/search"
	ds "GCFeed/internal/domain/search"
	video "GCFeed/internal/domain/video"
	cache "GCFeed/internal/infra/cache"
	cfg "GCFeed/internal/infra/config"
	feed "GCFeed/internal/infra/persistence/feed"
	keyword "GCFeed/internal/infra/persistence/search"
	store "GCFeed/internal/infra/persistence/semantic"
	videos "GCFeed/internal/infra/persistence/video"
)

// Inject a fixed ordering only. Revisions, content, authorization and snapshots
// still pass through real MySQL and Redis.
type fixedRecall struct {
	*store.Repository
	generation string
	calls      int
}

func (f *fixedRecall) Retrieve(ctx context.Context, text string, k int) ([]ds.Hit, string, error) {
	f.calls++
	return []ds.Hit{{VideoID: 15, Score: .94, Revision: 1}, {VideoID: 1, Score: .8, Revision: 1}, {VideoID: 4, Score: .12, Revision: 1}}, f.generation, nil
}

func TestHybridSnapshot(t *testing.T) {
	db := followingMySQL(t)
	redis := followingRedis(t)
	seedLessons(t, db)
	ctx := t.Context()
	c := cfg.DefaultSemantic()
	e := executor(t, db, c)
	for _, id := range []int64{1, 15, 4} {
		requireFollowingOK(t, e.Jobs.Ensure(ctx, id))
		_, err := e.Once(ctx)
		requireFollowingOK(t, err)
	}
	idx := &fixedRecall{Repository: store.New(db, c.Space()), generation: "first"}
	s := search.New(keyword.New(db), feed.New(db), cache.NewSearchSnapshots(redis), "private").WithIndex(idx)
	page := func(cursor string) search.SearchResult {
		p, err := s.SearchMode(ctx, "Redis", "user:371", cursor, 1, "hybrid")
		requireFollowingOK(t, err)
		if p.Actual != "hybrid_mock" || p.Model != c.Space().Version() || p.Index != "first" {
			t.Fatal(p)
		}
		return p
	}
	first := page("")
	if len(first.Items) != 1 || first.Items[0].VideoID != 15 || first.NextCursor == "" {
		t.Fatal(first)
	}
	idx.generation = "second"
	for _, test := range [][3]string{{"user:371", "keyword", "Redis"}, {"user:372", "hybrid", "Redis"}, {"user:371", "hybrid", "Go"}, {"user:371", "semantic", "Redis"}} {
		if _, err := s.SearchMode(ctx, test[2], test[0], first.NextCursor, 1, test[1]); err != ds.ErrCursor {
			t.Fatal("misbound cursor", err)
		}
	}
	got := []int64{15}
	for cur := first.NextCursor; cur != ""; {
		p := page(cur)
		if len(p.Items) != 1 || len(got) > 5 {
			t.Fatal(p)
		}
		got = append(got, p.Items[0].VideoID)
		cur = p.NextCursor
	}
	sorted := slices.Clone(got)
	slices.Sort(sorted)
	if !slices.Equal(sorted, []int64{1, 15, 16, 17, 24}) || idx.calls != 1 {
		t.Fatal(got, idx.calls)
	}
	nextConfig := c
	nextConfig.Revision = "v2"
	old := idx.Repository
	idx.Repository = store.New(db, nextConfig.Space())
	if _, err := s.SearchMode(ctx, "Redis", "user:371", first.NextCursor, 1, "hybrid"); err != ds.ErrExpired {
		t.Fatal("old model accepted")
	}
	idx.Repository = old
	requireFollowingOK(t, videos.New(db).UpdateStatus(ctx, &video.Video{ID: 1, Status: video.StatusOffline}))
	requireFollowingOK(t, videos.New(db).UpdateStatus(ctx, &video.Video{ID: 16, Status: video.StatusDeleted}))
	requireFollowingOK(t, db.Exec("UPDATE video SET title='changed' WHERE id=17").Error)
	p := page(first.NextCursor)
	if len(p.Items) != 1 || p.Items[0].VideoID != 24 || p.NextCursor != "" || idx.calls != 1 {
		t.Fatal(p)
	}
}

// Use the shared SQL ledger without making network calls. Only the reservation
// is under test here, so retain each charge just like an unknown outcome.
type budgetRecall struct {
	*store.Repository
	ledger store.Ledger
	cfg    cfg.SemanticConfig
}

func (b budgetRecall) Retrieve(ctx context.Context, _ string, _ int) ([]ds.Hit, string, error) {
	if err := b.ledger.Reserve(ctx, 1, b.cfg); err != nil {
		return nil, "", err
	}
	return nil, "generation", nil
}

func TestHybridConcurrentBudget(t *testing.T) {
	db := followingMySQL(t)
	seedLessons(t, db)
	c := cfg.DefaultSemantic()
	c.MaxCalls = 3
	index := budgetRecall{store.New(db, c.Space()), store.Ledger{DB: db}, c}
	h := ds.DefaultHybrid()
	h.KeywordTimeout = 5 * time.Second
	h.SemanticTimeout = 5 * time.Second
	s := search.New(keyword.New(db), feed.New(db), nil, "private").WithIndex(index).WithHybrid(h)
	start := make(chan struct{})
	var wg sync.WaitGroup
	var accepted, degraded atomic.Int32
	for range 12 {
		wg.Go(func() {
			<-start
			page, err := s.SearchMode(t.Context(), "Redis", "user:371", "", 20, "hybrid")
			if err != nil || len(page.Items) != 4 {
				t.Errorf("lost keyword results: %v %d", err, len(page.Items))
				return
			}
			switch {
			case page.Actual == "hybrid_mock" && page.Fallback == "" && page.Index == "generation":
				accepted.Add(1)
			case page.Actual == "keyword" && page.Fallback == "budget" && page.Model == "" && page.Index == "":
				degraded.Add(1)
			default:
				t.Errorf("wrong metadata: %+v", page)
			}
		})
	}
	close(start)
	wg.Wait()
	if accepted.Load() != 3 || degraded.Load() != 9 {
		t.Fatal(accepted.Load(), degraded.Load())
	}
}

func TestHybridDegradedSnapshot(t *testing.T) {
	db := followingMySQL(t)
	seedLessons(t, db)
	ctx := t.Context()
	s := search.New(keyword.New(db), feed.New(db), cache.NewSearchSnapshots(followingRedis(t)), "private")
	first, err := s.SearchMode(ctx, "Redis", "user:42", "", 1, "hybrid")
	requireFollowingOK(t, err)
	if first.Actual != "keyword" || first.Fallback != "disabled" || first.NextCursor == "" {
		t.Fatal(first)
	}
	// The model is available again, but page two must use the same degraded ranking.
	index := &fixedRecall{Repository: store.New(db, cfg.DefaultSemantic().Space()), generation: "new"}
	s.WithIndex(index)
	requireFollowingOK(t, db.Exec("UPDATE video SET description='edited' WHERE id IN (15,16,17,24) AND id<>?", first.Items[0].VideoID).Error)
	next, err := s.SearchMode(ctx, "Redis", "user:42", first.NextCursor, 10, "hybrid")
	requireFollowingOK(t, err)
	if next.Actual != "keyword" || next.Fallback != "disabled" || len(next.Items) != 0 || next.NextCursor != "" || index.calls != 0 {
		t.Fatal(next, index.calls)
	}
}
