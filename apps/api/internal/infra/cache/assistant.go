package infracache

import (
	a "GCFeed/internal/domain/assistant"
	"context"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

type AssistantQuota struct {
	Client                             *redis.Client
	PerMinute, DailyCalls, DailyTokens int
}

var admitAI = redis.NewScript(`
local n=redis.call("INCR",KEYS[1])
if n==1 then redis.call("EXPIRE",KEYS[1],60) end
return n`)

func (q AssistantQuota) Admit(ctx context.Context, uid int64) error {
	if q.Client == nil {
		return a.Unavailable
	}
	n, err := admitAI.Run(ctx, q.Client, []string{"ai:rate:" + strconv.FormatInt(uid, 10)}).Int()
	if err != nil {
		return a.Unavailable
	}
	if n > q.PerMinute {
		return a.Limited
	}
	return nil
}

var reserveAI = redis.NewScript(`
local calls=tonumber(redis.call("HGET",KEYS[1],"calls") or 0)
local tokens=tonumber(redis.call("HGET",KEYS[1],"tokens") or 0)
if calls>=tonumber(ARGV[1]) or tokens+tonumber(ARGV[3])>tonumber(ARGV[2]) then return 0 end
redis.call("HINCRBY",KEYS[1],"calls",1)
redis.call("HINCRBY",KEYS[1],"tokens",ARGV[3])
redis.call("EXPIRE",KEYS[1],172800)
return 1`)
var settleAI = redis.NewScript(`
if redis.call("EXISTS",KEYS[1])==1 then
 redis.call("HINCRBY",KEYS[1],"tokens",ARGV[1])
 redis.call("HINCRBY",KEYS[1],"used",ARGV[2])
end
return 1`)

func (q AssistantQuota) Reserve(ctx context.Context, n int) (func(int), error) {
	key := []string{"ai:budget:" + time.Now().UTC().Format("20060102")}
	ok, err := reserveAI.Run(ctx, q.Client, key, q.DailyCalls, q.DailyTokens, n).Int()
	if err != nil {
		return nil, a.Unavailable
	}
	if ok != 1 {
		return nil, a.Limited
	}
	return func(actual int) {
		if actual <= 0 {
			return
		}
		c, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		// A failed settlement leaves the full reservation in place.
		settleAI.Run(c, q.Client, key, actual-n, actual)
	}, nil
}
