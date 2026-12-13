package applicationoutbox

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"sync"
	"time"

	ob "GCFeed/internal/domain/outbox"
	config "GCFeed/internal/infra/config"
	metrics "GCFeed/internal/infra/metrics"
)

// Each publisher is serial and owns an independent confirm stream.
type Publisher interface {
	Connect(context.Context) error
	Publish(context.Context, ob.Delivery) error
	Close()
}

type Relay struct {
	repo  ob.Repository
	cfg   config.OutboxConfig
	lanes []Publisher
}

func New(repo ob.Repository, cfg config.OutboxConfig, factory func() Publisher) (*Relay, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	r := &Relay{repo: repo, cfg: cfg}
	for range min(cfg.Batch, cfg.Concurrency) {
		r.lanes = append(r.lanes, factory())
	}
	return r, nil
}

func (r *Relay) Close() {
	for _, p := range r.lanes {
		p.Close()
	}
}

// Equal jitter avoids synchronized retries and also bounds the minimum delay.
func (r *Relay) backoff(attempt int) time.Duration {
	d := r.cfg.RetryBase
	for i := 1; i < attempt && d < r.cfg.RetryMax; i++ {
		d += min(d, r.cfg.RetryMax-d)
	}
	return d/2 + rand.N(d/2)
}

func (r *Relay) deliver(ctx context.Context, p Publisher, j ob.Delivery) error {
	err := p.Publish(ctx, j)
	result := "sent"
	var update error
	if err != nil {
		result = "retry"
		if j.Attempts >= r.cfg.MaxAttempts {
			result = "dead"
		}
		update = r.repo.Fail(ctx, j, r.backoff(j.Attempts), r.cfg.MaxAttempts, err)
		log.Printf("outbox id=%d target=%s attempt=%d publish: %v", j.ID, j.Target, j.Attempts, err)
	} else {
		update = r.repo.Sent(ctx, j)
	}
	if update != nil {
		// Never compensate an ambiguous MySQL commit. Let the lease expire.
		result = "state_error"
		log.Printf("outbox id=%d state update: %v", j.ID, update)
	}
	metrics.OutboxPublish.WithLabelValues(j.Target, result).Inc()
	if update != nil {
		return update
	}
	// Only this destination is missing. Keep the other queue moving.
	if errors.Is(err, ob.ErrUnroutable) {
		return nil
	}
	return err
}

// Dispatch drains up to one batch in waves. No lease is held during dialing,
// and no job waits behind another publisher's network operations in a lane.
func (r *Relay) Dispatch(ctx context.Context) (int, error) {
	total := 0
	for total < r.cfg.Batch {
		n := min(len(r.lanes), r.cfg.Batch-total)
		for _, p := range r.lanes[:n] {
			if err := p.Connect(ctx); err != nil {
				return total, err
			}
		}
		jobs, err := r.repo.Claim(ctx, n, r.cfg.Lease)
		if err != nil {
			return total, err
		}
		var wg sync.WaitGroup
		failures := make([]error, len(jobs))
		for i, j := range jobs {
			wg.Go(func() { failures[i] = r.deliver(ctx, r.lanes[i], j) })
		}
		wg.Wait()
		total += len(jobs)
		// Pause claims even if AMQP handshakes work but writes or confirms stall.
		if err := errors.Join(failures...); err != nil {
			return total, err
		}
		if len(jobs) < n {
			break
		}
	}
	return total, nil
}

func (r *Relay) maintain(ctx context.Context) {
	n, err := r.repo.Recover(ctx, r.cfg.Batch, r.cfg.MaxAttempts)
	if err != nil {
		log.Printf("outbox recover: %v", err)
	}
	metrics.OutboxRecovered.Add(float64(n))
	s, err := r.repo.Stats(ctx)
	if err != nil {
		log.Printf("outbox stats: %v", err)
	} else {
		metrics.OutboxRows.WithLabelValues("pending").Set(float64(s.Pending))
		metrics.OutboxRows.WithLabelValues("processing").Set(float64(s.Processing))
		metrics.OutboxRows.WithLabelValues("dead").Set(float64(s.Dead))
		metrics.OutboxOldest.Set(s.OldestSeconds)
	}
	if err := r.repo.Cleanup(ctx, r.cfg.Retention, r.cfg.Batch); err != nil {
		log.Printf("outbox cleanup: %v", err)
	}
}

func (r *Relay) Run(ctx context.Context) {
	defer r.Close()
	maintenance := time.NewTicker(r.cfg.Maintenance)
	defer maintenance.Stop()
	poll := time.NewTimer(0)
	defer poll.Stop()
	r.maintain(ctx)
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-maintenance.C:
			r.maintain(ctx)
		case <-poll.C:
			n, err := r.Dispatch(ctx)
			wait := r.cfg.Poll
			if err != nil {
				failures++
				wait = r.backoff(failures)
				log.Printf("outbox paused for %v: %v", wait, err)
			} else {
				failures = 0
				if n == r.cfg.Batch {
					wait = 0
				}
			}
			poll.Reset(wait)
		}
	}
}
