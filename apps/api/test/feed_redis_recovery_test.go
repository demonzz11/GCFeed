package test

import (
	"context"
	"fmt"
	"net"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	app "GCFeed/internal/application/feed"
	feed "GCFeed/internal/domain/feed"
	cache "GCFeed/internal/infra/cache"
	config "GCFeed/internal/infra/config"
	"github.com/redis/go-redis/v9"
)

type dialFault struct {
	down  atomic.Bool
	dials atomic.Int32
}

func (h *dialFault) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		h.dials.Add(1)
		if h.down.Load() {
			return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
		}
		return next(ctx, network, addr)
	}
}
func (*dialFault) ProcessHook(next redis.ProcessHook) redis.ProcessHook { return next }
func (*dialFault) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func TestFeedRedisRecovery(t *testing.T) {
	monitor := followingRedis(t)
	client := cache.NewFeedRedisClient(config.RedisConfig{Addr: monitor.Options().Addr, DB: monitor.Options().DB})
	t.Cleanup(func() { client.Close() })
	fault := new(dialFault)
	fault.down.Store(true)
	client.AddHook(fault)
	id := time.Now().UnixNano()
	item := seedFollowingFeedItems()[0]
	item.VideoID = id
	card, stat := fmt.Sprintf("video:card:v1:%d", id), fmt.Sprintf("video:stat:v1:%d", id)
	t.Cleanup(func() { requireFollowingOK(t, monitor.Del(context.Background(), card, stat).Err()) })
	repo := newMemoryFeedRepo([]*feed.FeedItem{item})
	repo.FollowForTest(id, 100)
	svc := app.New(repo, app.WithFeedCache(cache.NewFeedCache(client)))
	check := func() {
		t.Helper()
		p, err := svc.GetFeed(t.Context(), app.FeedRequest{Scene: feed.SceneFollowing, ViewerID: id})
		if err != nil || len(p.Items) != 1 || p.Items[0].VideoID != id || p.HasMore {
			t.Fatalf("bad fallback or recovery: %+v, %v", p, err)
		}
	}
	for range 4 {
		check()
	}
	if n := fault.dials.Load(); n != 2 {
		t.Fatalf("got %d dials, want two initial failures", n)
	}
	fault.down.Store(false)
	time.Sleep(550 * time.Millisecond)
	check()
	n, err := monitor.Exists(t.Context(), card, stat).Result()
	requireFollowingOK(t, err)
	if n != 2 {
		t.Fatalf("expected both cache fills, found %d", n)
	}
	check()
	if repo.CardCalls() != 5 || repo.StatCalls() != 5 || repo.FollowingCalls() != 6 {
		t.Fatal("expected warm cards/stats and fresh visibility check")
	}
}
