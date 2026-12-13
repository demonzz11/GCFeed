package applicationfeed

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	inframetrics "GCFeed/internal/infra/metrics"
)

const (
	fallbackConcurrency = 24 // Leave capacity in the shared 50-connection SQL pool.
	fallbackWait        = 300 * time.Millisecond
	cacheCooldown       = 500 * time.Millisecond
)

// One guard per Feed service. Only optional cache operations participate.
// A zero retryAt is closed. After the open interval, half-open admits one
// request, then one more per successful request until normal traffic resumes.
type cacheGuard struct {
	FeedCache
	fallback          chan struct{}
	mu                sync.Mutex
	epoch             uint64
	failures          int
	retryAt           time.Time
	probes, allowance int
}

// A request runs cache operations serially, including the singleflight leader.
type cacheRequest struct {
	*cacheGuard
	epoch                                uint64
	probe, disabled, succeeded, acquired bool
}

func (g *cacheGuard) begin() *cacheRequest {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	r := &cacheRequest{cacheGuard: g, epoch: g.epoch}
	if !g.retryAt.IsZero() {
		if time.Now().Before(g.retryAt) || g.probes >= g.allowance {
			r.disabled = true
		} else {
			g.probes++
			r.probe = true
		}
	}
	return r
}

func (r *cacheRequest) enabled() bool {
	if r == nil || r.disabled {
		return false
	}
	// Another request may have tripped the circuit while we were in MySQL.
	g := r.cacheGuard
	g.mu.Lock()
	r.disabled = r.epoch != g.epoch
	g.mu.Unlock()
	return !r.disabled
}

func (r *cacheRequest) observe(ctx context.Context, stage string, start time.Time, err error) {
	observeStage(stage, start)
	// The caller or aggregate batch can expire before the OS reports a
	// socket timeout. A shorter dial deadline belongs to the dependency.
	deadline, bounded := ctx.Deadline()
	if ctx.Err() != nil || (bounded && !time.Now().Before(deadline)) {
		r.disabled = true
		return
	}
	if err == nil {
		r.succeeded = true // Includes clean misses.
		return
	}
	// Pool pressure, decoding errors and Redis command errors suppress retries
	// in this request only. Only transport failures affect other requests.
	r.disabled = true
	var transport net.Error
	if errors.Is(err, context.Canceled) {
		return
	}
	if !errors.As(err, &transport) && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return
	}
	g := r.cacheGuard
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.epoch != r.epoch {
		return
	}
	g.failures++
	if r.probe || g.failures >= 2 {
		g.epoch++
		g.retryAt = time.Now().Add(cacheCooldown)
		g.allowance, g.probes = 1, 0
	}
}

func (r *cacheRequest) finish() {
	if r == nil {
		return
	}
	if r.acquired {
		<-r.fallback
	}
	g := r.cacheGuard
	g.mu.Lock()
	defer g.mu.Unlock()
	// A late completion cannot close a newer outage.
	if r.epoch != g.epoch {
		return
	}
	if r.probe {
		g.probes--
	}
	if !r.succeeded || r.disabled {
		return
	}
	g.failures = 0
	if r.probe {
		g.allowance++
		if g.allowance > 8 {
			g.epoch++
			g.retryAt = time.Time{}
			g.probes = 0
		}
	}
}

// Acquire once before the first degraded SQL read. Never return a partial page
// on overload. Normal cache misses and ordinary visibility checks pay no queue.
func (r *cacheRequest) beforeSQL(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil || !r.disabled || r.acquired {
		return nil
	}
	defer observeStage("fallback_wait", time.Now())
	timer := time.NewTimer(fallbackWait)
	defer timer.Stop()
	select {
	case r.fallback <- struct{}{}:
		r.acquired = true
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ErrLoadFeedFailed
	}
}

func observeStage(stage string, start time.Time) {
	inframetrics.FeedStageDuration.WithLabelValues(stage).Observe(time.Since(start).Seconds())
}
