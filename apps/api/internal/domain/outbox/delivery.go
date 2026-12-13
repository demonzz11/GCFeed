package domainoutbox

import (
	"context"
	"errors"
	"time"
)

const (
	Pending = iota
	Processing
	Sent
	Dead
)

const (
	Fanout    = "fanout"
	Embedding = "embedding"
	Published = "video.published"
)

var ErrUnroutable = errors.New("video delivery unroutable")
var ErrLeaseLost = errors.New("outbox lease expired or replaced")

type Delivery struct {
	ID         uint64
	EventID    string
	Target     string
	Payload    []byte
	Attempts   int
	LeaseToken string
}

type Stats struct {
	Pending, Processing, Dead int64
	OldestSeconds             float64
}

type Repository interface {
	Claim(context.Context, int, time.Duration) ([]Delivery, error)
	Sent(context.Context, Delivery) error
	Fail(context.Context, Delivery, time.Duration, int, error) error
	Recover(context.Context, int, int) (int64, error)
	Stats(context.Context) (Stats, error)
	Cleanup(context.Context, time.Duration, int) error
}
