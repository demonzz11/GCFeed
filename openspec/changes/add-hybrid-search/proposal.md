## Why

Literal search misses paraphrases. Exact vector search always produces nearest neighbours, including weak matches. The project needs an optional combined mode and a reproducible way to measure both recall and incorrect suggestions.

## What Changes

- Add hybrid retrieval with independent deadlines, weighted reciprocal rank fusion and an explicit similarity floor.
- Reuse the existing semantic index, SQL visibility checks, signed snapshots and Web search page.
- Freeze a graded evaluation set and provide offline, mock and explicitly authorized small comparison runs.

## Impact

Only search clients opt into the new mode. Keyword remains the default. No new storage services, migrations, feed changes or automatic model activation.
