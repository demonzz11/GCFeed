## Decisions

A video and embedding space identify a task. The authoritative title and description determine its hash. The transaction issuing a lease ends before the network request. Completion checks the current video, revision, hash, unexpired token and task state in the same transaction as the vector upsert.

The API compares a bounded manifest in one consistent read and loads changed vector payloads only. Readers share normalized float32 slices. A min-heap selects exact matches with descending video ID ties. Semantic result pages retain their requested and actual modes, model, index generation and per-item revisions. MySQL checks current state on every page.

## Costs and recovery

Default indexing and semantic queries are off. An authorized call reserves one invocation, the maximum supported tokens for the batch and their configured cost. Unknown outcomes keep the full debit. A lost response cannot guarantee exactly-once billing. See docs/modules/semantic.md for operator controls and docs/benchmarks/semantic.md for test boundaries.
