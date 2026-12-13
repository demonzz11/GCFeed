package infrasemantic

import (
	emb "GCFeed/internal/domain/embedding"
	sem "GCFeed/internal/domain/semantic"
	video "GCFeed/internal/domain/video"
	"context"
	"database/sql"
	"encoding/json"
	"gorm.io/gorm"
)

// Compare a bounded READY manifest on each refresh. Unlike a timestamp
// watermark this also sees tombstones, late commits and equal timestamps.
func (r *Repository) Load(ctx context.Context, prev map[int64]sem.Entry, capacity int) (map[int64]sem.Entry, error) {
	next := make(map[int64]sem.Entry)
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		rows, err := r.visible(tx).Order("t.video_id").Limit(capacity + 1).Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		var changed []int64
		for rows.Next() {
			var e sem.Entry
			var title, desc string
			if err := rows.Scan(&e.ID, &e.Revision, &e.Hash, &title, &desc); err != nil {
				return err
			}
			if len(next) >= capacity {
				return sem.Capacity
			}
			if emb.TextHash(emb.BuildVideoText(title, desc)) != e.Hash {
				return sem.NotReady
			}
			if old, ok := prev[e.ID]; ok && old.Revision == e.Revision && old.Hash == e.Hash {
				e.Vector = old.Vector
			} else {
				changed = append(changed, e.ID)
			}
			next[e.ID] = e
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for len(changed) > 0 {
			n := min(64, len(changed))
			var batch []struct {
				VideoID                 int64
				TextHash, EmbeddingJSON string
			}
			if err := tx.Table("video_embedding").Select("video_id,text_hash,embedding_json").
				Where("model=? AND dimension=? AND video_id IN ?", r.space.Version(), r.space.Dimension, changed[:n]).Scan(&batch).Error; err != nil {
				return err
			}
			if len(batch) != n {
				return sem.NotReady
			}
			for _, row := range batch {
				e := next[row.VideoID]
				var v []float32
				if row.TextHash != e.Hash || json.Unmarshal([]byte(row.EmbeddingJSON), &v) != nil {
					return sem.InvalidResponse
				}
				unit, err := sem.Unit(v, r.space.Dimension)
				if err != nil {
					return err
				}
				e.Vector = unit
				next[e.ID] = e
			}
			changed = changed[n:]
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return next, err
}

func (r *Repository) visible(db *gorm.DB) *gorm.DB {
	return db.Table("video_index_task t").Joins("JOIN video v ON v.id=t.video_id").
		Select("t.video_id,t.content_revision,t.content_hash,v.title,COALESCE(v.description,'')").
		Where("t.model_version=? AND t.status=? AND v.status=? AND v.published_at IS NOT NULL", r.space.Version(), sem.Ready, video.StatusPublished)
}

func (r *Repository) Current(ctx context.Context, ids []int64) (map[int64]uint64, error) {
	rows, err := r.visible(r.db.WithContext(ctx)).Where("t.video_id IN ?", ids).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	valid := make(map[int64]uint64)
	for rows.Next() {
		var id int64
		var rev uint64
		var hash, title, desc string
		if err := rows.Scan(&id, &rev, &hash, &title, &desc); err != nil {
			return nil, err
		}
		if hash == emb.TextHash(emb.BuildVideoText(title, desc)) {
			valid[id] = rev
		}
	}
	return valid, rows.Err()
}
