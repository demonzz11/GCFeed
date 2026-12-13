//go:build hybrid_eval && semantic_smoke

package test

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	app "GCFeed/internal/application/search"
	emb "GCFeed/internal/domain/embedding"
	ds "GCFeed/internal/domain/search"
	video "GCFeed/internal/domain/video"
	store "GCFeed/internal/infra/persistence/search"
	videos "GCFeed/internal/infra/persistence/video"
)

const evalDir = "../../../docs/benchmarks/hybrid/"

type measurement struct {
	Round, QID      int
	Arm, Status     string
	Nanoseconds     int64
	Covered, Corpus int
	IDs             []int64
	Scores          []float64
}

func outputEval(t *testing.T, name string) *json.Encoder {
	t.Helper()
	dir := os.Getenv("GCFEED_HYBRID_OUT")
	if !filepath.IsAbs(dir) {
		t.Fatal("absolute empty result directory required")
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	requireFollowingOK(t, err)
	t.Cleanup(func() { requireFollowingOK(t, f.Close()) })
	return json.NewEncoder(f)
}

// Observe C inside D. The D timer includes both lanes. In profiling mode
// both arms reuse the vector from the first full HTTP request.
type capturedIndex struct {
	app.SemanticIndex
	hits    []ds.Hit
	elapsed time.Duration
}

func (c *capturedIndex) Retrieve(ctx context.Context, q string, k int) ([]ds.Hit, string, error) {
	start := time.Now()
	hits, v, err := c.SemanticIndex.Retrieve(ctx, q, k)
	c.elapsed = time.Since(start)
	c.hits = hits
	return hits, v, err
}

func TestHybridEvaluation(t *testing.T) {
	mode := os.Getenv("GCFEED_HYBRID_EVAL")
	if mode != "offline" && mode != "mock-24" && mode != "paid-24" {
		t.Fatal("run scripts/eval-hybrid.sh")
	}
	mini := mode != "offline"
	data, err := os.ReadFile(evalDir + "queries.tsv")
	requireFollowingOK(t, err)
	if fmt.Sprintf("%x", sha256.Sum256(data)) != "b41d12bee45b423b77cdd7c554d71a08067458510231360738c703a4633e04ca" {
		t.Fatal("query manifest changed")
	}
	reader := csv.NewReader(strings.NewReader(string(data)))
	reader.Comma = '\t'
	qs, err := reader.ReadAll()
	requireFollowingOK(t, err)
	ctx := t.Context()
	db := followingMySQL(t)
	seedLessons(t, db)
	if !mini {
		for _, row := range searchRows(t, "../hybrid/extra") {
			id, err := strconv.ParseInt(row[0], 10, 64)
			requireFollowingOK(t, err)
			at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			requireFollowingOK(t, db.Create(&videos.VideoModel{ID: id, AuthorID: 7, Title: row[1], Description: row[2], PublishedAt: &at}).Error)
		}
	}
	var corpus []videos.VideoModel
	requireFollowingOK(t, db.Where("status=? AND published_at IS NOT NULL", video.StatusPublished).Order("id").Find(&corpus).Error)
	n := len(corpus)
	if mini && n != 24 || !mini && n != 32 {
		t.Fatal("wrong corpus size")
	}
	kw := store.New(db)
	hash := emb.NewHashNgramVectorizer()
	vectors := map[int64][]float64{}
	covered := 0
	token := regexp.MustCompile(`[a-zA-Z0-9]+(?:\+\+|#)?|[\p{Han}]+`)
	for _, v := range corpus {
		vec := hash.Vectorize(emb.BuildVideoText(v.Title, v.Description))
		sim, err := emb.CosineSimilarity(vec, vec)
		requireFollowingOK(t, err)
		if sim > .99 {
			vectors[v.ID] = vec
		}
		// Index coverage probe only. Do not use labels or modify the rankings.
		for _, text := range token.FindAllString(v.Title, -1) {
			q, err := ds.Parse(text)
			if err != nil {
				continue
			}
			hits, err := kw.Retrieve(ctx, q, n)
			requireFollowingOK(t, err)
			found := false
			for _, h := range hits {
				if h.VideoID == v.ID {
					found = true
					break
				}
			}
			if found {
				covered++
				break
			}
		}
	}
	if covered != n || len(vectors) != n {
		t.Fatalf("incomplete indexes keyword=%d hash=%d corpus=%d", covered, len(vectors), n)
	}
	out := outputEval(t, mode+".jsonl")
	config := ds.DefaultHybrid()
	rounds := 5
	var index *capturedIndex
	var meter *recorder
	var profile *miniProfile
	baseline := trialHash{hash, vectors}
	if mini {
		usage := outputEval(t, mode+"-usage.json")
		idx, rec := lessonTrial(t, db, mode == "paid-24")
		meter = rec
		if os.Getenv("GCFEED_MINI_PROFILE") == "1" {
			profile = newMiniProfile(t, db, meter, kw, baseline)
			idx = profile.index
		}
		index = &capturedIndex{SemanticIndex: idx}
		rounds = 1
		defer func() {
			rec.mu.Lock()
			defer rec.mu.Unlock()
			requireFollowingOK(t, usage.Encode(map[string]any{"model": rec.Space().Version(), "calls": rec.calls, "known_tokens": rec.tokens, "known_estimate_micro_cny": rec.cost, "unknown_or_mock": rec.unknown}))
		}()
	}
	for round := 1; round <= rounds; round++ {
		for _, row := range qs[1:] {
			id, err := strconv.Atoi(row[0])
			requireFollowingOK(t, err)
			if mini && id != 1 && id != 16 && id != 22 && (id < 34 || id > 39) {
				continue
			}
			raw := row[3]
			record := func(arm string, hits []ds.Hit, latency time.Duration, status string) {
				sample := measurement{Round: round, QID: id, Arm: arm, Status: status, Nanoseconds: latency.Nanoseconds(), Corpus: n, Covered: n, IDs: []int64{}, Scores: []float64{}}
				for _, h := range hits {
					if h.VideoID < 1 || h.VideoID > int64(n) {
						t.Fatal("out-of-scope candidate")
					}
					sample.IDs = append(sample.IDs, h.VideoID)
					sample.Scores = append(sample.Scores, h.Score)
				}
				requireFollowingOK(t, out.Encode(sample))
			}
			start := time.Now()
			var keyword []ds.Hit
			q, err := ds.Parse(raw)
			if err != nil {
				record("A", nil, time.Since(start), "unsupported")
			} else {
				keyword, err = kw.Retrieve(ctx, q, config.KeywordK)
				requireFollowingOK(t, err)
				record("A", keyword, time.Since(start), "ok")
			}
			start = time.Now()
			matches, err := baseline.Retrieve(ctx, ds.Query{Text: raw}, n)
			requireFollowingOK(t, err)
			record("B", matches, time.Since(start), "ok")
			if !mini {
				continue
			}
			if profile != nil {
				profile.run(t, id, raw, keyword, matches)
			}
			h := app.HybridRetriever{Keyword: kw, Index: index, Config: config}
			var snap ds.Snapshot
			start = time.Now()
			fused, err := h.Retrieve(ctx, raw, &snap)
			elapsed := time.Since(start)
			requireFollowingOK(t, err)
			if snap.Fallback != "" {
				t.Fatalf("trial stopped on degraded retrieval: %s", snap.Fallback)
			}
			if len(index.hits) != n {
				t.Fatal("incomplete vector coverage")
			}
			if profile != nil {
				// Keep pre-filter scores for diagnosing threshold losses without
				// reissuing a query or exposing raw embeddings.
				requireFollowingOK(t, profile.raw.Encode(map[string]any{"qid": id, "model": snap.Model, "hits": index.hits}))
			}
			start = time.Now()
			semantic := ds.Filter(index.hits, config.MinCosine)
			vectorElapsed := index.elapsed + time.Since(start)
			suffix := ""
			if snap.Actual == "hybrid_mock" {
				suffix = "_mock"
			} else if snap.Actual != "hybrid" {
				t.Fatal(snap.Actual)
			}
			record("C"+suffix, semantic, vectorElapsed, "ok")
			record("D"+suffix, fused, elapsed, "ok")
		}
	}
	if mini && meter.calls != 12 {
		t.Fatal("unexpected paid trial call count", meter.calls)
	}
}
