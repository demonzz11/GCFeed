package infrasemantic

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	sem "GCFeed/internal/domain/semantic"
	cfg "GCFeed/internal/infra/config"
)

// The only exported constructor for network calls also installs the budget guard.
type provider struct {
	space         sem.Space
	client        *http.Client
	endpoint, key string
}

func (p *provider) Space() sem.Space { return p.space }

var workspace = regexp.MustCompile(`^https://[a-zA-Z0-9-]+\.cn-beijing\.maas\.aliyuncs\.com/api/v1/services/embeddings/text-embedding/text-embedding$`)

func newProvider(c cfg.SemanticConfig) (*provider, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	p := &provider{space: c.Space()}
	if c.Provider == "mock" {
		return p, nil
	}
	p.key = strings.TrimSpace(os.Getenv("DASHSCOPE_API_KEY"))
	if p.key == "" || os.Getenv("GCFEED_PAID_EMBEDDING") != "authorized" || !workspace.MatchString(c.Endpoint) {
		return nil, sem.Disabled
	}
	p.endpoint = c.Endpoint
	p.client = &http.Client{Timeout: c.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return p, nil
}

type response struct {
	RequestID string `json:"request_id"`
	Model     string
	Code      string
	Output    struct {
		Embeddings []struct {
			Index     *int      `json:"index"`
			TextIndex *int      `json:"text_index"`
			Vector    []float32 `json:"embedding"`
		}
	}
	Usage struct {
		Tokens int64 `json:"total_tokens"`
	}
}

func (p *provider) Embed(ctx context.Context, k sem.Kind, texts []string) (sem.Result, error) {
	if err := ctx.Err(); err != nil {
		return sem.Result{}, err
	}
	if err := sem.ValidateInput(k, texts); err != nil {
		return sem.Result{}, err
	}
	if p.space.Provider == "mock" {
		return p.mock(ctx, texts)
	}
	payload, _ := json.Marshal(map[string]any{
		"model": p.space.Model, "input": map[string]any{"texts": texts},
		"parameters": map[string]any{"text_type": k, "dimension": p.space.Dimension, "output_type": "dense"},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(payload))
	if err != nil {
		return sem.Result{}, sem.Disabled
	}
	req.Header.Set("Authorization", "Bearer "+p.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return sem.Result{}, ctx.Err()
		}
		return sem.Result{}, sem.Transient
	}
	defer resp.Body.Close()
	var data response
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		if ctx.Err() != nil {
			return sem.Result{}, ctx.Err()
		}
		return sem.Result{}, sem.Transient
	}
	decodeErr := json.Unmarshal(body, &data)
	result := sem.Result{Version: p.space.Version(), RequestID: data.RequestID, Tokens: data.Usage.Tokens}
	if resp.StatusCode != 200 || data.Code != "" {
		return result, classify(resp.StatusCode, data.Code)
	}
	if decodeErr != nil || data.RequestID == "" || data.Model != "" && data.Model != p.space.Model || len(data.Output.Embeddings) != len(texts) {
		return result, sem.InvalidResponse
	}
	result.Vectors = make([][]float32, len(texts))
	for _, row := range data.Output.Embeddings {
		if row.Index == nil {
			row.Index = row.TextIndex
		} else if row.TextIndex != nil && *row.Index != *row.TextIndex {
			return result, sem.InvalidResponse
		}
		if row.Index == nil || *row.Index < 0 || *row.Index >= len(texts) || result.Vectors[*row.Index] != nil {
			return result, sem.InvalidResponse
		}
		result.Vectors[*row.Index] = row.Vector
	}
	return result, result.Validate(p.space, len(texts))
}

func classify(status int, code string) error {
	code = strings.ToLower(code)
	switch {
	case status == 402 || strings.Contains(code, "arrear") || strings.Contains(code, "balance") || strings.Contains(code, "allocationquota"):
		return sem.Balance
	case status == 429 || strings.Contains(code, "throttl"):
		return sem.Throttled
	case status == 401 || status == 403 || strings.Contains(code, "apikey"):
		return sem.Authentication
	case status >= 500 || status == 408:
		return sem.Transient
	default:
		return sem.Invalid
	}
}

func (p *provider) mock(ctx context.Context, texts []string) (sem.Result, error) {
	result := sem.Result{Version: p.space.Version(), RequestID: "mock"}
	for _, text := range texts {
		v := make([]float32, p.space.Dimension)
		for i := 0; i < len(v); i += 32 {
			if err := ctx.Err(); err != nil {
				return sem.Result{}, err
			}
			digest := sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s", result.Version, i, text)))
			for j, b := range digest {
				v[i+j] = float32(b) - 127.5
			}
		}
		result.Vectors = append(result.Vectors, v)
	}
	return result, result.Validate(p.space, len(texts))
}

type Ledger interface {
	Reserve(context.Context, int, cfg.SemanticConfig) error
	Settle(context.Context, int, int64, cfg.SemanticConfig) error
}

type guarded struct {
	*provider
	c      cfg.SemanticConfig
	ledger Ledger
	slots  chan struct{}
}

func New(c cfg.SemanticConfig, l Ledger) (sem.SemanticEmbedder, error) {
	p, err := newProvider(c)
	if err != nil {
		return nil, err
	}
	if c.Provider != "mock" && l == nil {
		return nil, errors.New("missing embedding budget")
	}
	return &guarded{p, c, l, make(chan struct{}, c.Concurrency)}, nil
}

func (g *guarded) Embed(ctx context.Context, k sem.Kind, texts []string) (sem.Result, error) {
	if err := sem.ValidateInput(k, texts); err != nil {
		return sem.Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return sem.Result{}, err
	}
	select {
	case g.slots <- struct{}{}:
		defer func() { <-g.slots }()
	default:
		return sem.Result{}, sem.Busy
	}
	ctx, cancel := context.WithTimeout(ctx, g.c.Timeout)
	defer cancel()
	paid := g.c.Provider == "dashscope"
	if paid {
		if (k == sem.Query && !g.c.Search) || (k == sem.Document && !g.c.Indexing) {
			return sem.Result{}, sem.Disabled
		}
		if k == sem.Document {
			// Deny by default, including delayed messages from benchmark datasets.
			allowed := strings.Fields(os.Getenv("GCFEED_PAID_DOCUMENT_SHA256"))
			if len(allowed) > 24 {
				return sem.Result{}, sem.Disabled
			}
			for _, text := range texts {
				sum := sha256.Sum256([]byte(text))
				if !slices.Contains(allowed, hex.EncodeToString(sum[:])) {
					return sem.Result{}, sem.Disabled
				}
			}
		}
		if err := g.ledger.Reserve(ctx, len(texts), g.c); err != nil {
			return sem.Result{}, err
		}
	}
	start := time.Now()
	r, err := g.provider.Embed(ctx, k, texts)
	if paid && err == nil && r.Tokens > 0 {
		// A failed settlement leaves the entire reservation charged.
		if settleErr := g.ledger.Settle(ctx, len(texts), r.Tokens, g.c); settleErr != nil {
			log.Printf("embedding settlement failed: reserved maximum")
		}
	}
	log.Printf("embedding version=%s type=%s calls=1 inputs=%d request_id=%q tokens=%d elapsed=%v error=%v", g.Space().Version(), k, len(texts), r.RequestID, r.Tokens, time.Since(start), err)
	return r, err
}
