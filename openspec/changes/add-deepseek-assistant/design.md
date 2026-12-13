## Decisions

Use POST with bearer authentication and fetch-based SSE. Support one tool round per turn. Only the server resolves visible cards and player URLs. Pass title and description as untrusted data. The catalogue has no transcript source.

MySQL stores a bounded turn list and uses an owner-scoped revision check. Redis accounts for per-user starts and provider usage. Fail closed for new generations if the budget store is unavailable. See docs/modules/assistant.md for the wire format, limits, privacy boundaries and rollout.
