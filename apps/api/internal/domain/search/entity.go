// Package domainsearch defines ranked video retrieval independently of feed scenes.
package domainsearch

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const MaxCandidates = 200

var termPattern = regexp.MustCompile(`[a-z0-9]+(?:\+\+|#)?|[\p{Han}]+`)

type Query struct {
	WithHash bool
	Text     string
	Terms    []string
}

func Parse(raw string) (Query, error) {
	if !utf8.ValidString(raw) || utf8.RuneCountInString(raw) > 64 {
		return Query{}, ErrInvalidQuery
	}
	text := strings.ToLower(strings.TrimSpace(raw))
	terms := termPattern.FindAllString(text, -1)
	if len(terms) == 0 || len(terms) > 8 {
		return Query{}, ErrInvalidQuery
	}
	for _, word := range terms {
		if utf8.RuneCountInString(word) < 2 {
			return Query{}, ErrInvalidQuery
		}
	}
	return Query{Text: text, Terms: terms}, nil
}

type Hit struct {
	TextHash string
	Revision uint64
	VideoID  int64
	Score    float64
}

// Snapshot freezes rank, never permissions or mutable video metadata.
type Snapshot struct {
	Hashes                                    []string `json:",omitempty"`
	Revisions                                 []uint64 `json:",omitempty"`
	Requested, Actual, Model, Index, Fallback string
	IDs                                       []int64
	Truncated                                 bool
}
