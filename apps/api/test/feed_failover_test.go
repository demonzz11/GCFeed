package test

import (
	"context"
	"errors"
	"io"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	app "GCFeed/internal/application/feed"
	feed "GCFeed/internal/domain/feed"
)

// Unimplemented optional calls panic. A failed read must suppress all of them,
// including the timeline double check and every write-back.
type failingCache struct {
	app.FeedCache
	calls int
	down  bool
}

func (c *failingCache) ListFollowingIndexPage(context.Context, int64, []int64, *feed.TimelineCursor, int) (app.FollowingIndexPage, error) {
	c.calls++
	if c.down {
		return app.FollowingIndexPage{}, io.EOF
	}
	return app.FollowingIndexPage{MissingSources: 1}, nil
}

func (c *failingCache) GetPage(context.Context, string) (*app.FeedPage, bool, error) {
	c.calls++
	return nil, false, io.EOF
}

func TestFeedCacheFailoverAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := newMemoryFeedRepo(seedFollowingFeedItems())
		repo.FollowForTest(42, 100)
		repo.FollowForTest(42, 200)
		repo.SetViewerActionForTest(42, 4, true, false)
		cache := &failingCache{down: true}
		svc := app.New(repo, app.WithFeedCache(cache))
		plain := app.New(repo)
		request := app.FeedRequest{ViewerID: 42, Limit: 2, Scene: feed.SceneFollowing}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if p, err := svc.GetFeed(ctx, request); p != nil || !errors.Is(err, context.Canceled) || cache.calls != 0 {
			t.Fatalf("canceled request %v %v", p, err)
		}
		check := func() *app.FeedResult {
			t.Helper()
			want, err := plain.GetFeed(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			got, err := svc.GetFeed(t.Context(), request)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, %v, want %+v", got, err, want)
			}
			return got
		}
		first := check()
		request.Cursor = first.NextCursor
		check()
		request.Cursor = ""
		// Remove a follow while open. The SQL path must still enforce it.
		repo.mu.Lock()
		delete(repo.following[42], 100)
		repo.mu.Unlock()
		check()
		if cache.calls != 2 || repo.FollowingPullAuthorCalls() != 2 {
			t.Fatalf("open circuit accessed index: %d", cache.calls)
		}
		cache.down = false
		cache.FeedCache = newMemoryFeedCache()
		time.Sleep(time.Second)
		for range 12 {
			check()
		}
		if cache.calls != 14 {
			t.Fatalf("did not resume cache reads: %d", cache.calls)
		}
	})
}

func TestTimelineFailoverSkipsDoubleCheck(t *testing.T) {
	cache := new(failingCache)
	repo := newMemoryFeedRepo(seedFeedItems())
	svc := app.New(repo, app.WithFeedCache(cache))
	p, err := svc.GetTimelineFeed(t.Context(), "", 2)
	if err != nil || len(p.Items) != 2 || cache.calls != 1 || repo.CardCalls() != 1 || repo.StatCalls() != 1 {
		t.Fatalf("timeline failover %v, %v, calls %d", p, err, cache.calls)
	}
}

// Simulate a failure after both batch reads returned ordinary misses.
type failedCardFill struct {
	*memoryFeedCache
	fills int
}

func (c *failedCardFill) SetCards(context.Context, map[int64]*feed.FeedCard, time.Duration) error {
	c.fills++
	return io.EOF
}

func (c *failedCardFill) SetStats(context.Context, map[int64]*feed.FeedStat, time.Duration) error {
	panic("stat fill after a card write failure")
}

func TestCacheFillFailureStillLoadsStatsAndHotRanking(t *testing.T) {
	repo := newMemoryFeedRepo(seedFollowingFeedItems())
	repo.FollowForTest(42, 100)
	cache := &failedCardFill{memoryFeedCache: newMemoryFeedCache()}
	cache.SetHotWindowItems([]*feed.FeedPageItem{{VideoID: 1, HotScore: 51}})
	svc := app.New(repo, app.WithFeedCache(cache))
	for range 3 {
		p, err := svc.GetFeed(t.Context(), app.FeedRequest{Scene: feed.SceneFollowing, ViewerID: 42})
		if err != nil || len(p.Items) != 2 || p.Items[0].LikeCount != 4 {
			t.Fatalf("incomplete following page %v %v", p, err)
		}
	}
	if cache.fills != 2 || repo.StatCalls() != 3 {
		t.Fatalf("fills %d stats %d", cache.fills, repo.StatCalls())
	}
	p, err := svc.GetFeed(t.Context(), app.FeedRequest{Scene: feed.SceneHot})
	if err != nil || len(p.Items) != 1 || p.Items[0].VideoID != 1 || p.Items[0].HotScore != 51 || repo.HotCalls() != 0 {
		t.Fatalf("lost hot window %v %v", p, err)
	}
}
