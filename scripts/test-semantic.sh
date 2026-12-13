#!/usr/bin/env bash
# Default is offline inference. Paid mode is limited to the pinned lesson manifest.
set -euo pipefail
cd "$(dirname "$0")/.."
case "${1:---mock}" in
  --mock)
    unset GCFEED_SEMANTIC_SMOKE DASHSCOPE_API_KEY GCFEED_PAID_EMBEDDING GCFEED_BUDGET_DSN
    bash scripts/test-outbox.sh -tags=semantic_smoke -v -run '^Test(Semantic|HeapReference|ConcurrentSwitch|Mock|HTTPContract)'
    ;;
  --paid-24-lessons)
    [[ "${GCFEED_PAID_EMBEDDING:-}" == authorized ]] || { echo "Explicit paid opt-in required" >&2; exit 2; }
    : "${DASHSCOPE_API_KEY:?}" "${DASHSCOPE_ENDPOINT:?}" "${GCFEED_BUDGET_DSN:?}"
    export GCFEED_SEMANTIC_SMOKE=paid-24
    bash scripts/test-following.sh -p 1 -tags=semantic_smoke -v -run '^TestSemanticSmoke$'
    ;;
  *) echo "Use --mock or --paid-24-lessons" >&2; exit 2 ;;
esac
