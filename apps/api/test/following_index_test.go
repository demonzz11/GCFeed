package test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	applicationfeed "GCFeed/internal/application/feed"
	domainfeed "GCFeed/internal/domain/feed"
	infracache "GCFeed/internal/infra/cache"

	"github.com/redis/go-redis/v9"
)

func followingRedis(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("GCFEED_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("requires a dedicated Redis via GCFEED_TEST_REDIS_ADDR")
	}
	client := redis.NewClient(&redis.Options{Addr: addr, DB: 15})
	t.Cleanup(func() { client.Close() })
	return client
}

func TestFollowingRedisOrder(t *testing.T) {
	client := followingRedis(t)
	cache := infracache.NewFeedCache(client)
	ctx := t.Context()
	base := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name          string
		first, second int64
		delta         time.Duration
		at            time.Time
	}{
		{"equal_time", 1000000, 999999, 0, base},
		{"equal_suffix", 2000001, 1000001, 0, base},
		{"subsecond", 1, 99, time.Nanosecond, base},
		{"large_id", 1<<53 + 1, 1 << 53, 0, base},
		{"score_above_2pow53", 1000001, 1000000, 0, base.AddDate(300, 0, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viewer := time.Now().UnixNano()
			t.Cleanup(func() {
				requireFollowingOK(t, client.Del(context.Background(), fmt.Sprintf("feed:following:inbox:v2:{%d}", viewer)).Err())
			})
			for _, item := range []*domainfeed.FeedPageItem{
				{VideoID: tc.first, PublishedAt: tc.at.Add(tc.delta)},
				{VideoID: tc.second, PublishedAt: tc.at},
			} {
				if err := cache.AddInboxItems(ctx, 77, []int64{viewer}, item, 1000); err != nil {
					t.Fatal(err)
				}
			}
			var got []int64
			var cursor *domainfeed.TimelineCursor
			for range 3 {
				page, err := cache.ListFollowingIndexPage(ctx, viewer, nil, cursor, 1)
				if err != nil {
					t.Fatal(err)
				}
				items := page.Items
				if len(items) == 0 {
					break
				}
				got = append(got, items[0].VideoID)
				cursor = &domainfeed.TimelineCursor{PublishedAt: items[0].PublishedAt, VideoID: items[0].VideoID}
			}
			if want := []int64{tc.first, tc.second}; !slices.Equal(got, want) {
				t.Fatalf("Redis IDs %v, want %v", got, want)
			}
		})
	}
}

func TestFollowingMissingAndStale(t *testing.T) {
	seed := seedFollowingFeedItems()
	for _, tc := range []struct {
		name                string
		inbox, outbox, want []int64
	}{
		{"missing_inbox", nil, []int64{4, 1}, []int64{4, 2, 1}},
		{"missing_outbox", []int64{2}, nil, []int64{4, 2, 1}},
		{"hole_in_full_page", []int64{2}, []int64{1}, []int64{4, 2, 1}},
		{"late_unfollowed", []int64{3, 2}, []int64{4, 1}, []int64{4, 2, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newMemoryFeedRepo(seed)
			repo.FollowForTest(42, 100)
			repo.FollowForTest(42, 200)
			repo.SetFollowerCountForTest(100, domainfeed.BigCreatorFollowerThreshold)
			cache := newMemoryFeedCache()
			for _, id := range tc.inbox {
				cache.AddInboxItemsForTest([]int64{42}, feedPageItemFromFeedItem(seed[id-1]))
			}
			for _, id := range tc.outbox {
				cache.AddAuthorOutboxItemForTest(100, feedPageItemFromFeedItem(seed[id-1]))
			}
			svc := applicationfeed.New(repo, applicationfeed.WithFeedCache(cache))
			checkFollowingPages(t, svc, 42, 1, tc.want)
		})
	}
}

func checkFollowingPages(t *testing.T, svc *applicationfeed.Service, viewer int64, limit int, want []int64) {
	t.Helper()
	req := applicationfeed.FeedRequest{ViewerID: viewer, Scene: domainfeed.SceneFollowing, Limit: limit}
	for offset := 0; ; offset += limit {
		page, err := svc.GetFeed(t.Context(), req)
		requireFollowingOK(t, err)
		end := min(offset+limit, len(want))
		if len(page.Items) != end-offset || page.HasMore != (end < len(want)) {
			t.Fatalf("offset %d: size=%d more=%v, want size=%d more=%v", offset, len(page.Items), page.HasMore, end-offset, end < len(want))
		}
		for i, item := range page.Items {
			if item.VideoID != want[offset+i] {
				t.Fatalf("offset %d: got %d, want %d", offset+i, item.VideoID, want[offset+i])
			}
		}
		if !page.HasMore {
			return
		}
		if page.NextCursor == "" || page.NextCursor == req.Cursor {
			t.Fatalf("cursor did not advance at %d", offset)
		}
		req.Cursor = page.NextCursor
	}
}

type unavailableFollowingRepo struct{ *memoryFeedRepo }

func (r unavailableFollowingRepo) ListFollowingPage(context.Context, int64, *domainfeed.TimelineCursor, *domainfeed.TimelineCursor, int) ([]*domainfeed.FeedPageItem, error) {
	return nil, errors.New("visibility query failed")
}

func TestFollowingWindowRecovery(t *testing.T) {
	seed := seedFollowingFeedItems()
	repo := newMemoryFeedRepo(seed)
	repo.FollowForTest(42, 200)
	cache := newMemoryFeedCache()
	// Two stale rows fill limit+1. The only eligible video is below the floor.
	for _, i := range []int{3, 2} {
		cache.AddInboxItemsForTest([]int64{42}, feedPageItemFromFeedItem(seed[i]))
	}
	svc := applicationfeed.New(repo, applicationfeed.WithFeedCache(cache))
	checkFollowingPages(t, svc, 42, 1, []int64{2})
	if repo.FollowingCalls() != 2 || repo.followingWindowCalls != 1 {
		t.Fatal("expected one interval query and one retry")
	}

	failed := applicationfeed.New(unavailableFollowingRepo{repo}, applicationfeed.WithFeedCache(cache))
	page, err := failed.GetFeed(t.Context(), applicationfeed.FeedRequest{ViewerID: 42, Scene: domainfeed.SceneFollowing, Limit: 1})
	if page != nil || !errors.Is(err, applicationfeed.ErrLoadFeedFailed) {
		t.Fatalf("returned unverified data: %+v %v", page, err)
	}

	for author := int64(1000); author < 1033; author++ {
		repo.FollowForTest(42, author)
		repo.SetFollowerCountForTest(author, domainfeed.BigCreatorFollowerThreshold)
	}
	checkFollowingPages(t, svc, 42, 1, []int64{2})
	if repo.FollowingCalls() != 3 || repo.followingWindowCalls != 1 {
		t.Fatal("expected direct SQL beyond the outbox budget")
	}
}
