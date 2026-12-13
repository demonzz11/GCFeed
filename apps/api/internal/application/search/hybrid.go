package applicationsearch

import (
	"context"
	"errors"
	"strings"

	ds "GCFeed/internal/domain/search"
	sem "GCFeed/internal/domain/semantic"
)

type HybridRetriever struct {
	Keyword ds.Retriever
	Index   SemanticIndex
	Config  ds.HybridConfig
}

type recall struct {
	hits    []ds.Hit
	version string
	err     error
}

// Each lane has its own deadline. Buffered results also allow the caller
// to return promptly if a dependency finishes just after cancellation.
func launch(ctx context.Context, fn func(context.Context) recall) <-chan recall {
	ch := make(chan recall, 1)
	go func() {
		r := fn(ctx)
		if ctx.Err() != nil {
			r = recall{err: ctx.Err()}
		}
		ch <- r
	}()
	return ch
}

func waitLane(ctx context.Context, ch <-chan recall) recall {
	select {
	case r := <-ch:
		return r
	case <-ctx.Done():
		// The lane may have completed before the deadline while the other was running.
		select {
		case r := <-ch:
			return r
		default:
			return recall{err: ctx.Err()}
		}
	}
}

func (h HybridRetriever) Retrieve(ctx context.Context, text string, snap *ds.Snapshot) ([]ds.Hit, error) {
	c := h.Config
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	kwCtx, stopKW := context.WithTimeout(ctx, c.KeywordTimeout)
	defer stopKW()
	vecCtx, stopVec := context.WithTimeout(ctx, c.SemanticTimeout)
	defer stopVec()
	kw := launch(kwCtx, func(ctx context.Context) recall {
		q, err := ds.Parse(text)
		if err != nil {
			return recall{err: err}
		}
		q.WithHash = true
		hits, err := h.Keyword.Retrieve(ctx, q, c.KeywordK)
		return recall{hits: hits, err: err}
	})
	vec := launch(vecCtx, func(ctx context.Context) recall {
		if h.Index == nil {
			return recall{err: sem.Disabled}
		}
		hits, version, err := h.Index.Retrieve(ctx, strings.TrimSpace(text), c.SemanticK)
		return recall{hits: hits, version: version, err: err}
	})
	a, b := waitLane(kwCtx, kw), waitLane(vecCtx, vec)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	snap.Requested = "hybrid"
	if a.err != nil && b.err != nil {
		if errors.Is(a.err, ds.ErrInvalidQuery) {
			return nil, ds.ErrInvalidQuery
		}
		return nil, ds.ErrRecall
	}
	a.hits = a.hits[:min(len(a.hits), c.KeywordK)]
	if b.err != nil {
		snap.Actual = "keyword"
		snap.Fallback = string(sem.Class(b.err))
		if errors.Is(b.err, context.DeadlineExceeded) {
			snap.Fallback = "semantic_timeout"
		}
		return a.hits, nil
	}
	b.hits = ds.Filter(b.hits[:min(len(b.hits), c.SemanticK)], c.MinCosine)
	snap.Model, snap.Index = h.Index.Space().Version(), b.version
	mock := h.Index.Space().Provider == "mock"
	if a.err != nil {
		snap.Actual = "semantic"
		if mock {
			snap.Actual = "mock"
		}
		snap.Fallback = "keyword_error"
		if errors.Is(a.err, context.DeadlineExceeded) {
			snap.Fallback = "keyword_timeout"
		}
		if errors.Is(a.err, ds.ErrInvalidQuery) {
			snap.Fallback = "keyword_unsupported"
		}
		return b.hits, nil
	}
	snap.Actual = "hybrid"
	if mock {
		snap.Actual = "hybrid_mock"
	}
	return ds.Fuse(a.hits, b.hits, c), nil
}
