## ADDED Requirements

### Requirement: Stable following order

The service SHALL paginate in descending persisted publication time and descending full video ID using an exclusive cursor.

#### Scenario: Ties across a page boundary

- **WHEN** videos share a timestamp or the last six ID digits or differ within one second
- **THEN** Redis and MySQL produce the same order for indexed rows and a static traversal returns each eligible video once

### Requirement: Bounded recovery

The service SHALL treat Redis as candidate data and use at most two ordered page queries of at most limit plus one rows each.

#### Scenario: Incomplete or trimmed candidates

- **WHEN** an inbox or outbox is absent, contains a gap, fails or has trimmed older rows
- **THEN** the response includes eligible rows in database order and only reports the end after database verification

### Requirement: Current visibility

The service SHALL enforce active follows and published video status in the database page read.

#### Scenario: Delayed fanout or backfill

- **WHEN** a follow has been revoked or a video taken offline or deleted before the page query
- **THEN** stale indexes and cached cards cannot return it

### Requirement: Isolated index versions

Redis following writers and readers SHALL use v2 keys without interpreting v1 scores.

#### Scenario: Cold deployment

- **WHEN** only v1 data exists
- **THEN** the API can continue with the existing cursor against MySQL
