## ADDED Requirements

### Requirement: Search published video metadata

The API SHALL search indexed title and description for all validated terms and order matching published videos by relevance, publication time and video ID descending.

#### Scenario: Technical terms
- **WHEN** a viewer searches for Go, C++, C#, AI, gRPC, MVCC or Redis
- **THEN** the API returns matching visible videos with author profiles and counts, rejecting unrelated token fragments

#### Scenario: Invalid input
- **WHEN** a query exceeds 64 characters or eight terms, has no valid term, contains single-character terms, or the requested page size is outside 1 through 50
- **THEN** the API returns 400

### Requirement: Bound snapshot pagination

The system SHALL bind signed pagination to the viewer and query, retain at most 200 IDs for five minutes, and revalidate every page against current MySQL visibility.

#### Scenario: Deletion during traversal
- **WHEN** an unseen video is deleted or taken offline
- **THEN** it is skipped and remaining visible snapshot entries fill the page in stable order without duplicates

#### Scenario: Cursor misuse or expiry
- **WHEN** a cursor is tampered with or used by a different viewer or query
- **THEN** the API returns 400
- **AND** a valid cursor for an expired snapshot returns 410 with restart instructions

#### Scenario: Snapshot store unavailable
- **WHEN** Redis cannot persist a multi-page result
- **THEN** the API serves the first page with explicit pagination unavailability and no cursor

### Requirement: Navigate and play search results

Web SHALL support Enter, query URLs, history, loading, errors, empty results, pagination and direct playback.

#### Scenario: Switching keywords
- **WHEN** a prior response arrives after another search
- **THEN** only the current query can populate the results

#### Scenario: Open a result
- **WHEN** a viewer opens or reloads a video URL
- **THEN** Web requests the public detail and plays its media or reports that the video is unavailable

### Requirement: Authenticate internal recommendation operations

The API SHALL require the configured internal service token for candidate, decision and exposure operations.

#### Scenario: Untrusted caller
- **WHEN** an unauthenticated caller supplies a user ID in the body
- **THEN** all three routes reject the request with 401 and persist no exposure
