package applicationembedding

import (
	applicationvideo "GCFeed/internal/application/video"
	inframetrics "GCFeed/internal/infra/metrics"
	"context"
	"time"
)

// PublishedEventConsumer 消费视频发布事件。
type PublishedEventConsumer interface {
	ConsumeVideoPublishedForEmbedding(ctx context.Context, handler func(context.Context, *applicationvideo.PublishedEvent) error) error
}

type TaskWriter interface {
	Ensure(context.Context, int64) error
}

type VideoEmbeddingWorker struct {
	tasks    TaskWriter
	service  *Service
	consumer PublishedEventConsumer
}

func NewVideoEmbeddingWorker(service *Service, consumer PublishedEventConsumer) *VideoEmbeddingWorker {
	return &VideoEmbeddingWorker{
		service:  service,
		consumer: consumer,
	}
}

func (w *VideoEmbeddingWorker) WithTasks(tasks TaskWriter) *VideoEmbeddingWorker {
	w.tasks = tasks
	return w
}

func (w *VideoEmbeddingWorker) Start(ctx context.Context) error {
	if w == nil || w.consumer == nil {
		return nil
	}
	return w.consumer.ConsumeVideoPublishedForEmbedding(ctx, w.HandleVideoPublished)
}

func (w *VideoEmbeddingWorker) HandleVideoPublished(ctx context.Context, event *applicationvideo.PublishedEvent) (err error) {
	start := time.Now()
	defer func() {
		inframetrics.ObserveWorkerJob("video_embedding", time.Since(start), err)
	}()

	if w == nil || w.service == nil || event == nil {
		return nil
	}
	_, err = w.service.GenerateForPublishedVideo(ctx, event)
	if err != nil || w.tasks == nil {
		return err
	}
	// Only ACK after both idempotent local writes. Never call a paid model here.
	return w.tasks.Ensure(ctx, event.VideoID)
}
