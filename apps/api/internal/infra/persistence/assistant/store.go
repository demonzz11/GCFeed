package assistant

import (
	a "GCFeed/internal/domain/assistant"
	"context"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"
)

type Conversation struct {
	ID       string `gorm:"primaryKey;size:32"`
	UserID   int64  `gorm:"not null;index:idx_ai_owner_time,priority:1"`
	Title    string `gorm:"size:100;not null"`
	VideoID  int64
	Revision int
	Updated  time.Time `gorm:"not null;index:idx_ai_owner_time,priority:2"`
	Body     []byte    `gorm:"type:json;not null"`
}

func (Conversation) TableName() string { return "ai_conversation" }

type Store struct{ DB *gorm.DB }

func (s Store) List(ctx context.Context, uid int64) ([]a.Thread, error) {
	var rows []Conversation
	err := s.DB.WithContext(ctx).Model(&Conversation{}).Select("id,title,video_id,revision,updated").Where("user_id=?", uid).Order("updated DESC,id DESC").Limit(50).Scan(&rows).Error
	out := make([]a.Thread, 0, len(rows))
	for _, r := range rows {
		out = append(out, a.Thread{ID: r.ID, Title: r.Title, VideoID: r.VideoID, Revision: r.Revision, Updated: r.Updated})
	}
	return out, err
}
func (s Store) Get(ctx context.Context, uid int64, id string) (a.Thread, error) {
	var row Conversation
	err := s.DB.WithContext(ctx).Where("id=? AND user_id=?", id, uid).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return a.Thread{}, a.Missing
	}
	if err != nil {
		return a.Thread{}, err
	}
	t := a.Thread{ID: id, VideoID: row.VideoID, Title: row.Title, Revision: row.Revision, Updated: row.Updated}
	err = json.Unmarshal(row.Body, &t.Turns)
	return t, err
}

// A completed turn is a single compare-and-swap. Never hold a DB lock during inference.
func (s Store) Save(ctx context.Context, uid int64, t *a.Thread) error {
	turns := append([]a.Turn(nil), t.Turns...)
	for i := range turns {
		turns[i].Cards = nil
	}
	body, err := json.Marshal(turns)
	if err != nil {
		return err
	}
	t.Updated = time.Now()
	row := Conversation{ID: t.ID, UserID: uid, Title: t.Title, VideoID: t.VideoID, Revision: t.Revision + 1, Updated: t.Updated, Body: body}
	db := s.DB.WithContext(ctx)
	var res *gorm.DB
	if t.Revision == 0 {
		res = db.Create(&row)
	} else {
		res = db.Model(&Conversation{}).Where("id=? AND user_id=? AND revision=?", t.ID, uid, t.Revision).Updates(map[string]any{"revision": row.Revision, "updated": row.Updated, "body": body})
	}
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return a.Conflict
	}
	t.Revision = row.Revision
	return nil
}
func (s Store) Delete(ctx context.Context, uid int64, id string) error {
	r := s.DB.WithContext(ctx).Where("id=? AND user_id=?", id, uid).Delete(&Conversation{})
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return a.Missing
	}
	return nil
}
