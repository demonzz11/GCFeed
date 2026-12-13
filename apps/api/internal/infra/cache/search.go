package infracache

import (
	"context"
	"encoding/json"
	"errors"

	domain "GCFeed/internal/domain/search"
	"github.com/redis/go-redis/v9"
)

type SearchSnapshots struct{ client *redis.Client }

func NewSearchSnapshots(client *redis.Client) *SearchSnapshots { return &SearchSnapshots{client} }

// Non-sliding five-minute quotas. Do not evict another user's active session
// to admit a search. At window boundaries two generations can coexist.
var saveSearch = redis.NewScript(`
if tonumber(redis.call('GET',KEYS[1]) or '0') >= 10000 or
   tonumber(redis.call('GET',KEYS[2]) or '0') >= 32 then return 0 end
for i=1,2 do
 if redis.call('INCR',KEYS[i]) == 1 then redis.call('EXPIRE',KEYS[i],300) end
end
redis.call('SET',KEYS[3],ARGV[1],'EX',300)
return 1`)

const snapshotPrefix = "search:session:v1:"

func (s *SearchSnapshots) Save(ctx context.Context, id, owner string, snapshot domain.Snapshot) error {
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	keys := []string{"search:quota:v1:global", "search:quota:v1:" + owner, snapshotPrefix + id}
	n, err := saveSearch.Run(ctx, s.client, keys, payload).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrUnavailable
	}
	return nil
}

func (s *SearchSnapshots) Load(ctx context.Context, id string) (domain.Snapshot, error) {
	var snap domain.Snapshot
	payload, err := s.client.Get(ctx, snapshotPrefix+id).Bytes()
	if errors.Is(err, redis.Nil) {
		return snap, domain.ErrExpired
	}
	if err != nil || len(payload) > 32768 || json.Unmarshal(payload, &snap) != nil || len(snap.IDs) > domain.MaxCandidates {
		return domain.Snapshot{}, domain.ErrUnavailable
	}
	return snap, nil
}
