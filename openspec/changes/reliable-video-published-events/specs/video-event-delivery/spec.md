## ADDED Requirements

### Requirement: Atomic publication intent

The API SHALL atomically commit the video, its initial statistics and exactly one Fanout and one Embedding delivery with a common stable event ID and persisted publication time. The API SHALL NOT also publish the video directly.

#### Scenario: Failed destination insert

- **WHEN** either delivery insert fails
- **THEN** neither the video, its initial statistics nor either delivery remains committed

#### Scenario: Concurrent idempotent publication

- **WHEN** the same author concurrently submits a nonempty idempotency key
- **THEN** all successful requests return the same video and only one delivery pair exists

### Requirement: Recoverable delivery ownership

The Relay SHALL claim due work with bounded concurrency, skip locked rows, release transaction locks before network I/O and require a matching unexpired token for completion.

#### Scenario: Relay exits after claim

- **WHEN** a claimant exits and its lease expires
- **THEN** another claimant can recover eligible work and the obsolete owner cannot update the result

#### Scenario: Broker unavailable

- **WHEN** the publisher cannot connect
- **THEN** the API can still commit and the Relay backs off before claiming further deliveries

### Requirement: Independent broker confirmation

The Relay SHALL only mark a target SENT after its persistent mandatory publish receives a positive confirmation without a return. It SHALL bound both socket writes and confirmation waits.

#### Scenario: One destination missing

- **WHEN** RabbitMQ returns an unroutable message and also confirms the publish
- **THEN** that target is retried independently and cannot be marked SENT

#### Scenario: Ambiguous delivery

- **WHEN** a confirmation is lost or the subsequent state update fails
- **THEN** a retry reuses the same event ID and payload and duplicate handling preserves a single index member and a single embedding per video and model

### Requirement: Operational recovery

Exhausted deliveries SHALL remain visible as DEAD until explicit replay. Automatic cleanup SHALL only remove expired SENT records.

#### Scenario: Destination repaired

- **WHEN** an operator replays a DEAD row after repairing its queue
- **THEN** only that row returns to PENDING and a successful delivery becomes SENT
