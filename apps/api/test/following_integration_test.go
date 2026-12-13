package test

import (
	infraoutbox "GCFeed/internal/infra/persistence/outbox"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	applicationfeed "GCFeed/internal/application/feed"
	applicationrelation "GCFeed/internal/application/relation"
	applicationvideo "GCFeed/internal/application/video"
	domainfeed "GCFeed/internal/domain/feed"
	domainrelation "GCFeed/internal/domain/relation"
	domainvideo "GCFeed/internal/domain/video"
	infracache "GCFeed/internal/infra/cache"
	infraaccount "GCFeed/internal/infra/persistence/account"
	infrafeed "GCFeed/internal/infra/persistence/feed"
	"GCFeed/internal/infra/persistence/migration"
	infrarelation "GCFeed/internal/infra/persistence/relation"
	infravideo "GCFeed/internal/infra/persistence/video"
	interfaceshttprouter "GCFeed/internal/interfaces/http/router"

	"github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func requireFollowingOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Only migrate a fresh schema created by this test. Never clear an existing database.
func followingMySQL(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("GCFEED_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires GCFEED_TEST_MYSQL_DSN with CREATE DATABASE privileges")
	}
	cfg, err := mysql.ParseDSN(dsn)
	requireFollowingOK(t, err)
	cfg.DBName = ""
	cfg.ParseTime = true
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	requireFollowingOK(t, err)
	t.Cleanup(func() { admin.Close() })
	cfg.DBName = fmt.Sprintf("gcfeed_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + cfg.DBName)
	requireFollowingOK(t, err)
	t.Cleanup(func() {
		_, err := admin.Exec("DROP DATABASE " + cfg.DBName)
		requireFollowingOK(t, err)
	})
	db, err := gorm.Open(gormmysql.Open(cfg.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	requireFollowingOK(t, err)
	conn, err := db.DB()
	requireFollowingOK(t, err)
	t.Cleanup(func() { conn.Close() })
	requireFollowingOK(t, migration.AutoMigrate(db))
	return db
}

func TestFollowingRedisMySQLTraversal(t *testing.T) {
	client := followingRedis(t)
	db := followingMySQL(t)
	ctx := t.Context()
	repo := infrafeed.New(db)
	cache := infracache.NewFeedCache(client)
	svc := applicationfeed.New(repo, applicationfeed.WithFeedCache(cache))
	viewer := time.Now().UnixNano()
	small, big := viewer+1, viewer+2
	inbox := fmt.Sprintf("feed:following:inbox:v2:{%d}", viewer)
	outbox := fmt.Sprintf("feed:following:author:v2:{%d}", big)
	v1 := fmt.Sprintf("feed:following:inbox:v1:%d", viewer)
	keys := []string{inbox, outbox, inbox + ":trimmed", outbox + ":trimmed", v1}
	t.Cleanup(func() { requireFollowingOK(t, client.Del(context.Background(), keys...).Err()) })
	for _, author := range []int64{small, big} {
		requireFollowingOK(t, db.Create(&infrarelation.FollowModel{UserID: viewer, TargetUserID: author, Status: domainrelation.FollowStatusActive}).Error)
	}
	requireFollowingOK(t, db.Create(&infrarelation.RelationStatModel{UserID: big, FollowerCount: domainfeed.BigCreatorFollowerThreshold}).Error)

	// 1008 push and 504 pull entries. Every three videos tie, every ID has
	// the same six-digit suffix, and newer groups have smaller IDs.
	const total = 1512
	base := time.Date(2026, 5, 3, 12, 0, 0, 900000000, time.UTC)
	var videos []infravideo.VideoModel
	var want []int64
	stats := map[int64]*domainfeed.FeedStat{}
	for i := range total {
		author := small
		if i%3 == 0 {
			author = big
		}
		id := viewer + int64(i/3*3+2-i%3)*1000000
		at := base.Add(-time.Duration(i/3) * time.Millisecond)
		videos = append(videos, infravideo.VideoModel{ID: id, AuthorID: author, PublishedAt: &at, Status: domainvideo.StatusPublished})
		want = append(want, id)
		keys = append(keys, fmt.Sprintf("video:card:v1:%d", id), fmt.Sprintf("video:stat:v1:%d", id))
		stats[id] = &domainfeed.FeedStat{VideoID: id}
	}
	requireFollowingOK(t, db.CreateInBatches(videos, 250).Error)
	requireFollowingOK(t, cache.SetStats(ctx, stats, time.Minute))
	requireFollowingOK(t, client.ZAdd(ctx, v1, redis.Z{Score: 1, Member: "1:2:2026-05-03T12:00:00Z"}).Err())
	page, err := cache.ListFollowingIndexPage(ctx, viewer, []int64{big}, nil, 10)
	requireFollowingOK(t, err)
	if page.MissingSources != 2 || len(page.Items) != 0 {
		t.Fatal("v1 must not count as v2 coverage")
	}
	checkFollowingPages(t, svc, viewer, 100, want)
	for _, v := range videos {
		item := &domainfeed.FeedPageItem{VideoID: v.ID, AuthorID: v.AuthorID, PublishedAt: *v.PublishedAt}
		if v.AuthorID == big {
			requireFollowingOK(t, cache.AddAuthorOutboxItem(ctx, big, item, 0))
		} else {
			requireFollowingOK(t, cache.AddInboxItems(ctx, small, []int64{viewer}, item, 0))
		}
	}
	for key, n := range map[string]int64{inbox: 1000, outbox: 500} {
		count, err := client.ZCard(ctx, key).Result()
		requireFollowingOK(t, err)
		if count != n || client.Exists(ctx, key+":trimmed").Val() != 1 {
			t.Fatalf("expected trimmed %s at %d, got %d", key, n, count)
		}
	}
	// Compare independent raw Redis and SQL seeks, including tie boundaries.
	var cursor *domainfeed.TimelineCursor
	for offset := 0; offset < 1500; offset += 37 {
		index, err := cache.ListFollowingIndexPage(ctx, viewer, []int64{big}, cursor, 37)
		requireFollowingOK(t, err)
		rows, err := repo.ListFollowingPage(ctx, viewer, cursor, nil, 37)
		requireFollowingOK(t, err)
		if !index.Trimmed || index.MissingSources != 0 || len(index.Items) != min(37, 1500-offset) || len(rows) != min(37, total-offset) {
			t.Fatalf("unexpected window at %d", offset)
		}
		for i, item := range index.Items {
			row := rows[i]
			if item.VideoID != want[offset+i] || item.VideoID != row.VideoID || !item.PublishedAt.Equal(row.PublishedAt) || item.AuthorID != row.AuthorID {
				t.Fatalf("offset %d Redis %+v MySQL %+v", offset+i, item, row)
			}
			cursor = &domainfeed.TimelineCursor{VideoID: item.VideoID, PublishedAt: item.PublishedAt}
		}
	}
	// Exactly 1500 is a page boundary. A short Redis probe cannot end this feed.
	checkFollowingPages(t, svc, viewer, 100, want)
	checkFollowingPages(t, svc, viewer, 37, want)
	// Remove a middle entry from each source while both still supply full pages.
	for _, key := range []string{inbox, outbox} {
		requireFollowingOK(t, client.ZRemRangeByRank(ctx, key, -4, -4).Err())
	}
	checkFollowingPages(t, svc, viewer, 100, want)
	requireFollowingOK(t, client.Del(ctx, inbox).Err())
	checkFollowingPages(t, svc, viewer, 100, want)
	requireFollowingOK(t, client.Set(ctx, outbox, "wrong-type", time.Minute).Err())
	checkFollowingPages(t, svc, viewer, 100, want)
}

// Pause both writers after they select the viewer but before Redis sees the write.
type delayedInbox struct {
	*infracache.FeedCache
	arrived chan int64
	release chan struct{}
}

func (d *delayedInbox) AddInboxItems(ctx context.Context, author int64, viewers []int64, item *domainfeed.FeedPageItem, maxLen int64) error {
	select {
	case d.arrived <- item.VideoID:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-d.release:
		return d.FeedCache.AddInboxItems(ctx, author, viewers, item, maxLen)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestFollowingConcurrentBackfillFanoutUnfollow(t *testing.T) {
	client := followingRedis(t)
	db := followingMySQL(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	viewer := time.Now().UnixNano()
	author := viewer + 1
	for _, id := range []int64{viewer, author} {
		requireFollowingOK(t, db.Create(&infraaccount.UserModel{ID: id, Account: fmt.Sprint(id)}).Error)
	}
	repo := infrafeed.New(db)
	cache := infracache.NewFeedCache(client)
	svc := applicationfeed.New(repo, applicationfeed.WithFeedCache(cache))
	delayed := &delayedInbox{cache, make(chan int64), make(chan struct{})}
	relations := infrarelation.New(db)
	follow := applicationrelation.New(relations, applicationrelation.WithFollowFeedBackfiller(interfaceshttprouter.NewFollowFeedBackfiller(repo, delayed)))
	worker := applicationvideo.NewFanoutWorker(repo, nil, delayed, applicationvideo.NewFeedPreheater(repo, cache))

	videoRepo := infravideo.New(db)
	videos := applicationvideo.New(videoRepo)

	inbox := fmt.Sprintf("feed:following:inbox:v2:{%d}", viewer)
	keys := []string{inbox}
	t.Cleanup(func() { requireFollowingOK(t, client.Del(context.Background(), keys...).Err()) })
	addKeys := func(id int64) {
		keys = append(keys, fmt.Sprintf("video:card:v1:%d", id), fmt.Sprintf("video:stat:v1:%d", id))
	}
	oldTime := time.Date(2025, 5, 2, 3, 4, 5, 0, time.UTC)
	requireFollowingOK(t, db.Create(&infravideo.VideoModel{ID: viewer, AuthorID: author, PublishedAt: &oldTime, Status: domainvideo.StatusPublished}).Error)
	addKeys(viewer)

	done := make(chan error, 2)
	waitForWrite := func(want int64) {
		t.Helper()
		select {
		case id := <-delayed.arrived:
			if id != want {
				t.Fatalf("pending write %d, want %d", id, want)
			}
		case err := <-done:
			t.Fatalf("writer exited before delay: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	go func() {
		_, err := follow.Follow(ctx, viewer, author, "first")
		done <- err
	}()
	waitForWrite(viewer)
	created, err := videos.CreatePublished(ctx, author, "published", "", "media", "cover", "video")
	requireFollowingOK(t, err)
	newID := created.Video.ID
	addKeys(newID)
	var record infraoutbox.Model
	requireFollowingOK(t, db.Where("video_id=? AND target=?", newID, "fanout").Take(&record).Error)
	event := new(applicationvideo.PublishedEvent)
	requireFollowingOK(t, json.Unmarshal(record.Payload, event))
	stored, err := videoRepo.FindByID(ctx, newID)
	requireFollowingOK(t, err)
	if !event.PublishedAt.Equal(*stored.PublishedAt) {
		t.Fatalf("event %v, stored %v", event.PublishedAt, *stored.PublishedAt)
	}
	go func() { done <- worker.HandleVideoPublished(ctx, event) }()
	waitForWrite(newID)
	_, err = follow.Unfollow(ctx, viewer, author, "cancel")
	requireFollowingOK(t, err)
	close(delayed.release)
	for range 2 {
		requireFollowingOK(t, <-done)
	}
	if n := client.ZCard(ctx, inbox).Val(); n != 2 {
		t.Fatalf("expected two delayed entries, got %d", n)
	}
	checkFollowingPages(t, svc, viewer, 1, nil)

	again := applicationrelation.New(relations, applicationrelation.WithFollowFeedBackfiller(interfaceshttprouter.NewFollowFeedBackfiller(repo, cache)))
	_, err = again.Follow(ctx, viewer, author, "again")
	requireFollowingOK(t, err)
	if n := client.ZCard(ctx, inbox).Val(); n != 2 {
		t.Fatalf("backfill and fanout produced %d members", n)
	}
	checkFollowingPages(t, svc, viewer, 1, []int64{newID, viewer})
	// Both cards are warm. Force a short validated window and refill behind it.
	requireFollowingOK(t, videos.Delete(ctx, author, newID))
	earlier := oldTime.Add(-time.Hour)
	requireFollowingOK(t, db.Create(&infravideo.VideoModel{ID: viewer - 1, AuthorID: author, PublishedAt: &earlier, Status: domainvideo.StatusPublished}).Error)
	addKeys(viewer - 1)
	checkFollowingPages(t, svc, viewer, 1, []int64{viewer, viewer - 1})
	requireFollowingOK(t, db.Model(&infravideo.VideoModel{}).Where("id = ?", viewer).Update("status", domainvideo.StatusOffline).Error)
	checkFollowingPages(t, svc, viewer, 1, []int64{viewer - 1})
}
