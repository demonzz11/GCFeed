# Delivery design

The domain event uses the persisted publication timestamp and a single ID. The video repository serializes it once and inserts one JSON snapshot per destination within the existing GORM transaction. A unique video/type/target constraint assumes one publication per video. Existing API idempotency still depends on a supplied key.

Relay lanes connect before claiming, use short MySQL 8.4 READ COMMITTED locking transactions with SKIP LOCKED, then publish outside the transaction. Each lane owns a TCP connection, a confirm channel and one outstanding message. Closing the socket bounds stalled writes in amqp091-go v1.10.0. The client synchronously enqueues a mandatory return before the matching confirmation. The publisher checks that buffered return after reading the confirm. It discards ambiguous channels.

The RabbitMQ default exchange addresses each queue by name. This isolates a missing binding or queue from the other target. The original topic bindings remain for old producers. Future subscribers require an explicit delivery contract.

Lease expiry and lost confirmations can cause duplicates. The existing deterministic Redis member and video/model upsert absorb replays. Workers check current publication status before handling delayed events. Fanout preheats cards only to avoid overwriting newer interaction counts. Consumer retry policy and reconciliation of historical videos remain outside this change.

See [architecture and state transitions](../../../docs/architecture.md#video-outbox) and [acceptance notes](../../../docs/benchmarks/video-outbox.md).
