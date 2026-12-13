//go:build hybrid_eval && semantic_smoke

package test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	app "GCFeed/internal/application/search"
	index "GCFeed/internal/application/semantic"
	emb "GCFeed/internal/domain/embedding"
	ds "GCFeed/internal/domain/search"
	sem "GCFeed/internal/domain/semantic"
	cache "GCFeed/internal/infra/cache"
	jwt "GCFeed/internal/infra/jwt"
	feed "GCFeed/internal/infra/persistence/feed"
	store "GCFeed/internal/infra/persistence/semantic"
	auth "GCFeed/internal/interfaces/http/middleware"
	handler "GCFeed/internal/interfaces/http/search"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Exactly one in-flight input is allowed. A failed attempt cannot be retried
// through this adapter. Replay is local to this test and never stores keys.
type trialQuery struct {
	sem.SemanticEmbedder
	mu        sync.Mutex
	text      string
	attempted bool
	result    sem.Result
	elapsed   time.Duration
}

func (p *trialQuery) Embed(ctx context.Context, k sem.Kind, texts []string) (sem.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if k != sem.Query || len(texts) != 1 || texts[0] != p.text || p.text == "" {
		return sem.Result{}, sem.Disabled
	}
	if !p.attempted {
		p.attempted = true
		start := time.Now()
		r, err := p.SemanticEmbedder.Embed(ctx, k, texts)
		p.elapsed = time.Since(start)
		if err != nil {
			return sem.Result{}, err
		}
		p.result = r
	}
	if len(p.result.Vectors) != 1 {
		return sem.Result{}, sem.InvalidResponse
	}
	r := p.result
	// Result.Validate normalizes vectors in place.
	r.Vectors = [][]float32{slices.Clone(r.Vectors[0])}
	return r, nil
}

// Test-only character feature baseline, never registered on the API router.
type trialHash struct {
	hash    emb.Vectorizer
	vectors map[int64][]float64
}

func (b trialHash) Retrieve(_ context.Context, q ds.Query, limit int) ([]ds.Hit, error) {
	vector := b.hash.Vectorize(q.Text)
	var matches []ds.Hit
	for vid, vec := range b.vectors {
		score, err := emb.CosineSimilarity(vector, vec)
		if err != nil {
			return nil, err
		}
		if score >= .20 {
			matches = append(matches, ds.Hit{VideoID: vid, Score: score})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Score == matches[j].Score {
			return matches[i].VideoID > matches[j].VideoID
		}
		return matches[i].Score > matches[j].Score
	})
	return matches[:min(limit, len(matches))], nil
}

type miniProfile struct {
	query    *trialQuery
	index    *index.Index
	servers  map[string]*httptest.Server
	out, raw *json.Encoder
}

func newMiniProfile(t *testing.T, db *gorm.DB, meter *recorder, kw ds.Retriever, b trialHash) *miniProfile {
	p := &miniProfile{query: &trialQuery{SemanticEmbedder: meter}, servers: map[string]*httptest.Server{}, out: outputEval(t, "http.jsonl"), raw: outputEval(t, "cosines.jsonl")}
	p.index = index.NewIndex(store.New(db, meter.Space()), p.query, 24, 1)
	requireFollowingOK(t, p.index.Refresh(t.Context()))
	client := followingRedis(t)
	manager, err := jwt.NewManager("mini-test-secret", "")
	requireFollowingOK(t, err)
	for arm, retriever := range map[string]ds.Retriever{"A": kw, "B": b} {
		s := app.New(retriever, feed.New(db), cache.NewSearchSnapshots(client), "mini-test-secret").WithIndex(p.index)
		g := gin.New()
		g.GET("/api/search/videos", auth.NewOptionalJWTAuth(manager), handler.New(s).Videos)
		srv := httptest.NewServer(g)
		t.Cleanup(srv.Close)
		p.servers[arm] = srv
	}
	return p
}

func (p *miniProfile) run(t *testing.T, id int, text string, a, b []ds.Hit) {
	p.query.mu.Lock()
	p.query.text, p.query.attempted, p.query.result = text, false, sem.Result{}
	p.query.mu.Unlock()
	mock := p.query.Space().Provider == "mock"
	request := func(arm, phase string, expected []ds.Hit) {
		srv := p.servers["A"]
		if arm == "B" {
			srv = p.servers["B"]
		}
		mode := map[string]string{"A": "keyword", "B": "keyword", "C": "semantic", "D": "hybrid"}[arm]
		req, err := http.NewRequestWithContext(t.Context(), "GET", srv.URL+"/api/search/videos?limit=24&mode="+mode+"&q="+url.QueryEscape(text), nil)
		requireFollowingOK(t, err)
		start := time.Now()
		res, err := srv.Client().Do(req)
		requireFollowingOK(t, err)
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		elapsed := time.Since(start)
		requireFollowingOK(t, err)
		var page struct {
			searchPage
			Actual string `json:"actual_mode"`
			Reason string `json:"fallback_reason"`
		}
		requireFollowingOK(t, json.Unmarshal(data, &page))
		actual := mode
		if mock && arm == "D" {
			actual = "hybrid_mock"
		}
		if res.StatusCode != http.StatusOK || page.Actual != actual || page.Reason != "" || page.More {
			t.Fatalf("trial rejected q%d %s: %d %s %s", id, arm, res.StatusCode, page.Actual, page.Reason)
		}
		if arm == "A" || arm == "B" {
			var ids []int64
			for _, h := range expected {
				ids = append(ids, h.VideoID)
			}
			if !slices.Equal(ids, page.ids()) {
				t.Fatal("retriever/HTTP mismatch", id, arm)
			}
		}
		row := map[string]any{"qid": id, "arm": arm, "phase": phase, "http_ns": elapsed.Nanoseconds(), "ids": page.ids(), "actual": page.Actual}
		if phase == "first_query" {
			p.query.mu.Lock()
			row["provider_ns"] = p.query.elapsed.Nanoseconds()
			row["tokens"] = p.query.result.Tokens
			row["request_id"] = p.query.result.RequestID
			p.query.mu.Unlock()
		}
		requireFollowingOK(t, p.out.Encode(row))
	}
	request("A", "normal", a)
	request("B", "normal", b)
	request("D", "first_query", nil)
	// Standalone mock mode intentionally does not apply a cosine floor.
	if !mock {
		request("C", "replay", nil)
	}
	request("D", "replay", nil)
}
