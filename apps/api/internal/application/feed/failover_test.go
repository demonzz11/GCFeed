package applicationfeed

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestCacheCircuit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &cacheGuard{}
		late := g.begin()
		late.observe(t.Context(), "card_read", time.Now(), nil)
		for range 2 {
			r := g.begin()
			if !r.enabled() || r.probe {
				t.Fatal("expected closed")
			}
			r.observe(t.Context(), "card_read", time.Now(), &net.OpError{Op: "dial", Err: io.EOF})
			if r.enabled() {
				t.Fatal("retried in failed request")
			}
			r.finish()
		}
		late.finish()
		if g.begin().enabled() {
			t.Fatal("late success closed open circuit")
		}
		time.Sleep(cacheCooldown)
		// Hold every admission until all goroutines have attempted entry.
		probes := make(chan *cacheRequest, 64)
		var wg sync.WaitGroup
		for range cap(probes) {
			wg.Go(func() {
				r := g.begin()
				if r.enabled() {
					probes <- r
				} else {
					r.finish()
				}
			})
		}
		wg.Wait()
		if len(probes) != 1 {
			t.Fatalf("half-open admitted %d", len(probes))
		}
		r := <-probes
		r.observe(t.Context(), "card_read", time.Now(), io.ErrUnexpectedEOF)
		r.finish()
		if g.begin().enabled() {
			t.Fatal("failed probe did not reopen")
		}
		time.Sleep(cacheCooldown)
		// Canceled and unused probes release their slots without ramping up.
		g.begin().finish()
		r = g.begin()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		r.observe(ctx, "card_read", time.Now(), io.EOF)
		r.finish()
		for n := 1; n <= 8; n++ {
			r = g.begin()
			if !r.enabled() || !r.probe || g.allowance != n {
				t.Fatalf("unexpected ramp at %d", n)
			}
			r.observe(t.Context(), "card_read", time.Now(), nil)
			r.finish()
		}
		if r = g.begin(); !r.enabled() || r.probe {
			t.Fatal("not closed after recovery")
		}
	})
}

func TestCacheFailureClassification(t *testing.T) {
	g := &cacheGuard{}
	for _, err := range []error{nil, errors.New("WRONGTYPE"), errors.New("invalid JSON"), context.Canceled} {
		r := g.begin()
		r.observe(t.Context(), "page_read", time.Now(), err)
		if r.enabled() != (err == nil) {
			t.Fatalf("unexpected request state for %v", err)
		}
		r.finish()
		if g.failures != 0 || !g.retryAt.IsZero() {
			t.Fatalf("counted %v as transport failure", err)
		}
	}
}

func TestDialTimeoutVersusCallerDeadline(t *testing.T) {
	g := &cacheGuard{}
	clientTimeout := &net.OpError{Op: "dial", Err: context.DeadlineExceeded}
	expired, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	r := g.begin()
	r.observe(expired, "card_read", time.Now(), clientTimeout)
	r.finish()
	if g.failures != 0 {
		t.Fatal("counted caller deadline")
	}
	r = g.begin()
	r.observe(t.Context(), "card_read", time.Now(), clientTimeout)
	r.finish()
	if g.failures != 1 {
		t.Fatal("missed client deadline")
	}
}

func TestFallbackBoundAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &cacheGuard{fallback: make(chan struct{}, 1), retryAt: time.Now().Add(time.Minute)}
		first := g.begin()
		for range 2 {
			if err := first.beforeSQL(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- g.begin().beforeSQL(ctx) }()
		synctest.Wait()
		cancel()
		if !errors.Is(<-done, context.Canceled) {
			t.Fatal("wait ignored cancellation")
		}
		start := time.Now()
		if err := g.begin().beforeSQL(t.Context()); !errors.Is(err, ErrLoadFeedFailed) || time.Since(start) != fallbackWait {
			t.Fatalf("wait budget: %v", err)
		}
		first.finish()
		next := g.begin()
		if err := next.beforeSQL(t.Context()); err != nil {
			t.Fatal(err)
		}
		next.finish()
		if len(g.fallback) != 0 {
			t.Fatal("leaked admission")
		}
	})
}
