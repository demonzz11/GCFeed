package main

import (
	app "GCFeed/internal/application/feed"
	feed "GCFeed/internal/domain/feed"
	cache "GCFeed/internal/infra/cache"
	"context"
	"github.com/redis/go-redis/v9"
	"net"
	"os"
	"sync/atomic"
	"time"
)

var monitor *redis.Client
var refused atomic.Bool
var delay atomic.Int64

// Delay the first read after a write. Honour the deadline even if the server
// already replied. This simulates a stalled response, not a SYN timeout.
type delayed struct {
	net.Conn
	deadline time.Time
	pending  bool
}

func (w *delayed) SetReadDeadline(t time.Time) error {
	w.deadline = t
	return w.Conn.SetReadDeadline(t)
}
func (w *delayed) Write(b []byte) (int, error) { w.pending = true; return w.Conn.Write(b) }
func (w *delayed) Read(b []byte) (int, error) {
	if w.pending {
		w.pending = false
		if d := time.Duration(delay.Load()); d > 0 {
			if !w.deadline.IsZero() && time.Until(w.deadline) < d {
				time.Sleep(time.Until(w.deadline))
				return 0, os.ErrDeadlineExceeded
			}
			time.Sleep(d)
		}
	}
	return w.Conn.Read(b)
}

type stages struct{ Index, PageR, PageW, CardR, CardW, StatR, StatW int64 }
type timed struct{ *cache.FeedCache }

func timer(c context.Context, field func(*stages) *int64) func() {
	o, _ := c.Value(traceKey{}).(*obs)
	start := time.Now()
	return func() {
		if o != nil {
			*field(&o.stages) += time.Since(start).Microseconds()
		}
	}
}
func (f timed) ListFollowingIndexPage(c context.Context, v int64, a []int64, p *feed.TimelineCursor, l int) (app.FollowingIndexPage, error) {
	defer timer(c, func(s *stages) *int64 { return &s.Index })()
	return f.FeedCache.ListFollowingIndexPage(c, v, a, p, l)
}
func (f timed) GetPage(c context.Context, k string) (*app.FeedPage, bool, error) {
	defer timer(c, func(s *stages) *int64 { return &s.PageR })()
	return f.FeedCache.GetPage(c, k)
}
func (f timed) SetPage(c context.Context, k string, p *app.FeedPage, d time.Duration) error {
	defer timer(c, func(s *stages) *int64 { return &s.PageW })()
	return f.FeedCache.SetPage(c, k, p, d)
}
func (f timed) GetCards(c context.Context, ids []int64) (map[int64]*feed.FeedCard, error) {
	defer timer(c, func(s *stages) *int64 { return &s.CardR })()
	return f.FeedCache.GetCards(c, ids)
}
func (f timed) SetCards(c context.Context, x map[int64]*feed.FeedCard, d time.Duration) error {
	defer timer(c, func(s *stages) *int64 { return &s.CardW })()
	return f.FeedCache.SetCards(c, x, d)
}
func (f timed) GetStats(c context.Context, ids []int64) (map[int64]*feed.FeedStat, error) {
	defer timer(c, func(s *stages) *int64 { return &s.StatR })()
	return f.FeedCache.GetStats(c, ids)
}
func (f timed) SetStats(c context.Context, x map[int64]*feed.FeedStat, d time.Duration) error {
	defer timer(c, func(s *stages) *int64 { return &s.StatW })()
	return f.FeedCache.SetStats(c, x, d)
}
