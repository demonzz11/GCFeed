## ADDED Requirements

### Requirement: Bounded hybrid recall

The Search API SHALL support opt-in hybrid mode with concurrent retrieval, per-lane limits, deadlines, a configurable cosine floor and deterministic weighted reciprocal rank fusion.

#### Scenario: Overlap and weak candidates
- **WHEN** both lanes return the same ID or a vector falls below the floor
- **THEN** the ID appears at most once, each lane contributes at most once, and weak vectors have no contribution
- **AND** tied scores are ordered by descending video ID

#### Scenario: Partial availability
- **WHEN** a lane fails or times out and the other succeeds
- **THEN** the response and Web page identify the actual lane and degradation reason
- **AND** an empty successful result is allowed

#### Scenario: Both dependencies fail
- **WHEN** both retrieval dependencies fail for a valid supported query
- **THEN** the API reports unavailability without claiming successful hybrid retrieval

### Requirement: Safe hybrid pagination

Search SHALL bind cursors to identity, mode and query and preserve ranking metadata while validating visibility and content on every page.

#### Scenario: Content changes during pagination
- **WHEN** a later page includes a deleted, offline or edited video
- **THEN** it is skipped without rerunning the model or reordering the remaining snapshot

#### Scenario: Index refresh or model change
- **WHEN** a vector-backed snapshot is read after a refresh in the same model space
- **THEN** it keeps its initial generation and ranks
- **AND** a different model space requires a new search

### Requirement: Reproducible comparison

Evaluation SHALL separate tuning and acceptance labels, distinguish AI-generated grades from reviewed judgments, and compare arms only on common inputs.

#### Scenario: Offline evaluation
- **WHEN** a mock provider exercises the semantic and hybrid paths
- **THEN** no semantic quality score or paid usage is attributed to the mock
- **AND** missing judgments and incomplete index coverage invalidate a comparison

#### Scenario: Restricted real trial
- **WHEN** real evaluation is explicitly enabled
- **THEN** only the pinned lesson documents and small query set may be sent through the shared budget guard
- **AND** the two vector-based arms share each query call and a degraded run cannot count as complete
