## ADDED Requirements

### Requirement: Authenticated conversations

The service SHALL authenticate requests and restrict history, deletion and regeneration to the conversation owner.

#### Scenario: A stale turn finishes
- **WHEN** a conversation has changed or been cleared during inference
- **THEN** the completion cannot overwrite or recreate it

### Requirement: Grounded catalogue tools

The service SHALL restrict tool execution to validated search and visible video lookups and construct playable cards from database results.

#### Scenario: A recommendation becomes unavailable
- **WHEN** a source video is taken offline
- **THEN** subsequent history reads suppress the affected answer and its cards

#### Scenario: A video has only metadata
- **WHEN** the user asks about the contents
- **THEN** the interface identifies title and description as the available evidence

### Requirement: Bounded streaming

The API SHALL stream answer events, enforce independent AI limits, and propagate cancellation without committing partial output.

#### Scenario: The provider is unavailable
- **WHEN** a key is absent or the provider fails
- **THEN** the assistant reports the failure and normal search and playback continue separately

#### Scenario: A user stops a response
- **WHEN** the client cancels an active generation
- **THEN** the upstream request is cancelled and any previous complete turn remains intact
