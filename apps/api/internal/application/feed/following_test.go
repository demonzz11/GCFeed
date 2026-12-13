package applicationfeed

import (
	domainfeed "GCFeed/internal/domain/feed"
	"testing"
)

func TestFollowingIndexCoverage(t *testing.T) {
	rows := []*domainfeed.FeedPageItem{{VideoID: 3}, {VideoID: 2}}
	for _, tc := range []struct {
		want  string
		index FollowingIndexPage
		sql   []*domainfeed.FeedPageItem
	}{
		{"empty", FollowingIndexPage{Items: rows}, nil},
		{"missing", FollowingIndexPage{MissingSources: 2}, rows},
		{"partial", FollowingIndexPage{MissingSources: 1, Items: rows[1:]}, rows},
		{"partial", FollowingIndexPage{Items: []*domainfeed.FeedPageItem{{VideoID: 2}, {VideoID: 1}}}, rows},
		{"partial", FollowingIndexPage{Invalid: true, Items: rows}, rows},
		{"trimmed", FollowingIndexPage{Trimmed: true, Items: rows[:1]}, rows},
		{"hit", FollowingIndexPage{Trimmed: true, Items: rows}, rows},
	} {
		if got := tc.index.coverage(tc.sql); got != tc.want {
			t.Errorf("%+v: got %q, want %q", tc.index, got, tc.want)
		}
	}
}
