package applicationsemantic

import (
	sem "GCFeed/internal/domain/semantic"
	cfg "GCFeed/internal/infra/config"
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

type Executor struct {
	Jobs     sem.Tasks
	Provider sem.SemanticEmbedder
	Config   cfg.SemanticConfig
}

func (e Executor) Once(ctx context.Context) (bool, error) {
	if e.Jobs.Space() != e.Provider.Space() || e.Config.Space() != e.Provider.Space() {
		return false, sem.Invalid
	}
	j, err := e.Jobs.Claim(ctx, e.Config.Lease, e.Config.MaxAttempts)
	if err != nil || j == nil {
		return false, err
	}
	call, cancel := context.WithTimeout(ctx, e.Config.Timeout)
	defer cancel()
	r, err := e.Provider.Embed(call, sem.Document, []string{j.Text})
	if err == nil {
		err = r.Validate(e.Config.Space(), 1)
	}
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if saveErr := e.Jobs.Fail(ctx, j, sem.Class(err), e.Config.MaxAttempts); saveErr != nil {
			return false, saveErr
		}
		return false, err
	}
	return true, e.Jobs.Complete(ctx, j, r.Vectors[0])
}

func (e Executor) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for range e.Config.Concurrency {
		wg.Go(func() {
			for ctx.Err() == nil {
				ok, err := e.Once(ctx)
				if err != nil && !errors.Is(err, sem.Stale) {
					log.Printf("index job: %s", sem.Class(err))
				}
				if ok && err == nil {
					continue
				}
				wait := time.Second
				if err != nil {
					wait = 5 * time.Second
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
		})
	}
	wg.Wait()
}
