package test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	app "GCFeed/internal/application/video"
	ob "GCFeed/internal/domain/outbox"
	store "GCFeed/internal/infra/persistence/outbox"
	video "GCFeed/internal/infra/persistence/video"

	"github.com/go-sql-driver/mysql"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func createOutboxVideo(t *testing.T, db *gorm.DB, author int64, key string) int64 {
	t.Helper()
	v, err := app.New(video.New(db)).CreatePublished(t.Context(), author, "test", "text", "media", "cover", key)
	requireFollowingOK(t, err)
	if !v.Created {
		t.Fatal("unexpected replay")
	}
	return v.Video.ID
}
func outboxRows(t *testing.T, db *gorm.DB) []store.Model {
	t.Helper()
	var rows []store.Model
	requireFollowingOK(t, db.Order("id").Find(&rows).Error)
	return rows
}
func TestOutboxAtomicPublish(t *testing.T) {
	db := followingMySQL(t)
	svc := app.New(video.New(db))
	create := func() (*app.CreateResult, error) {
		return svc.CreatePublished(t.Context(), 42, "event", "desc", "media", "cover", "same")
	}
	requireFollowingOK(t, db.Exec(`CREATE TRIGGER reject_second BEFORE INSERT ON video_event_outbox FOR EACH ROW
 BEGIN IF NEW.target='embedding' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fail second destination'; END IF; END`).Error)
	if _, err := create(); !errors.Is(err, app.ErrSaveVideoFailed) {
		t.Fatalf("expected failed publish: %v", err)
	}
	counts := func(n int64) {
		for table, want := range map[string]int64{"video": n, "video_stat": n, "video_event_outbox": n * 2} {
			var count int64
			requireFollowingOK(t, db.Table(table).Count(&count).Error)
			if count != want {
				t.Fatalf("%s count %d, want %d", table, count, want)
			}
		}
	}
	counts(0)
	requireFollowingOK(t, db.Exec("DROP TRIGGER reject_second").Error)
	start := make(chan struct{})
	results := make(chan *app.CreateResult, 20)
	var wg sync.WaitGroup
	for range cap(results) {
		wg.Go(func() {
			<-start
			v, err := create()
			if err != nil {
				t.Error(err)
				return
			}
			results <- v
		})
	}
	close(start)
	wg.Wait()
	close(results)
	counts(1)
	rows := outboxRows(t, db)
	if rows[0].Target != ob.Fanout || rows[1].Target != ob.Embedding || rows[0].EventID == "" || rows[0].EventID != rows[1].EventID || string(rows[0].Payload) != string(rows[1].Payload) {
		t.Fatal("inconsistent targets")
	}
	var ev app.PublishedEvent
	requireFollowingOK(t, json.Unmarshal(rows[0].Payload, &ev))
	stored, err := video.New(db).FindByID(t.Context(), ev.VideoID)
	requireFollowingOK(t, err)
	if ev.EventID != rows[0].EventID || !stored.PublishedAt.Equal(ev.PublishedAt) {
		t.Fatal("event snapshot differs")
	}
	created := 0
	for v := range results {
		if v.Video.ID != ev.VideoID {
			t.Fatal("different videos returned")
		}
		if v.Created {
			created++
		}
	}
	if created != 1 {
		t.Fatalf("created=%d", created)
	}
}

func TestOutboxConcurrentClaims(t *testing.T) {
	db := followingMySQL(t)
	for i := range 4 {
		createOutboxVideo(t, db, 42, fmt.Sprint(i))
	}
	rows := outboxRows(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	lock := db.Begin()
	defer lock.Rollback()
	requireFollowingOK(t, lock.Exec("SELECT id FROM video_event_outbox WHERE id=? FOR UPDATE", rows[0].ID).Error)
	jobs := make(chan ob.Delivery, 16)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			batch, err := store.New(db).Claim(ctx, 2, time.Minute)
			if err != nil {
				t.Error(err)
				return
			}
			for _, j := range batch {
				jobs <- j
			}
		})
	}
	wg.Wait()
	close(jobs)
	seen := map[uint64]bool{}
	for j := range jobs {
		if seen[j.ID] || j.ID == rows[0].ID {
			t.Fatalf("invalid claim %d", j.ID)
		}
		seen[j.ID] = true
	}
	if len(seen) != 7 {
		t.Fatalf("claimed %d unlocked rows", len(seen))
	}
}

func TestOutboxLeaseCrash(t *testing.T) {
	// The subprocess exits without a final update or graceful DB shutdown.
	if schema := os.Getenv("GCFEED_OUTBOX_CRASH_SCHEMA"); strings.HasPrefix(schema, "gcfeed_test_") {
		cfg, err := mysql.ParseDSN(os.Getenv("GCFEED_TEST_MYSQL_DSN"))
		requireFollowingOK(t, err)
		cfg.DBName = schema
		db, err := gorm.Open(gormmysql.Open(cfg.FormatDSN()), &gorm.Config{})
		requireFollowingOK(t, err)
		jobs, err := store.New(db).Claim(t.Context(), 2, 250*time.Millisecond)
		requireFollowingOK(t, err)
		if len(jobs) != 2 {
			t.Fatal("claim failed")
		}
		os.Exit(77)
	}
	db := followingMySQL(t)
	createOutboxVideo(t, db, 42, "crash")
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestOutboxLeaseCrash$")
	cmd.Env = append(os.Environ(), "GCFEED_OUTBOX_CRASH_SCHEMA="+db.Migrator().CurrentDatabase())
	out, err := cmd.CombinedOutput()
	if err == nil || cmd.ProcessState.ExitCode() != 77 {
		t.Fatalf("child %s %v", out, err)
	}
	rows := outboxRows(t, db)
	if rows[0].Status != ob.Processing || rows[0].LeaseToken == nil {
		t.Fatal("claim was not committed")
	}
	stale := ob.Delivery{ID: rows[0].ID, LeaseToken: *rows[0].LeaseToken}
	repo := store.New(db)
	ctx := t.Context()
	time.Sleep(300 * time.Millisecond)
	if !errors.Is(repo.Sent(ctx, stale), ob.ErrLeaseLost) {
		t.Fatal("expired owner accepted")
	}
	n, err := repo.Recover(ctx, 16, 3)
	requireFollowingOK(t, err)
	if n != 2 {
		t.Fatalf("recovered %d", n)
	}
	jobs, err := repo.Claim(ctx, 2, time.Minute)
	requireFollowingOK(t, err)
	if len(jobs) != 2 || jobs[0].Attempts != 2 || jobs[0].LeaseToken == stale.LeaseToken {
		t.Fatal("claim not renewed")
	}
	if !errors.Is(repo.Sent(ctx, stale), ob.ErrLeaseLost) || !errors.Is(repo.Fail(ctx, stale, time.Second, 3, errors.New("stale")), ob.ErrLeaseLost) {
		t.Fatal("stale update accepted")
	}
	for _, j := range jobs {
		requireFollowingOK(t, repo.Sent(ctx, j))
	}
}
