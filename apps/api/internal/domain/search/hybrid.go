package domainsearch

import (
	"errors"
	"math"
	"sort"
	"time"
)

type HybridConfig struct {
	KeywordK        int           `yaml:"keyword_k"`
	SemanticK       int           `yaml:"semantic_k"`
	KeywordTimeout  time.Duration `yaml:"keyword_timeout"`
	SemanticTimeout time.Duration `yaml:"semantic_timeout"`
	KeywordWeight   float64       `yaml:"keyword_weight"`
	SemanticWeight  float64       `yaml:"semantic_weight"`
	Constant        int           `yaml:"rrf_constant"`
	MinCosine       float64       `yaml:"min_cosine"`
}

func DefaultHybrid() HybridConfig {
	return HybridConfig{KeywordK: 50, SemanticK: 50, KeywordTimeout: 300 * time.Millisecond,
		SemanticTimeout: 3 * time.Second, KeywordWeight: 1, SemanticWeight: 1, Constant: 60, MinCosine: 0.45}
}

func (c HybridConfig) Validate() error {
	if !(c.KeywordK >= 1 && c.KeywordK <= MaxCandidates && c.SemanticK >= 1 && c.SemanticK <= MaxCandidates &&
		c.KeywordWeight > 0 && c.KeywordWeight <= 100 && c.SemanticWeight > 0 && c.SemanticWeight <= 100 &&
		c.Constant >= 1 && c.Constant <= 10000 && c.MinCosine >= 0 && c.MinCosine <= 1 &&
		c.KeywordTimeout > 0 && c.KeywordTimeout <= 30*time.Second && c.SemanticTimeout > 0 && c.SemanticTimeout <= 30*time.Second) {
		return errors.New("invalid hybrid retrieval limits, weights or cosine floor")
	}
	return nil
}

// Filter before the rank transform. A low similarity cannot be rescued just
// because a vector happens to be first in a small corpus.
func Filter(hits []Hit, minCosine float64) []Hit {
	out := make([]Hit, 0, len(hits))
	for _, h := range hits {
		if h.Score >= minCosine && !math.IsInf(h.Score, 0) {
			out = append(out, h)
		}
	}
	return out
}

// Fuse uses one-based ranks. Each source contributes at most once per ID.
// Retain both pieces of provenance so pagination can validate the ranked text.
func Fuse(keyword, semantic []Hit, c HybridConfig) []Hit {
	scores := make(map[int64]Hit, len(keyword)+len(semantic))
	add := func(list []Hit, weight float64) {
		seen := make(map[int64]bool, len(list))
		for i, h := range list {
			if seen[h.VideoID] {
				continue
			}
			seen[h.VideoID] = true
			value := scores[h.VideoID]
			value.VideoID = h.VideoID
			value.Score += weight / float64(c.Constant+i+1)
			if h.Revision != 0 {
				value.Revision = h.Revision
			}
			if h.TextHash != "" {
				value.TextHash = h.TextHash
			}
			scores[h.VideoID] = value
		}
	}
	add(keyword, c.KeywordWeight)
	add(semantic, c.SemanticWeight)
	out := make([]Hit, 0, len(scores))
	for _, hit := range scores {
		out = append(out, hit)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score == out[j].Score {
			return out[i].VideoID > out[j].VideoID
		}
		return out[i].Score > out[j].Score
	})
	return out
}
