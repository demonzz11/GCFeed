## Context

The old Redis test double sorted in memory. A one-item seek on real Redis returned only 2000001 for simultaneous IDs 2000001 and 1000001. A full candidate page can still omit the newest publication.

## Decisions

Use equal scores and fixed-width UTC time, video ID and author ID. Exclude the entire cursor prefix. Use the persisted timestamp in new publish events. Treat source presence and trimming as hints only. A full candidate window supplies an inclusive lower bound for one ordered SQL query. A short validated window triggers one retry from the original cursor without that bound. Missing or short candidates go directly to the ordinary SQL page. Both queries enforce visibility and return at most limit + 1 rows. Only MySQL can confirm an empty result.

## Risks / Trade-offs

Each page needs a database visibility check. LIMIT bounds transferred rows, not optimizer scan cost. Each response uses the last successful page query's snapshot. Concurrent mutations across requests do not have snapshot isolation. Old workers may populate only v1 during deployment. Readers recover from MySQL and ignore v1.

## Verification

The original revision `8cf995c` passed its existing Following and Fanout tests. The Redis 7.4 regression probe failed on same-time ID wrap, matching suffixes, nanosecond order and a year-2326 score above 2^53. The service fixture failed on each missing source, an omitted row in a full page and a late write after unfollow.

Run `./scripts/test-following.sh -race -run 'Following|Fanout|Backfill' -v` from the repository root. The integration suite compares 1500 retained candidates directly with SQL and checks the complete 1512-video traversal after trimming. It pauses both fanout and backfill around a committed unfollow and verifies visibility again after refollow, deletion and offline status changes. The publisher delivers to a Go channel in the test. Broker delivery is outside this check.
