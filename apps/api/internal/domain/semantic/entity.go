// Package domainsemantic describes one immutable embedding space.
package domainsemantic

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

type Kind string

const (
	Document  Kind = "document"
	Query     Kind = "query"
	MaxTokens      = 8192
)

type Space struct {
	Provider, Model, Revision string
	Dimension                 int
}

func (s Space) Version() string {
	return fmt.Sprintf("%s:%s:%s:%d", s.Provider, s.Model, s.Revision, s.Dimension)
}

type Result struct {
	Version   string
	Vectors   [][]float32
	RequestID string
	Tokens    int64 // zero means unknown, never a refund
}

type SemanticEmbedder interface {
	Space() Space
	Embed(context.Context, Kind, []string) (Result, error)
}

type Failure string

func (f Failure) Error() string { return string(f) }

const (
	Transient       Failure = "transient"
	Throttled       Failure = "rate_limit"
	Authentication  Failure = "authentication"
	Balance         Failure = "balance"
	Invalid         Failure = "invalid_input"
	InvalidResponse Failure = "invalid_response"
	Budget          Failure = "budget"
	Disabled        Failure = "disabled"
	Capacity        Failure = "capacity"
	NotReady        Failure = "not_ready"
	Busy            Failure = "busy"
	Stale           Failure = "stale"
)

func Class(err error) Failure {
	var f Failure
	if errors.As(err, &f) {
		return f
	}
	return Transient
}

func ValidateInput(k Kind, texts []string) error {
	if (k != Document && k != Query) || len(texts) < 1 || len(texts) > 10 {
		return Invalid
	}
	for _, v := range texts {
		if !utf8.ValidString(v) || strings.TrimSpace(v) == "" || len(v) > 4096 {
			return Invalid
		}
	}
	return nil
}

// Unit returns an owned copy so that snapshots never share mutable provider buffers.
func Unit(v []float32, dimension int) ([]float32, error) {
	if dimension <= 0 || len(v) != dimension {
		return nil, InvalidResponse
	}
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return nil, InvalidResponse
	}
	norm := math.Sqrt(sum)
	u := make([]float32, len(v))
	for i, x := range v {
		u[i] = float32(float64(x) / norm)
	}
	return u, nil
}

func (r *Result) Validate(s Space, n int) error {
	if r.Version != s.Version() || len(r.Vectors) != n || r.Tokens < 0 || r.Tokens > int64(n)*MaxTokens {
		return InvalidResponse
	}
	for i, v := range r.Vectors {
		u, err := Unit(v, s.Dimension)
		if err != nil {
			return err
		}
		r.Vectors[i] = u
	}
	return nil
}
