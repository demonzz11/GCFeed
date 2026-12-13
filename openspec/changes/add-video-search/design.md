## Decisions

Use a stored projection of title and description to preserve indexable pairs under the default stopwords. Check original field boundaries after full-text recall. Order by score, stored publication time and ID descending. Return up to 200 candidates through five-minute snapshots. An HMAC binds query, owner, random session and offset. MySQL card hydration applies current visibility on every page. Use the same public video endpoint on direct playback.

## Risks

The first DDL can rebuild video. Schedule it before concurrent application starts. Large posting lists still require filtering and sorting. A search session can expire while a user watches a video. Return an explicit restart action. Revisit retrieval quality only with independently reviewed labels. See docs/modules/search.md and docs/benchmarks/search.md.
