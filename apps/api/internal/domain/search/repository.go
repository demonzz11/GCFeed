package domainsearch

import "context"

type Retriever interface {
	Retrieve(context.Context, Query, int) ([]Hit, error)
}

type Snapshots interface {
	Save(ctx context.Context, id, owner string, snapshot Snapshot) error
	Load(ctx context.Context, id string) (Snapshot, error)
}
