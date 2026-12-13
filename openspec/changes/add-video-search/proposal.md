# Change: Search published videos

## Why

The Web search box could not retrieve real videos. Feed candidate selection and recent-exposure exclusions do not represent a keyword search.

## What Changes

- Add public keyword search, identity-bound snapshots, Web results and direct playback.
- Verify the parser, migration, query plans, term accuracy, visibility and failure behavior in isolated stores.
- Require the existing internal token on recommendation and exposure endpoints.

## Impact

MySQL needs an additive generated column and ngram FULLTEXT index. Existing internal clients must configure a private token. No new services, model calls or changes to Feed retrieval.
