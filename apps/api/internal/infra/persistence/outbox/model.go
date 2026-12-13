package infraoutbox

import (
	"encoding/json"
	"errors"
	"time"

	ob "GCFeed/internal/domain/outbox"
	video "GCFeed/internal/domain/video"
	"gorm.io/gorm"
)

type Model struct {
	ID          uint64     `gorm:"primaryKey;autoIncrement;index:idx_pending,priority:3;index:idx_lease,priority:3;index:idx_cleanup,priority:3"`
	EventID     string     `gorm:"size:64;not null;uniqueIndex:uk_event_target,priority:1"`
	EventType   string     `gorm:"size:64;not null;uniqueIndex:uk_video_event_target,priority:2"`
	VideoID     int64      `gorm:"not null;uniqueIndex:uk_video_event_target,priority:1"`
	Target      string     `gorm:"size:32;not null;uniqueIndex:uk_event_target,priority:2;uniqueIndex:uk_video_event_target,priority:3"`
	Payload     []byte     `gorm:"type:json;not null"`
	Status      int        `gorm:"type:tinyint unsigned;not null;default:0;index:idx_pending,priority:1;index:idx_lease,priority:1;index:idx_cleanup,priority:1"`
	Attempts    int        `gorm:"type:int unsigned;not null;default:0"`
	NextRetryAt time.Time  `gorm:"type:datetime(3);not null;default:CURRENT_TIMESTAMP(3);index:idx_pending,priority:2"`
	LeaseToken  *string    `gorm:"size:64"`
	LeaseUntil  *time.Time `gorm:"type:datetime(3);index:idx_lease,priority:2"`
	LastError   *string    `gorm:"size:1024"`
	SentAt      *time.Time `gorm:"type:datetime(3);index:idx_cleanup,priority:2"`
	CreatedAt   time.Time  `gorm:"type:datetime(3);not null;default:CURRENT_TIMESTAMP(3);autoCreateTime:false"`
	UpdatedAt   time.Time
}

func (Model) TableName() string { return "video_event_outbox" }

// Enqueue must use the transaction that inserted video and video_stat.
func Enqueue(tx *gorm.DB, event *video.PublishedEvent) error {
	if event == nil || event.VideoID <= 0 || event.PublishedAt.IsZero() {
		return errors.New("invalid video publish event")
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	rows := make([]Model, 0, 2)
	for _, target := range []string{ob.Fanout, ob.Embedding} {
		rows = append(rows, Model{VideoID: event.VideoID, EventID: event.EventID, EventType: ob.Published, Target: target, Payload: payload})
	}
	return tx.Create(&rows).Error
}
