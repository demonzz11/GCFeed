package infrasemantic

import (
	sem "GCFeed/internal/domain/semantic"
	cfg "GCFeed/internal/infra/config"
	"context"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Ledger struct{ DB *gorm.DB }

func Cost(tokens, price int64) int64 { return (tokens*price + 999) / 1000 }

func (l Ledger) Reserve(ctx context.Context, n int, c cfg.SemanticConfig) error {
	db := l.DB.WithContext(ctx)
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&Budget{ID: 1}).Error; err != nil {
		return err
	}
	tokens := int64(n) * sem.MaxTokens
	cost := Cost(tokens, c.PricePerK)
	r := db.Exec(`UPDATE semantic_budget SET calls=calls+1,tokens=tokens+?,micro_cny=micro_cny+?
 WHERE id=1 AND paused=0 AND calls<? AND tokens<=? AND micro_cny<=?`, tokens, cost, c.MaxCalls, c.MaxTokens-tokens, c.MaxMicroCNY-cost)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return sem.Budget
	}
	return nil
}

// Called exactly once by the synchronous guard. No automatic settlement retries.
func (l Ledger) Settle(ctx context.Context, n int, used int64, c cfg.SemanticConfig) error {
	maxTokens := int64(n) * sem.MaxTokens
	if used <= 0 || used > maxTokens {
		return sem.InvalidResponse
	}
	return l.DB.WithContext(ctx).Exec("UPDATE semantic_budget SET tokens=tokens-?,micro_cny=micro_cny-? WHERE id=1", maxTokens-used, Cost(maxTokens, c.PricePerK)-Cost(used, c.PricePerK)).Error
}
