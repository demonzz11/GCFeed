package domainsemantic

import (
	"context"
	"time"
)

const (
	Pending    = "PENDING"
	Processing = "PROCESSING"
	Ready      = "READY"
	Failed     = "FAILED"
	Deleted    = "DELETED"
)

type Job struct {
	ID                int64
	Revision          uint64
	Token, Hash, Text string
	Attempts          int
}

type Tasks interface {
	Space() Space
	Ensure(context.Context, int64) error
	Claim(context.Context, time.Duration, int) (*Job, error)
	Complete(context.Context, *Job, []float32) error
	Fail(context.Context, *Job, Failure, int) error
}

type Entry struct {
	ID       int64
	Revision uint64
	Hash     string
	Vector   []float32
}

type Source interface {
	Space() Space
	Load(context.Context, map[int64]Entry, int) (map[int64]Entry, error)
	Current(context.Context, []int64) (map[int64]uint64, error)
}
