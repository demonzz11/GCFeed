package domainsearch

import (
	"math"
	"math/rand/v2"
	"sort"
	"testing"
)

func TestRRFReference(t *testing.T) {
	random := rand.New(rand.NewPCG(90, 10))
	for trial := range 100 {
		c := DefaultHybrid()
		c.KeywordWeight = float64(1 + trial%4)
		c.Constant = trial + 1
		lists := [2][]Hit{}
		for i := range lists {
			for range random.IntN(50) {
				lists[i] = append(lists[i], Hit{VideoID: int64(1 + random.IntN(25))})
			}
		}
		var reference []Hit
		for id := int64(1); id <= 25; id++ {
			score := 0.0
			for source, weight := range []float64{c.KeywordWeight, c.SemanticWeight} {
				for rank, hit := range lists[source] {
					if hit.VideoID == id {
						score += weight / float64(c.Constant+rank+1)
						break
					}
				}
			}
			if score > 0 {
				reference = append(reference, Hit{VideoID: id, Score: score})
			}
		}
		sort.SliceStable(reference, func(i, j int) bool {
			if reference[i].Score == reference[j].Score {
				return reference[i].VideoID > reference[j].VideoID
			}
			return reference[i].Score > reference[j].Score
		})
		actual := Fuse(lists[0], lists[1], c)
		if len(actual) != len(reference) {
			t.Fatal("duplicate or missing ID")
		}
		for i, h := range actual {
			if h.VideoID != reference[i].VideoID || math.Abs(h.Score-reference[i].Score) > 1e-12 {
				t.Fatal(trial, i, h, reference[i])
			}
		}
	}
	c := DefaultHybrid()
	tied := Fuse([]Hit{{VideoID: 1}}, []Hit{{VideoID: 2}}, c)
	if tied[0].VideoID != 2 {
		t.Fatal(tied)
	}
	c.MinCosine = math.NaN()
	if c.Validate() == nil {
		t.Fatal("invalid config")
	}
}
