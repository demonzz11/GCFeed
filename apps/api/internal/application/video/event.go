package applicationvideo

import (
	domainvideo "GCFeed/internal/domain/video"
	"context"
	"errors"
)

type PublishedEvent = domainvideo.PublishedEvent

// PublishedOnly checks authoritative status before replaying a delayed event.
// A transient lookup error must reach the consumer, not turn into an ACK.
func PublishedOnly(repo domainvideo.Repository, handle func(context.Context, *PublishedEvent) error) func(context.Context, *PublishedEvent) error {
	return func(ctx context.Context, e *PublishedEvent) error {
		if e == nil || e.VideoID <= 0 {
			return nil
		}
		v, err := repo.FindByID(ctx, e.VideoID)
		if errors.Is(err, domainvideo.ErrVideoNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if v.AuthorID != e.AuthorID || v.PublishedAt == nil {
			return nil
		}
		// Legacy events can have finer precision than the stored DATETIME.
		event := *e
		event.PublishedAt = v.PublishedAt.UTC()
		return handle(ctx, &event)
	}
}
