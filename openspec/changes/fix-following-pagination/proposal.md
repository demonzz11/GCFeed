## Why

Redis v1 discards fractional seconds and all but six ID digits before applying LIMIT. An exclusive score cursor loses ties. A single nonempty source can also hide newer rows, end pagination early or expose a stale inbox entry.

## What Changes

- Version the two Redis indexes and seek by the exact published time and full ID.
- Use the candidate page to bound a MySQL eligibility and gap check. Recover from missing sources, delayed writes and trimmed history.
- Preserve the HTTP cursor, small-author push, large-author pull and bounded follow backfill.

## Capabilities

### New Capabilities

- `following-feed` covers authenticated following pagination.

## Impact

Feed reads, video publish timestamps, Redis index writers and readers, integration tests and architecture documentation. No schema migration.
