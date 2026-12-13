package applicationsemantic

import (
	"context"
	"math/rand/v2"
	"slices"
	"sort"
	"sync"
	"testing"

	sem "GCFeed/internal/domain/semantic"
	cfg "GCFeed/internal/infra/config"
	provider "GCFeed/internal/infra/semantic"
)

func TestHeapReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 2))
	entries := map[int64]sem.Entry{}
	var ids []int64
	scores := map[int64]float64{}
	q := []float32{0.6, 0.8}
	for id := int64(1); id <= 1000; id++ {
		x := float32(rng.IntN(9) - 4)
		v, _ := sem.Unit([]float32{x, 1}, 2)
		entries[id] = sem.Entry{ID: id, Vector: v}
		ids = append(ids, id)
		scores[id] = float64(q[0])*float64(v[0]) + float64(q[1])*float64(v[1])
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := ids[i], ids[j]
		if scores[a] == scores[b] {
			return a > b
		}
		return scores[a] > scores[b]
	})
	for _, k := range []int{1, 17, 201, 1100} {
		hits, err := top(t.Context(), entries, q, k)
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, h := range hits {
			got = append(got, h.VideoID)
		}
		if !slices.Equal(got, ids[:min(k, len(ids))]) {
			t.Fatal("heap differs from full sort", k)
		}
	}
}

type changing struct{ generation uint64 }

func (s *changing) Space() sem.Space { c := cfg.DefaultSemantic(); c.Dimension = 64; return c.Space() }
func (s *changing) Load(_ context.Context, _ map[int64]sem.Entry, _ int) (map[int64]sem.Entry, error) {
	s.generation++
	v := make([]float32, 64)
	v[0] = 1
	return map[int64]sem.Entry{1: {Revision: s.generation, Vector: v}, 2: {Revision: s.generation, Vector: v}}, nil
}
func (s *changing) Current(context.Context, []int64) (map[int64]uint64, error) { return nil, nil }

func TestConcurrentSwitch(t *testing.T) {
	c := cfg.DefaultSemantic()
	c.Dimension = 64
	c.Concurrency = 4
	p, err := provider.New(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	idx := NewIndex(&changing{}, p, 2, 4)
	if err := idx.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 50 {
				hits, _, err := idx.Retrieve(t.Context(), "test", 2)
				if err != nil || len(hits) != 2 || hits[0].Revision != hits[1].Revision || hits[0].VideoID != 2 {
					t.Error("mixed snapshots", err)
					return
				}
			}
		})
	}
	for range 200 {
		if err := idx.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
}
