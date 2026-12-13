package applicationsearch

import (
	ds "GCFeed/internal/domain/search"
	sem "GCFeed/internal/domain/semantic"
	"context"
	"errors"
	"testing"
	"time"
)

type keywordFunc func(context.Context, ds.Query, int) ([]ds.Hit, error)

func (f keywordFunc) Retrieve(ctx context.Context, q ds.Query, n int) ([]ds.Hit, error) {
	return f(ctx, q, n)
}

type vectorFunc func(context.Context, string, int) ([]ds.Hit, string, error)

func (f vectorFunc) Retrieve(ctx context.Context, q string, n int) ([]ds.Hit, string, error) {
	return f(ctx, q, n)
}
func (vectorFunc) Space() sem.Space                                           { return sem.Space{Provider: "mock", Model: "fake", Dimension: 64} }
func (vectorFunc) Current(context.Context, []int64) (map[int64]uint64, error) { panic("unused") }

func TestHybridLanes(t *testing.T) {
	for _, tc := range []struct {
		kw, vec, actual, reason string
		n                       int
	}{
		{"ok", "ok", "hybrid_mock", "", 2}, {"empty", "low", "hybrid_mock", "", 0}, {"ok", "low", "hybrid_mock", "", 1},
		{"timeout", "ok", "mock", "keyword_timeout", 1}, {"error", "ok", "mock", "keyword_error", 1},
		{"ok", "timeout", "keyword", "semantic_timeout", 1}, {"ok", "budget", "keyword", "budget", 1},
		{"error", "budget", "", "", 0},
	} {
		t.Run(tc.kw+"-"+tc.vec, func(t *testing.T) {
			c := ds.DefaultHybrid()
			c.KeywordTimeout = 150 * time.Millisecond
			c.SemanticTimeout = 150 * time.Millisecond
			c.KeywordK = 11
			c.SemanticK = 12
			started := make(chan struct{}, 2)
			barrier := make(chan struct{})
			go func() { <-started; <-started; close(barrier) }()
			wait := func(ctx context.Context) {
				started <- struct{}{}
				select {
				case <-ctx.Done():
				case <-barrier:
				}
			}
			h := HybridRetriever{Config: c, Keyword: keywordFunc(func(ctx context.Context, q ds.Query, n int) ([]ds.Hit, error) {
				wait(ctx)
				if !q.WithHash || n != 11 {
					t.Error("wrong keyword limit")
				}
				switch tc.kw {
				case "empty":
					return nil, nil
				case "error":
					return nil, errors.New("db")
				case "timeout":
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return []ds.Hit{{VideoID: 1, TextHash: "hash"}}, nil
			}), Index: vectorFunc(func(ctx context.Context, q string, n int) ([]ds.Hit, string, error) {
				wait(ctx)
				if n != 12 {
					t.Error("wrong semantic limit")
				}
				switch tc.vec {
				case "budget":
					return nil, "", sem.Budget
				case "timeout":
					<-ctx.Done()
					return nil, "", ctx.Err()
				case "low":
					return []ds.Hit{{VideoID: 2, Score: 0.1}}, "v", nil
				}
				return []ds.Hit{{VideoID: 2, Score: 0.8, Revision: 1}}, "v", nil
			})}
			var snap ds.Snapshot
			hits, err := h.Retrieve(t.Context(), "Go", &snap)
			if tc.actual == "" {
				if err != ds.ErrRecall {
					t.Fatal(err)
				}
				return
			}
			if err != nil || len(hits) != tc.n || snap.Actual != tc.actual || snap.Fallback != tc.reason {
				t.Fatal(err, hits, snap)
			}
		})
	}
}
