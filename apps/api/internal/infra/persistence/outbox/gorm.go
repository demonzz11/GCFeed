package infraoutbox

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	ob "GCFeed/internal/domain/outbox"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Repository struct{ db *gorm.DB }

func New(db *gorm.DB) *Repository { return &Repository{db} }

// All comparisons and lease timestamps use the database clock.
func (r *Repository) Claim(ctx context.Context, limit int, lease time.Duration) ([]ob.Delivery, error) {
	var jobs []ob.Delivery
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Model(&Model{}).Select("id,event_id,target,payload,attempts").
			Where("status=? AND next_retry_at<=NOW(3)", ob.Pending).
			Order("next_retry_at,id").Limit(limit).
			Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Find(&jobs).Error
		if err != nil || len(jobs) == 0 {
			return err
		}
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return err
		}
		token := hex.EncodeToString(nonce[:])
		ids := make([]uint64, len(jobs))
		for i := range jobs {
			ids[i] = jobs[i].ID
			jobs[i].Attempts++
			jobs[i].LeaseToken = token
		}
		return tx.Model(&Model{}).Where("id IN ?", ids).Updates(map[string]any{
			"status":      ob.Processing,
			"lease_token": token,
			"lease_until": gorm.Expr("TIMESTAMPADD(MICROSECOND,?,NOW(3))", lease.Microseconds()),
			"attempts":    gorm.Expr("attempts+1"),
		}).Error
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	return jobs, nil
}

func (r *Repository) finish(ctx context.Context, j ob.Delivery, values map[string]any) error {
	values["lease_token"], values["lease_until"] = nil, nil
	res := r.db.WithContext(ctx).Model(&Model{}).
		Where("id=? AND status=? AND lease_token=? AND lease_until>NOW(3)", j.ID, ob.Processing, j.LeaseToken).Updates(values)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ob.ErrLeaseLost
	}
	return nil
}

func (r *Repository) Sent(ctx context.Context, j ob.Delivery) error {
	return r.finish(ctx, j, map[string]any{"status": ob.Sent, "sent_at": gorm.Expr("NOW(3)"), "last_error": nil})
}

func (r *Repository) Fail(ctx context.Context, j ob.Delivery, delay time.Duration, maxAttempts int, cause error) error {
	msg := []rune(cause.Error())
	return r.finish(ctx, j, map[string]any{
		"status":        gorm.Expr("IF(attempts>=?,?,?)", maxAttempts, ob.Dead, ob.Pending),
		"next_retry_at": gorm.Expr("TIMESTAMPADD(MICROSECOND,?,NOW(3))", delay.Microseconds()),
		"last_error":    string(msg[:min(1024, len(msg))]),
	})
}

func (r *Repository) Recover(ctx context.Context, limit, maxAttempts int) (int64, error) {
	res := r.db.WithContext(ctx).Exec(`UPDATE video_event_outbox
 SET status=IF(attempts>=?,?,?), lease_token=NULL, lease_until=NULL, next_retry_at=NOW(3),
 updated_at=NOW(3), last_error='lease expired'
 WHERE status=? AND lease_until<=NOW(3) ORDER BY lease_until,id LIMIT ?`,
		maxAttempts, ob.Dead, ob.Pending, ob.Processing, limit)
	return res.RowsAffected, res.Error
}

// Replay is intentionally restricted to one explicitly selected DEAD delivery.
func (r *Repository) Replay(ctx context.Context, id uint64) error {
	res := r.db.WithContext(ctx).Model(&Model{}).Where("id=? AND status=?", id, ob.Dead).
		Updates(map[string]any{"status": ob.Pending, "attempts": 0, "next_retry_at": gorm.Expr("NOW(3)"), "last_error": nil})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return errors.New("no matching DEAD delivery")
	}
	return nil
}

func (r *Repository) Stats(ctx context.Context) (ob.Stats, error) {
	var s ob.Stats
	err := r.db.WithContext(ctx).Raw(`SELECT COUNT(IF(status=0,1,NULL)) AS pending,
 COUNT(IF(status=1,1,NULL)) AS processing, COUNT(IF(status=3,1,NULL)) AS dead,
 COALESCE(TIMESTAMPDIFF(SECOND,MIN(IF(status=0,created_at,NULL)),NOW(3)),0) AS oldest_seconds
 FROM video_event_outbox WHERE status IN (0,1,3)`).Scan(&s).Error
	return s, err
}

func (r *Repository) Cleanup(ctx context.Context, retention time.Duration, limit int) error {
	return r.db.WithContext(ctx).Exec(`DELETE FROM video_event_outbox WHERE status=?
 AND sent_at<TIMESTAMPADD(MICROSECOND,?,NOW(3)) ORDER BY sent_at,id LIMIT ?`,
		ob.Sent, -retention.Microseconds(), limit).Error
}
