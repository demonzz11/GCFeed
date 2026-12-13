# Change: Recover video publication deliveries

## Why

A committed video could lose its publication event if the optional RabbitMQ publisher failed. Retrying the same author and idempotency key returns the existing video without another send.

## What Changes

- Commit two delivery records with the video and initial statistics.
- Dispatch from the existing Worker with leased claims and confirmed, targeted RabbitMQ publishes.
- Use the existing Fanout and Embedding queues and idempotent writes. Expose failures and a single-row replay command.

## Impact

The HTTP status and payload stay compatible. Success guarantees a committed publication intent. New API instances stop broadcasting video publications on the topic exchange. Deploy the additive migration and compatible Worker first. No change to Feed reads, interaction or exposure delivery.
