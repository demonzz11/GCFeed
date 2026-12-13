package infrasemantic

import (
	sem "GCFeed/internal/domain/semantic"
	cfg "GCFeed/internal/infra/config"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMock(t *testing.T) {
	c := cfg.DefaultSemantic()
	m, err := New(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := m.Embed(t.Context(), sem.Document, []string{"Go", "Redis"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Embed(t.Context(), sem.Query, []string{"Go"})
	if err != nil || a.Tokens != 0 || len(a.Vectors[0]) != 512 || !slices.Equal(a.Vectors[0], b.Vectors[0]) {
		t.Fatal("determinism")
	}
	for _, v := range [][]float32{{0, 0}, {1}, {1, float32(math.NaN())}, {float32(math.Inf(1)), 2}} {
		if _, err := sem.Unit(v, 2); err == nil {
			t.Fatal("invalid vector accepted")
		}
	}
	b.Version = "wrong"
	if b.Validate(m.Space(), 1) == nil {
		t.Fatal("version mismatch")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = m.Embed(ctx, sem.Query, []string{"Go"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c.Provider = "dashscope"
	t.Setenv("GCFEED_PAID_EMBEDDING", "")
	t.Setenv("DASHSCOPE_API_KEY", "unused")
	c.Endpoint = "https://test.cn-beijing.maas.aliyuncs.com/api/v1/services/embeddings/text-embedding/text-embedding"
	if _, err := New(c, nil); err != sem.Disabled {
		t.Fatal(err)
	}
}

type ledger struct{ reserved, settled int }

func (l *ledger) Reserve(context.Context, int, cfg.SemanticConfig) error { l.reserved++; return nil }
func (l *ledger) Settle(context.Context, int, int64, cfg.SemanticConfig) error {
	l.settled++
	return nil
}

func TestHTTPContract(t *testing.T) {
	var count atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model      string
			Input      struct{ Texts []string }
			Parameters struct {
				Dimension int
				Type      string `json:"text_type"`
			}
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-only" || body.Model != "text-embedding-v4" || body.Parameters.Type != "query" || body.Parameters.Dimension != 2 || len(body.Input.Texts) != 2 {
			t.Error("request contract")
		}
		switch count.Add(1) {
		case 1:
			time.Sleep(150 * time.Millisecond)
		case 2:
			w.WriteHeader(429)
			fmt.Fprint(w, `{"request_id":"throttle","code":"Throttling"}`)
		case 3:
			fmt.Fprint(w, `{"request_id":"req","output":{"embeddings":[{"index":1,"embedding":[0,2]},{"text_index":0,"embedding":[3,0]}]},"usage":{"total_tokens":6}}`)
		case 4:
			fmt.Fprint(w, `{"request_id":"req","model":"wrong","output":{"embeddings":[]}}`)
		default:
			fmt.Fprint(w, `{"request_id":"unknown","output":{"embeddings":[{"index":0,"embedding":[0,1]},{"index":1,"embedding":[1,0]}]}}`)
		}
	}))
	defer srv.Close()
	c := cfg.DefaultSemantic()
	c.Provider = "dashscope"
	c.Search = true
	c.Indexing = true
	c.Dimension = 2
	c.Timeout = 75 * time.Millisecond
	l := &ledger{}
	g := guarded{provider: &provider{space: c.Space(), client: srv.Client(), key: "test-only", endpoint: srv.URL}, c: c, ledger: l, slots: make(chan struct{}, 1)}
	t.Setenv("GCFEED_PAID_DOCUMENT_SHA256", "")
	if _, err := g.Embed(t.Context(), sem.Document, []string{"unapproved"}); err != sem.Disabled {
		t.Fatal(err)
	}
	for i, want := range []error{context.DeadlineExceeded, sem.Throttled, nil, sem.InvalidResponse, nil} {
		result, err := g.Embed(t.Context(), sem.Query, []string{"one", "two"})
		if !errors.Is(err, want) {
			t.Fatalf("request %d got %v want %v", i, err, want)
		}
		if i == 2 && (result.RequestID != "req" || result.Tokens != 6 || result.Vectors[0][0] != 1 || result.Vectors[1][1] != 1) {
			t.Fatal(result)
		}
	}
	if l.reserved != 5 || l.settled != 1 {
		t.Fatal("unknown usage refunded")
	}
	if classify(403, "Arrearage") != sem.Balance || classify(401, "InvalidApiKey") != sem.Authentication || classify(502, "") != sem.Transient {
		t.Fatal("error classification")
	}
}

func TestSemanticGuardrails(t *testing.T) {
	c := cfg.DefaultSemantic()
	if c.Provider != "mock" || c.Indexing || c.Search {
		t.Fatal("unsafe defaults")
	}
	c.Provider = "dashscope"
	t.Setenv("GCFEED_PAID_EMBEDDING", "authorized")
	t.Setenv("DASHSCOPE_API_KEY", "dummy")
	c.Endpoint = "https://example.org"
	if _, err := New(c, &ledger{}); err != sem.Disabled {
		t.Fatal("untrusted endpoint")
	}
	c.Endpoint = "https://test.cn-beijing.maas.aliyuncs.com/api/v1/services/embeddings/text-embedding/text-embedding"
	t.Setenv("DASHSCOPE_API_KEY", "")
	if _, err := New(c, &ledger{}); err != sem.Disabled {
		t.Fatal("missing credentials")
	}
	c.Dimension = 3
	if c.Validate() == nil {
		t.Fatal("invalid dimension")
	}
	c = cfg.DefaultSemantic()
	c.Capacity = 100000
	if c.Validate() == nil {
		t.Fatal("unbounded refresh")
	}
	if sem.ValidateInput(sem.Document, []string{strings.Repeat("A", 4097)}) == nil || sem.ValidateInput(sem.Document, make([]string, 11)) == nil {
		t.Fatal("input cap")
	}
}
