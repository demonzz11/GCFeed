# Change: Add optional semantic video search

## Why

Keyword search cannot retrieve a concept absent from the title and description. Character hashing used by recommendations is a separate representation. An external embedding request can fail or incur cost after a video has already committed.

## What Changes

- Add versioned, durable indexing jobs to the existing publication consumer and run them independently in the Worker.
- Add a gated DashScope adapter, deterministic mock and atomic, shared cost reservations.
- Serve explicit semantic searches from bounded immutable snapshots, preserving keyword fallback and current MySQL visibility.

## Impact

Two new MySQL tables. Reuse video_embedding and Redis pagination. No bulk migration of videos, no new middleware, no fusion or generative output. Existing recommendations keep their hash model. Human review of the provisional 33-query labels moves to 3.3.
