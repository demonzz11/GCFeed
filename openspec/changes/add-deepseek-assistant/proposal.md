## Why

Users need a conversational way to discover videos and understand what the available catalogue metadata supports.

## What Changes

- Add an authenticated, streaming chat view and a video-specific entry point.
- Give a native DeepSeek client access to bounded, read-only catalogue tools.
- Store user-owned history and enforce cancellation, request limits and usage budgets.

## Impact

The API owns the provider key and the new ai_conversation table. Existing feeds, the recommendation vectorizer, search modes and workers remain independent.
