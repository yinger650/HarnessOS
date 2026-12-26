#!/usr/bin/env bash
# Run from any directory in a checkout with dependencies installed.
set -euo pipefail
cd "$(dirname "$0")/.."
base=${1:-origin/main}
args=(--base "$base")
if [[ "${IS_FIX:-}" == true || "${2:-}" == --fix ]]; then
  args+=(--fix)
fi
python3 tools/quality.py "${args[@]}"
python3 tools/check.py
python3 -m unittest discover -s tests -p 'test_*.py' -v
mkdir -p evidence
out=$(mktemp -d evidence/quality.XXXXXXXX)
echo "Local evidence: $out/smoke"
python3 .agents/skills/hos-service/scripts/smoke.py --out "$out/smoke"
make ci
