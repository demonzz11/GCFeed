package test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	embed "GCFeed/internal/application/embedding"
	relay "GCFeed/internal/application/outbox"
	app "GCFeed/internal/application/video"
	ob "GCFeed/internal/domain/outbox"
	cache "GCFeed/internal/infra/cache"
	config "GCFeed/internal/infra/config"
	mq "GCFeed/internal/infra/mq"
	embeddings "GCFeed/internal/infra/persistence/embedding"
	feed "GCFeed/internal/infra/persistence/feed"
	store "GCFeed/internal/infra/persistence/outbox"
	relation "GCFeed/internal/infra/persistence/relation"
	video "GCFeed/internal/infra/persistence/video"
	amqp "github.com/rabbitmq/amqp091-go"
	"gorm.io/gorm"
)

func brokerConfig(t *testing.T) config.RabbitMQConfig {
	raw := os.Getenv("GCFEED_TEST_AMQP_URL")
	if raw == "" {
		t.Skip("requires disposable RabbitMQ")
	}
	id := time.Now().UnixNano()
	return config.RabbitMQConfig{URL: raw, VideoPublishedQueue: fmt.Sprintf("test.%d.fanout", id), VideoEmbeddingQueue: fmt.Sprintf("test.%d.embedding", id)}
}
func brokerQueues(t *testing.T, c config.RabbitMQConfig, queues ...string) *amqp.Channel {
	t.Helper()
	conn, err := amqp.Dial(c.URL)
	requireFollowingOK(t, err)
	ch, err := conn.Channel()
	requireFollowingOK(t, err)
	t.Cleanup(func() {
		for _, q := range queues {
			_, _ = ch.QueueDelete(q, false, false, false)
		}
		_ = conn.Close()
	})
	for _, q := range queues {
		_, err = ch.QueueDeclare(q, true, false, false, false, nil)
		requireFollowingOK(t, err)
	}
	return ch
}
func testRelay(t *testing.T, db *gorm.DB, c config.RabbitMQConfig) *relay.Relay {
	cfg := config.DefaultOutbox()
	cfg.MaxAttempts = 3
	cfg.Concurrency = 2
	cfg.Batch = 2
	cfg.RetryBase = 10 * time.Millisecond
	cfg.RetryMax = 20 * time.Millisecond
	cfg.Lease = time.Second
	cfg.WriteTimeout = 300 * time.Millisecond
	cfg.ConfirmTimeout = 600 * time.Millisecond
	r, err := relay.New(store.New(db), cfg, func() relay.Publisher { return mq.NewVideoPublisher(c, cfg) })
	requireFollowingOK(t, err)
	t.Cleanup(r.Close)
	return r
}
func dispatch(t *testing.T, r *relay.Relay, want int) {
	t.Helper()
	n, err := r.Dispatch(t.Context())
	requireFollowingOK(t, err)
	if n != want {
		t.Fatalf("dispatch=%d want %d", n, want)
	}
}

func TestOutboxMandatoryReturnAndReplay(t *testing.T) {
	c := brokerConfig(t)
	db := followingMySQL(t)
	ch := brokerQueues(t, c, c.VideoPublishedQueue)
	createOutboxVideo(t, db, 42, "unroutable")
	r := testRelay(t, db, c)
	dispatch(t, r, 2)
	for range 2 {
		time.Sleep(25 * time.Millisecond)
		dispatch(t, r, 1)
	}
	repo := store.New(db)
	rows := outboxRows(t, db)
	if rows[0].Status != ob.Sent || rows[0].Attempts != 1 || rows[1].Status != ob.Dead || rows[1].Attempts != 3 || rows[1].LastError == nil || !strings.Contains(*rows[1].LastError, "unroutable") {
		t.Fatalf("missing destination not quarantined: %+v", rows)
	}
	stats, err := repo.Stats(t.Context())
	requireFollowingOK(t, err)
	if stats.Dead != 1 {
		t.Fatalf("DEAD stats %+v", stats)
	}
	requireFollowingOK(t, repo.Cleanup(t.Context(), time.Hour, 20))
	dispatch(t, r, 0)
	if repo.Replay(t.Context(), rows[0].ID) == nil {
		t.Fatal("allowed replay of SENT")
	}
	p := mq.NewVideoPublisher(c, config.DefaultOutbox())
	defer p.Close()
	requireFollowingOK(t, p.Connect(t.Context()))
	j := ob.Delivery{Target: ob.Embedding, EventID: rows[1].EventID, Payload: rows[1].Payload}
	for range 20 {
		if err := p.Publish(t.Context(), j); !errors.Is(err, mq.ErrUnroutable) {
			t.Fatalf("return/confirm order: %v", err)
		}
	}
	brokerQueues(t, c, c.VideoEmbeddingQueue)
	requireFollowingOK(t, repo.Replay(t.Context(), rows[1].ID))
	dispatch(t, r, 1)
	for _, row := range outboxRows(t, db) {
		if row.Status != ob.Sent || row.Attempts != 1 {
			t.Fatal("replay failed")
		}
	}
	for _, q := range []string{c.VideoPublishedQueue, c.VideoEmbeddingQueue} {
		d, ok, err := ch.Get(q, true)
		requireFollowingOK(t, err)
		if !ok || d.MessageId != j.EventID || d.MessageCount != 0 {
			t.Fatal("expected a single delivery per queue")
		}
	}
}

func TestOutboxConfirmThenSQLFailure(t *testing.T) {
	c := brokerConfig(t)
	ch := brokerQueues(t, c, c.VideoPublishedQueue, c.VideoEmbeddingQueue)
	db := followingMySQL(t)
	redis := followingRedis(t)
	ctx := t.Context()
	author := time.Now().UnixNano()
	viewer := author + 1
	requireFollowingOK(t, db.Create(&relation.FollowModel{UserID: viewer, TargetUserID: author, Status: 1}).Error)
	requireFollowingOK(t, db.Exec(fmt.Sprintf("ALTER TABLE video AUTO_INCREMENT=%d", author)).Error)
	id := createOutboxVideo(t, db, author, "twice")
	requireFollowingOK(t, db.Exec(`CREATE TRIGGER fail_sent BEFORE UPDATE ON video_event_outbox FOR EACH ROW
 BEGIN IF NEW.status=2 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='confirmed but DB update failed'; END IF; END`).Error)
	r := testRelay(t, db, c)
	if n, err := r.Dispatch(ctx); n != 2 || err == nil || !strings.Contains(err.Error(), "confirmed but DB update failed") {
		t.Fatalf("state update failure not surfaced: %d %v", n, err)
	}
	rows := outboxRows(t, db)
	for _, row := range rows {
		if row.Status != ob.Processing {
			t.Fatal("forced update failure bypassed")
		}
	}
	requireFollowingOK(t, db.Exec("DROP TRIGGER fail_sent").Error)
	time.Sleep(1050 * time.Millisecond)
	n, err := store.New(db).Recover(ctx, 16, 3)
	requireFollowingOK(t, err)
	if n != 2 {
		t.Fatalf("recovered %d", n)
	}
	dispatch(t, r, 2)
	for _, row := range outboxRows(t, db) {
		if row.Status != ob.Sent || row.Attempts != 2 {
			t.Fatal("retry not confirmed")
		}
	}
	inbox := fmt.Sprintf("feed:following:inbox:v2:{%d}", viewer)
	stat := fmt.Sprintf("video:stat:v1:%d", id)
	card := fmt.Sprintf("video:card:v1:%d", id)
	t.Cleanup(func() { requireFollowingOK(t, redis.Del(context.Background(), inbox, stat, card).Err()) })
	requireFollowingOK(t, redis.Set(ctx, stat, "newer-counter", time.Minute).Err())
	fc := cache.NewFeedCache(redis)
	source := feed.New(db)
	fan := app.NewFanoutWorker(source, nil, fc, app.NewFeedPreheater(source, fc))
	ew := embed.NewVideoEmbeddingWorker(embed.New(embeddings.New(db), nil), nil)
	videos := video.New(db)
	for queue, handle := range map[string]func(context.Context, *app.PublishedEvent) error{
		c.VideoPublishedQueue: fan.HandleVideoPublished, c.VideoEmbeddingQueue: ew.HandleVideoPublished,
	} {
		for range 2 {
			d, ok, err := ch.Get(queue, false)
			requireFollowingOK(t, err)
			if !ok || d.MessageId != rows[0].EventID || d.DeliveryMode != amqp.Persistent {
				t.Fatal("expected persistent duplicate with stable id")
			}
			var ev app.PublishedEvent
			requireFollowingOK(t, json.Unmarshal(d.Body, &ev))
			if ev.VideoID != id || ev.EventID != d.MessageId {
				t.Fatal("payload changed")
			}
			requireFollowingOK(t, app.PublishedOnly(videos, handle)(ctx, &ev))
			requireFollowingOK(t, d.Ack(false))
		}
	}
	if redis.ZCard(ctx, inbox).Val() != 1 || redis.Get(ctx, stat).Val() != "newer-counter" || redis.Exists(ctx, card).Val() != 1 {
		t.Fatal("duplicate member or stale preheat")
	}
	var count int64
	requireFollowingOK(t, db.Model(&embeddings.VideoEmbeddingModel{}).Where("video_id=?", id).Count(&count).Error)
	if count != 1 {
		t.Fatalf("embedding rows=%d", count)
	}
	requireFollowingOK(t, app.New(videos).Delete(ctx, author, id))
	requireFollowingOK(t, redis.Del(ctx, inbox, card).Err())
	requireFollowingOK(t, db.Where("video_id=?", id).Delete(&embeddings.VideoEmbeddingModel{}).Error)
	var ev app.PublishedEvent
	requireFollowingOK(t, json.Unmarshal(rows[0].Payload, &ev))
	requireFollowingOK(t, app.PublishedOnly(videos, fan.HandleVideoPublished)(ctx, &ev))
	requireFollowingOK(t, app.PublishedOnly(videos, ew.HandleVideoPublished)(ctx, &ev))
	requireFollowingOK(t, db.Model(&embeddings.VideoEmbeddingModel{}).Count(&count).Error)
	if count != 0 || redis.Exists(ctx, inbox, card).Val() != 0 {
		t.Fatal("recreated deleted content")
	}
}

func TestOutboxBrokerOutage(t *testing.T) {
	c := brokerConfig(t)
	id := os.Getenv("GCFEED_TEST_MQ_CONTAINER")
	if id == "" {
		t.Skip("requires script-owned RabbitMQ")
	}
	u, err := url.Parse(c.URL)
	requireFollowingOK(t, err)
	pw, _ := u.User.Password()
	label, err := exec.Command("docker", "inspect", "--format", `{{index .Config.Labels "gcfeed.disposable-outbox"}}`, id).Output()
	if err != nil || len(pw) < 32 || strings.TrimSpace(string(label)) != pw {
		t.Fatal("refusing to stop non-fixture broker")
	}
	db := followingMySQL(t)
	brokerQueues(t, c, c.VideoPublishedQueue, c.VideoEmbeddingQueue)
	r := testRelay(t, db, c)
	dispatch(t, r, 0) // open the real publisher connections first
	ctl := func(action string) {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "docker", "exec", id, "rabbitmqctl", action).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %s %v", action, out, err)
		}
	}
	ctl("stop_app")
	stopped := true
	defer func() {
		if stopped {
			ctl("start_app")
		}
	}()
	if conn, err := amqp.Dial(c.URL); err == nil {
		conn.Close()
		t.Fatal("broker still reachable")
	}
	createOutboxVideo(t, db, 42, "offline")
	for range 4 {
		if _, err := r.Dispatch(t.Context()); err == nil {
			t.Fatal("expected broker connection error")
		}
	}
	for _, row := range outboxRows(t, db) {
		if row.Status != ob.Pending || row.Attempts != 0 {
			t.Fatal("burned attempts while down")
		}
	}
	runCtx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(runCtx) }()
	defer func() { cancel(); <-done }()
	ctl("start_app")
	stopped = false
	var rows []store.Model
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rows = outboxRows(t, db)
		if len(rows) == 2 && rows[0].Status == ob.Sent && rows[1].Status == ob.Sent {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(rows) != 2 {
		t.Fatalf("after recovery rows=%d", len(rows))
	}
	for _, row := range rows {
		if row.Status != ob.Sent {
			t.Fatal("not sent after broker recovery")
		}
	}
	ch := brokerQueues(t, c, c.VideoPublishedQueue, c.VideoEmbeddingQueue)
	for _, q := range []string{c.VideoPublishedQueue, c.VideoEmbeddingQueue} {
		d, ok, err := ch.Get(q, true)
		requireFollowingOK(t, err)
		if !ok || d.MessageId != rows[0].EventID {
			t.Fatal("queue did not receive recovered event")
		}
	}
}
