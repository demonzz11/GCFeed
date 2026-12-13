## ADDED Requirements

### Requirement: Durable semantic indexing

The Worker SHALL persist a task for the current published content before acknowledging the embedding event. The remote model SHALL run outside the delivery handler and database transaction.

#### Scenario: Retried delivery
- **WHEN** a task insert fails and RabbitMQ redelivers a valid event
- **THEN** one task exists for that video and model, and a matching READY vector is reused

#### Scenario: Expired or obsolete worker
- **WHEN** a lease expires, the content changes, or the video goes offline
- **THEN** the old token cannot commit a vector or mark the newer revision READY

#### Scenario: Storage failure
- **WHEN** the embedding upsert fails
- **THEN** the READY transition rolls back

### Requirement: Bounded provider use

The service SHALL require explicit authorization, validated inputs, a timeout and an atomic common budget before paid requests.

#### Scenario: Ambiguous provider outcome
- **WHEN** a timeout or malformed response prevents reliable settlement
- **THEN** the initial maximum debit remains allocated

#### Scenario: Mock execution
- **WHEN** the deterministic test provider is selected
- **THEN** no paid request is sent and the response identifies mock results

### Requirement: Exact semantic retrieval

The API SHALL search a bounded immutable snapshot of normalized vectors for one model and dimension, break ties by descending video ID and revalidate current publication and content state on each page.

#### Scenario: Semantic dependency unavailable
- **WHEN** the index exceeds capacity, is not ready, or the provider or budget is unavailable
- **THEN** the first search falls back to keywords and reports the actual mode and reason

#### Scenario: Changed index during pagination
- **WHEN** a snapshot is continued after a background refresh
- **THEN** its original ranking and generation remain fixed and obsolete revisions are skipped

#### Scenario: Redis unavailable
- **WHEN** the first page cannot be persisted
- **THEN** return the available first page without a continuation and disclose pagination unavailability
