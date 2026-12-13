package applicationsemantic

import (
	search "GCFeed/internal/domain/search"
	sem "GCFeed/internal/domain/semantic"
	"container/heap"
	"context"
	"crypto/rand"
	"log"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type snapshot struct {
	entries map[int64]sem.Entry
	version string
	err     error
}

type Index struct {
	source   sem.Source
	provider sem.SemanticEmbedder
	capacity int
	slots    chan struct{}
	mu       sync.Mutex
	data     atomic.Pointer[snapshot]
}

func NewIndex(src sem.Source, p sem.SemanticEmbedder, capacity, parallel int) *Index {
	return &Index{source: src, provider: p, capacity: capacity, slots: make(chan struct{}, parallel)}
}

func (i *Index) Refresh(ctx context.Context) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.source.Space() != i.Space() {
		i.data.Store(&snapshot{err: sem.Invalid})
		return sem.Invalid
	}
	var prev map[int64]sem.Entry
	old := i.data.Load()
	if old != nil {
		prev = old.entries
	}
	next, err := i.source.Load(ctx, prev, i.capacity)
	if len(next) > i.capacity {
		err = sem.Capacity
	}
	if err != nil {
		i.data.Store(&snapshot{err: err})
		return err
	}
	version := rand.Text()
	if old != nil && len(next) == len(prev) && old.err == nil {
		same := true
		for id, e := range next {
			if p, ok := prev[id]; !ok || p.Revision != e.Revision || p.Hash != e.Hash {
				same = false
				break
			}
		}
		if same {
			version = old.version
		}
	}
	i.data.Store(&snapshot{entries: next, version: version})
	return nil
}

func (i *Index) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		refresh, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := i.Refresh(refresh)
		cancel()
		if err != nil {
			log.Printf("semantic refresh: %s", sem.Class(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (i *Index) Space() sem.Space { return i.provider.Space() }
func (i *Index) Current(ctx context.Context, ids []int64) (map[int64]uint64, error) {
	return i.source.Current(ctx, ids)
}

func (i *Index) Retrieve(ctx context.Context, text string, k int) ([]search.Hit, string, error) {
	select {
	case i.slots <- struct{}{}:
		defer func() { <-i.slots }()
	default:
		return nil, "", sem.Busy
	}
	if err := availability(i.data.Load()); err != nil {
		return nil, "", err
	}
	r, err := i.provider.Embed(ctx, sem.Query, []string{text})
	if err != nil {
		return nil, "", err
	}
	if err = r.Validate(i.Space(), 1); err != nil {
		return nil, "", err
	}
	// Do not pin a vector generation while waiting for remote I/O.
	snap := i.data.Load()
	if err := availability(snap); err != nil {
		return nil, "", err
	}
	hits, err := top(ctx, snap.entries, r.Vectors[0], k)
	return hits, snap.version, err
}

func availability(s *snapshot) error {
	if s == nil {
		return sem.NotReady
	}
	if s.err != nil {
		return s.err
	}
	if len(s.entries) == 0 {
		return sem.NotReady
	}
	return nil
}

type worstFirst []search.Hit

func (h worstFirst) Len() int           { return len(h) }
func (h worstFirst) Less(a, b int) bool { return better(h[b], h[a]) }
func (h worstFirst) Swap(a, b int)      { h[a], h[b] = h[b], h[a] }
func (h *worstFirst) Push(v any)        { *h = append(*h, v.(search.Hit)) }
func (h *worstFirst) Pop() any          { n := len(*h) - 1; v := (*h)[n]; *h = (*h)[:n]; return v }
func better(a, b search.Hit) bool {
	return a.Score > b.Score || a.Score == b.Score && a.VideoID > b.VideoID
}

func top(ctx context.Context, entries map[int64]sem.Entry, q []float32, k int) ([]search.Hit, error) {
	if k <= 0 {
		return nil, sem.Invalid
	}
	h := make(worstFirst, 0, min(k, len(entries)))
	for id, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(e.Vector) != len(q) {
			return nil, sem.InvalidResponse
		}
		var score float64
		for j, x := range q {
			score += float64(x) * float64(e.Vector[j])
		}
		hit := search.Hit{VideoID: id, Score: score, Revision: e.Revision}
		if len(h) < k {
			heap.Push(&h, hit)
		} else if better(hit, h[0]) {
			h[0] = hit
			heap.Fix(&h, 0)
		}
	}
	sort.Slice(h, func(a, b int) bool { return better(h[a], h[b]) })
	return h, nil
}
