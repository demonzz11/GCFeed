package infrasemantic

import "time"

type Task struct {
	VideoID         int64      `gorm:"primaryKey;autoIncrement:false"`
	ModelVersion    string     `gorm:"primaryKey;size:64;index:idx_index_claim,priority:1;index:idx_index_lease,priority:1"`
	ContentHash     string     `gorm:"size:64;not null"`
	ContentRevision uint64     `gorm:"not null"`
	Status          string     `gorm:"size:16;not null;index:idx_index_claim,priority:2;index:idx_index_lease,priority:2"`
	Attempts        int        `gorm:"not null"`
	NextRetryAt     *time.Time `gorm:"index:idx_index_claim,priority:3"`
	LeaseToken      string     `gorm:"size:64"`
	LeaseUntil      *time.Time `gorm:"index:idx_index_lease,priority:3"`
	LastError       string     `gorm:"size:128"`
	UpdatedAt       time.Time
}

func (Task) TableName() string { return "video_index_task" }

// One cumulative ledger per database, across models, workers and API instances.
type Budget struct {
	ID       int   `gorm:"primaryKey;autoIncrement:false"`
	Calls    int64 `gorm:"not null"`
	Tokens   int64 `gorm:"not null"`
	MicroCNY int64 `gorm:"column:micro_cny;not null"`
	Paused   bool  `gorm:"not null"`
}

func (Budget) TableName() string { return "semantic_budget" }
