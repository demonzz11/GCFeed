## 1. Producer
- [x] 1.1 Register the indexed Outbox model in AutoMigrate and write both targets within Save.
- [x] 1.2 Remove direct video publishing and verify idempotency, time precision and transaction rollback.

## 2. Worker
- [x] 2.1 Implement bounded claims, lease fencing, retry, expiry recovery and SENT-only cleanup.
- [x] 2.2 Confirm each destination, handle returns and bound blocked writes on dedicated connections.
- [x] 2.3 Expose metrics, operator replay and consumer visibility checks.

## 3. Verification
- [x] 3.1 Exercise rollback, claim competition, process exit, broker outage, missing queues, lost confirms and duplicate handling using disposable middleware.
- [x] 3.2 Run Go tests, race detection, vet and OpenSpec validation. Record rollout and limits.
