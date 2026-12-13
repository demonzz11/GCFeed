#!/usr/bin/env bash
# Separate output directories. Never overwrite an acceptance run.
set -euo pipefail
cd "$(dirname "$0")/.."
case "${1:---offline}" in
  --offline|--mock-24)
    unset DASHSCOPE_API_KEY GCFEED_PAID_EMBEDDING GCFEED_BUDGET_DSN
    mode=${1:---offline}
    export GCFEED_HYBRID_EVAL="${mode#--}"
    ;;
  --paid-24)
    [[ ${GCFEED_PAID_EMBEDDING:-} == authorized ]] || { echo "Explicit paid authorization required" >&2; exit 2; }
    : "${DASHSCOPE_API_KEY:?}" "${DASHSCOPE_ENDPOINT:?}" "${GCFEED_BUDGET_DSN:?}"
    export GCFEED_HYBRID_EVAL=paid-24
    ;;
  *) echo "Use --offline, --mock-24 or --paid-24" >&2; exit 2 ;;
esac
(cd docs/benchmarks/hybrid && sha256sum -c frozen.sha256)
unset GCFEED_SEMANTIC_SMOKE
GCFEED_HYBRID_OUT=$(mktemp -d /tmp/gcfeed-eval.XXXXXXXX)
export GCFEED_HYBRID_OUT
echo "Results in $GCFEED_HYBRID_OUT"
bash scripts/test-following.sh -p 1 -tags 'semantic_smoke hybrid_eval' -v -run '^TestHybridEvaluation$' 2>&1 | tee "$GCFEED_HYBRID_OUT/run.log"
python3 scripts/score-hybrid.py "$GCFEED_HYBRID_OUT/$GCFEED_HYBRID_EVAL.jsonl"
cat "$GCFEED_HYBRID_OUT/$GCFEED_HYBRID_EVAL.summary.tsv"
