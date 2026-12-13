package infrasemantic

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"time"

	emb "GCFeed/internal/domain/embedding"
	sem "GCFeed/internal/domain/semantic"
	video "GCFeed/internal/domain/video"
	vectors "GCFeed/internal/infra/persistence/embedding"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Repository struct {
	db    *gorm.DB
	space sem.Space
}

func New(db *gorm.DB, s sem.Space) *Repository { return &Repository{db, s} }

func (r *Repository) Space() sem.Space { return r.space }

type content struct {
	Title, Description string
	Status             int
	PublishedAt        *time.Time
}

func readVideo(tx *gorm.DB, id int64, lock bool) (string, error) {
	var row content
	q := tx.Table("video").Select("title,description,status,published_at").Where("id=?", id)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil
		}
		return "", err
	}
	if row.Status != video.StatusPublished || row.PublishedAt == nil {
		return "", nil
	}
	return emb.BuildVideoText(row.Title, row.Description), nil
}

// Lock video first, then task. A delayed message never supplies the actual text.
func (r *Repository) Ensure(ctx context.Context, id int64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		text, err := readVideo(tx, id, true)
		if err != nil {
			return err
		}
		if text == "" {
			return Tombstone(tx, id)
		}
		hash := emb.TextHash(text)
		var old Task
		if err := tx.Where("video_id=? AND model_version=?", id, r.space.Version()).Limit(1).Find(&old).Error; err != nil {
			return err
		}
		if old.ContentHash == hash && old.Status != sem.Deleted {
			if old.Status != sem.Ready {
				return nil
			}
			v, err := vectors.New(tx).FindVideoEmbedding(ctx, id, r.space.Version())
			if err != nil && !errors.Is(err, emb.ErrVideoEmbeddingNotFound) {
				return err
			}
			if v != nil && v.TextHash == hash && v.Dimension == r.space.Dimension {
				var x []float32
				if json.Unmarshal([]byte(v.EmbeddingJSON), &x) == nil {
					if _, err := sem.Unit(x, r.space.Dimension); err == nil {
						return nil
					}
				}
			}
		}
		task := Task{VideoID: id, ModelVersion: r.space.Version(), Status: sem.Pending, ContentHash: hash, ContentRevision: old.ContentRevision + 1}
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&task).Error
	})
}

func Tombstone(tx *gorm.DB, id int64) error {
	return tx.Model(&Task{}).Where("video_id=? AND status<>?", id, sem.Deleted).Updates(map[string]any{
		"status": sem.Deleted, "lease_token": "", "lease_until": nil, "next_retry_at": nil,
		"content_revision": gorm.Expr("content_revision+1"),
	}).Error
}

// Claim commits before fetching the payload or doing network I/O. A crashed
// attempt counts even if the previous provider response was lost.
func (r *Repository) Claim(ctx context.Context, lease time.Duration, maxAttempts int) (*sem.Job, error) {
	var job *sem.Job
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var t Task
		q := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Where(
			`model_version=? AND ((status=? AND (next_retry_at IS NULL OR next_retry_at<=NOW(3))) OR (status=? AND lease_until<=NOW(3)))`,
			r.space.Version(), sem.Pending, sem.Processing).Order("video_id").Limit(1).Find(&t)
		if q.Error != nil || q.RowsAffected == 0 {
			return q.Error
		}
		row := tx.Model(&t)
		if t.Attempts >= maxAttempts {
			return row.Updates(map[string]any{"status": sem.Failed, "last_error": "lease_expired", "lease_token": "", "lease_until": nil}).Error
		}
		token := rand.Text()
		job = &sem.Job{ID: t.VideoID, Revision: t.ContentRevision, Hash: t.ContentHash, Token: token, Attempts: t.Attempts + 1}
		return row.Updates(map[string]any{"status": sem.Processing, "attempts": job.Attempts, "next_retry_at": nil, "lease_token": token, "lease_until": gorm.Expr("TIMESTAMPADD(MICROSECOND,?,NOW(3))", lease.Microseconds())}).Error
	})
	if err != nil || job == nil {
		return nil, err
	}
	job.Text, err = readVideo(r.db.WithContext(ctx), job.ID, false)
	if err != nil {
		return nil, err
	}
	if job.Text == "" || emb.TextHash(job.Text) != job.Hash {
		return nil, r.Ensure(ctx, job.ID)
	}
	return job, nil
}

func (r *Repository) finish(tx *gorm.DB, j *sem.Job, values map[string]any) error {
	values["lease_token"] = ""
	values["lease_until"] = nil
	row := tx.Model(&Task{}).Where(`video_id=? AND model_version=? AND content_revision=? AND content_hash=?
 AND status=? AND lease_token=? AND lease_until>NOW(3)`, j.ID, r.space.Version(), j.Revision, j.Hash, sem.Processing, j.Token).Updates(values)
	if row.Error != nil {
		return row.Error
	}
	if row.RowsAffected != 1 {
		return sem.Stale
	}
	return nil
}

func (r *Repository) Complete(ctx context.Context, j *sem.Job, v []float32) error {
	unit, err := sem.Unit(v, r.space.Dimension)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(unit)
	if err != nil {
		return err
	}
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		text, err := readVideo(tx, j.ID, true)
		if err != nil {
			return err
		}
		if text == "" || emb.TextHash(text) != j.Hash {
			return sem.Stale
		}
		if err := r.finish(tx, j, map[string]any{"status": sem.Ready, "last_error": ""}); err != nil {
			return err
		}
		return vectors.New(tx).SaveVideoEmbedding(ctx, &emb.VideoEmbedding{VideoID: j.ID, Model: r.space.Version(), Dimension: r.space.Dimension, TextHash: j.Hash, EmbeddingJSON: string(payload)})
	})
	if errors.Is(err, sem.Stale) {
		if e := r.Ensure(ctx, j.ID); e != nil {
			return e
		}
	}
	return err
}

func (r *Repository) Fail(ctx context.Context, j *sem.Job, f sem.Failure, maxAttempts int) error {
	values := map[string]any{"status": sem.Failed, "last_error": string(f)}
	if (f == sem.Transient || f == sem.Throttled || f == sem.Busy) && j.Attempts < maxAttempts {
		values["status"] = sem.Pending
		values["next_retry_at"] = gorm.Expr("TIMESTAMPADD(SECOND,?,NOW(3))", 1<<min(j.Attempts, 8))
	}
	return r.finish(r.db.WithContext(ctx), j, values)
}
