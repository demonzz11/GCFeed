//go:build semantic_smoke

package test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	app "GCFeed/internal/application/semantic"
	emb "GCFeed/internal/domain/embedding"
	sem "GCFeed/internal/domain/semantic"
	cfg "GCFeed/internal/infra/config"
	store "GCFeed/internal/infra/persistence/semantic"
	provider "GCFeed/internal/infra/semantic"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
)

type recorder struct {
	mu sync.Mutex
	sem.SemanticEmbedder
	calls        int
	tokens, cost int64
	price        int64
	unknown      bool
}

func (r *recorder) Embed(ctx context.Context, k sem.Kind, texts []string) (sem.Result, error) {
	start := time.Now()
	result, err := r.SemanticEmbedder.Embed(ctx, k, texts)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.tokens += result.Tokens
	if err != nil || result.Tokens <= 0 {
		r.unknown = true
	} else {
		r.cost += store.Cost(result.Tokens, r.price)
	}
	fmt.Printf("type=%s model=%s n=%d id=%q tokens=%d elapsed=%s\n", k, r.Space().Version(), len(texts), result.RequestID, result.Tokens, time.Since(start))
	return result, err
}

// Explicit build tag plus two opt-ins. Never read an existing video table.
func lessonTrial(t *testing.T, db *gorm.DB, paid bool) (*app.Index, *recorder) {
	ctx := t.Context()
	c := cfg.DefaultSemantic()
	c.Concurrency = 1
	c.Search = true
	c.Indexing = true
	content, err := os.ReadFile(dataDir + "videos.tsv")
	requireFollowingOK(t, err)
	if fmt.Sprintf("%x", sha256.Sum256(content)) != "7858f7a89f11b211d5ff6392de78a73e167c7d351f6e75349d1b2c4c685118f9" {
		t.Fatal("lesson manifest changed")
	}
	var allowed []string
	for _, line := range strings.Split(strings.TrimSpace(string(content)), "\n") {
		row := strings.Split(line, "\t")
		allowed = append(allowed, emb.TextHash(emb.BuildVideoText(row[1], row[2])))
	}
	if len(allowed) != 24 {
		t.Fatal("unexpected lesson count")
	}
	var ledger provider.Ledger
	if paid {
		if os.Getenv("GCFEED_PAID_EMBEDDING") != "authorized" || os.Getenv("GCFEED_BUDGET_DSN") == "" {
			t.Fatal("missing opt-in or persistent budget database")
		}
		c.Provider = "dashscope"
		c.Endpoint = os.Getenv("DASHSCOPE_ENDPOINT")
		t.Setenv("GCFEED_PAID_DOCUMENT_SHA256", strings.Join(allowed, " "))
		// The shared ledger must already exist. Never reset it between runs.
		budgets, err := gorm.Open(gormmysql.Open(os.Getenv("GCFEED_BUDGET_DSN")), &gorm.Config{})
		requireFollowingOK(t, err)
		sqlDB, err := budgets.DB()
		requireFollowingOK(t, err)
		t.Cleanup(func() { sqlDB.Close() })
		ledger = store.Ledger{DB: budgets}
	}
	p, err := provider.New(c, ledger)
	requireFollowingOK(t, err)
	meter := &recorder{SemanticEmbedder: p, price: c.PricePerK}
	t.Cleanup(func() {
		meter.mu.Lock()
		defer meter.mu.Unlock()
		t.Logf("provider=%s attempts=%d known_tokens=%d estimated_known_micro_cny=%d unknown_or_mock=%v", c.Provider, meter.calls, meter.tokens, meter.cost, meter.unknown)
	})
	jobs := store.New(db, c.Space())
	for id := int64(1); id <= 24; id++ {
		requireFollowingOK(t, jobs.Ensure(ctx, id))
	}
	for range 3 {
		var texts []string
		var batch []*sem.Job
		for range 8 {
			j, err := jobs.Claim(ctx, c.Lease, c.MaxAttempts)
			requireFollowingOK(t, err)
			if j == nil || j.Hash != allowed[len(batch)+8*meter.calls] {
				t.Fatal("unexpected document")
			}
			batch = append(batch, j)
			texts = append(texts, j.Text)
		}
		result, err := meter.Embed(ctx, sem.Document, texts)
		requireFollowingOK(t, err)
		for i, j := range batch {
			requireFollowingOK(t, jobs.Complete(ctx, j, result.Vectors[i]))
		}
	}
	idx := app.NewIndex(jobs, meter, 24, 1)
	requireFollowingOK(t, idx.Refresh(ctx))
	return idx, meter
}

func TestSemanticSmoke(t *testing.T) {
	ctx := t.Context()
	db := followingMySQL(t)
	seedLessons(t, db)
	idx, meter := lessonTrial(t, db, os.Getenv("GCFEED_SEMANTIC_SMOKE") == "paid-24")
	for _, q := range []string{"如何让多个协程安全共享计数器", "如何避免缓存集中过期造成数据库压力"} {
		hits, _, err := idx.Retrieve(ctx, q, 5)
		requireFollowingOK(t, err)
		if len(hits) != 5 {
			t.Fatal("missing results")
		}
		if meter.Space().Provider == "dashscope" {
			t.Logf("q=%q top5=%+v", q, hits)
		}
	}
	if meter.calls != 5 {
		t.Fatal(meter.calls)
	}
}
