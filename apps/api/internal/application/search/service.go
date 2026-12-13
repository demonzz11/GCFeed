package applicationsearch

import (
	emb "GCFeed/internal/domain/embedding"
	sem "GCFeed/internal/domain/semantic"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

	feed "GCFeed/internal/domain/feed"
	domainsearch "GCFeed/internal/domain/search"
)

type Cards interface {
	BatchGetFeedCards(context.Context, []int64) (map[int64]*feed.FeedCard, error)
	BatchGetFeedStats(context.Context, []int64) (map[int64]*feed.FeedStat, error)
}

type SemanticIndex interface {
	Space() sem.Space
	Retrieve(context.Context, string, int) ([]domainsearch.Hit, string, error)
	Current(context.Context, []int64) (map[int64]uint64, error)
}

type Service struct {
	hybrid    domainsearch.HybridConfig
	index     SemanticIndex
	retriever domainsearch.Retriever
	cards     Cards
	snapshots domainsearch.Snapshots
	key       []byte
}

func New(r domainsearch.Retriever, c Cards, s domainsearch.Snapshots, secret string) *Service {
	return &Service{hybrid: domainsearch.DefaultHybrid(), retriever: r, cards: c, snapshots: s, key: []byte(secret)}
}

func (s *Service) WithHybrid(c domainsearch.HybridConfig) *Service { s.hybrid = c; return s }

func (s *Service) WithIndex(index SemanticIndex) *Service { s.index = index; return s }

type SearchResult struct {
	Requested, Actual, Model, Index, Fallback string
	Items                                     []*feed.FeedCard
	Stats                                     map[int64]*feed.FeedStat
	NextCursor                                string
	Truncated                                 bool
	PagingUnavailable                         bool
}

func (s *Service) Search(ctx context.Context, raw, owner, cursor string, limit int) (SearchResult, error) {
	return s.SearchMode(ctx, raw, owner, cursor, limit, "keyword")
}

func (s *Service) first(ctx context.Context, raw, mode string, snap *domainsearch.Snapshot) ([]domainsearch.Hit, error) {
	if mode == "hybrid" {
		hybrid := HybridRetriever{Keyword: s.retriever, Index: s.index, Config: s.hybrid}
		return hybrid.Retrieve(ctx, raw, snap)
	}
	snap.Requested, snap.Actual = mode, "keyword"
	if mode == "semantic" {
		snap.Fallback = string(sem.Disabled)
		if s.index != nil {
			hits, version, err := s.index.Retrieve(ctx, strings.TrimSpace(raw), domainsearch.MaxCandidates+1)
			if err == nil {
				snap.Model = s.index.Space().Version()
				snap.Actual = "semantic"
				if s.index.Space().Provider == "mock" {
					snap.Actual = "mock"
				} else {
					hits = domainsearch.Filter(hits, s.hybrid.MinCosine)
				}
				snap.Index = version
				snap.Fallback = ""
				return hits, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			snap.Fallback = string(sem.Class(err))
		}
	}
	q, err := domainsearch.Parse(raw)
	if err != nil {
		// Valid natural language can have no bigram terms. Never broaden it
		// into an unfiltered query when the semantic provider is unavailable.
		if mode == "semantic" {
			return nil, nil
		}
		return nil, err
	}
	return s.retriever.Retrieve(ctx, q, domainsearch.MaxCandidates+1)
}

func (s *Service) SearchMode(ctx context.Context, raw, owner, cursor string, limit int, mode string) (SearchResult, error) {
	var result SearchResult
	if mode != "keyword" && mode != "semantic" && mode != "hybrid" {
		return result, domainsearch.ErrMode
	}
	if limit < 1 || limit > 50 {
		return result, domainsearch.ErrInvalidLimit
	}
	text := strings.TrimSpace(raw)
	if !utf8.ValidString(raw) || utf8.RuneCountInString(text) < 2 || utf8.RuneCountInString(raw) > 64 {
		return result, domainsearch.ErrInvalidQuery
	}
	scope := strings.ToLower(text)
	if mode != "keyword" {
		scope = mode + "\x00" + text
	}
	var snap domainsearch.Snapshot
	var id string
	var offset int
	var err error
	if cursor == "" {
		hits, err := s.first(ctx, raw, mode, &snap)
		if err != nil {
			return result, err
		}
		if len(hits) > domainsearch.MaxCandidates {
			snap.Truncated = true
			hits = hits[:domainsearch.MaxCandidates]
		}
		for _, hit := range hits {
			snap.IDs = append(snap.IDs, hit.VideoID)
			if mode == "hybrid" {
				snap.Hashes = append(snap.Hashes, hit.TextHash)
			}
			if snap.Model != "" {
				snap.Revisions = append(snap.Revisions, hit.Revision)
			}
		}
	} else {
		id, offset, err = s.decode(cursor, scope, owner)
		if err != nil {
			return result, err
		}
		if s.snapshots == nil {
			return result, domainsearch.ErrUnavailable
		}
		snap, err = s.snapshots.Load(ctx, id)
		if err != nil {
			return result, err
		}
		if offset >= len(snap.IDs) {
			return result, domainsearch.ErrCursor
		}
	}
	if snap.Requested == "" {
		snap.Requested, snap.Actual = "keyword", "keyword"
	}
	if snap.Requested != mode {
		return result, domainsearch.ErrCursor
	}
	if mode == "hybrid" && len(snap.Hashes) != len(snap.IDs) {
		return result, domainsearch.ErrExpired
	}
	if snap.Actual == "keyword" && (snap.Model != "" || snap.Index != "") {
		return result, domainsearch.ErrExpired
	}
	if snap.Actual != "keyword" {
		if s.index == nil || s.index.Space().Version() != snap.Model || snap.Index == "" || len(snap.Revisions) != len(snap.IDs) {
			return result, domainsearch.ErrExpired
		}
	}
	result.Requested, result.Actual, result.Model, result.Index, result.Fallback = snap.Requested, snap.Actual, snap.Model, snap.Index, snap.Fallback
	result.Truncated = snap.Truncated
	// Look ahead by one visible card. Offset always points into the original
	// ID list, including tombstones, and never consumes the look-ahead card.
	var pageIDs []int64
	next := 0
	for start := offset; start < len(snap.IDs) && next == 0; {
		end := min(start+max(16, limit+1), len(snap.IDs))
		cards, err := s.cards.BatchGetFeedCards(ctx, snap.IDs[start:end])
		if err != nil {
			return result, err
		}
		var revisions map[int64]uint64
		if snap.Model != "" {
			revisions, err = s.index.Current(ctx, snap.IDs[start:end])
			if err != nil {
				return result, err
			}
		}
		for i := start; i < end; i++ {
			if snap.Model != "" {
				rev := snap.Revisions[i]
				if rev == 0 {
					// A hybrid keyword-only hit has no semantic task. It needs a text proof instead.
					if mode != "hybrid" || snap.Hashes[i] == "" {
						continue
					}
				} else if revisions[snap.IDs[i]] != rev {
					continue
				}
			}
			card := cards[snap.IDs[i]]
			if card == nil {
				continue
			}
			if mode == "hybrid" {
				hash := snap.Hashes[i]
				if hash == "" && snap.Actual == "keyword" {
					continue
				}
				if hash != "" && hash != emb.TextHash(emb.BuildVideoText(card.Title, card.Description)) {
					continue
				}
			}
			if len(pageIDs) == limit {
				next = i
				break
			}
			result.Items = append(result.Items, card)
			pageIDs = append(pageIDs, card.VideoID)
		}
		start = end
	}
	result.Stats, err = s.cards.BatchGetFeedStats(ctx, pageIDs)
	if err != nil || next == 0 {
		return result, err
	}
	if cursor == "" {
		var nonce [16]byte
		rand.Read(nonce[:])
		id = hex.EncodeToString(nonce[:])
		if s.snapshots == nil || s.snapshots.Save(ctx, id, owner, snap) != nil {
			result.PagingUnavailable = true
			return result, ctx.Err()
		}
	}
	result.NextCursor = s.sign(id, next, scope, owner)
	return result, nil
}

// The cursor contains a 16-byte nonce, one offset byte (max 199), and a SHA-256 MAC, all hex encoded.
func (s *Service) sign(id string, offset int, q, owner string) string {
	body := fmt.Sprintf("%s%02x", id, offset)
	mac := hmac.New(sha256.New, s.key)
	fmt.Fprintf(mac, "search:v1\x00%s\x00%s\x00%s", body, owner, q)
	return body + hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) decode(cursor, q, owner string) (string, int, error) {
	if len(cursor) != 98 {
		return "", 0, domainsearch.ErrCursor
	}
	body, err := hex.DecodeString(cursor[:34])
	if err != nil {
		return "", 0, domainsearch.ErrCursor
	}
	offset := int(body[16])
	if offset == 0 || !hmac.Equal([]byte(cursor), []byte(s.sign(cursor[:32], offset, q, owner))) {
		return "", 0, domainsearch.ErrCursor
	}
	return cursor[:32], offset, nil
}
