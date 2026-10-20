#!/usr/bin/env bash
# Install locked project dependencies without lifecycle scripts; run local checks.
set -euo pipefail
if [[ $# -ne 0 ]]; then echo "This script accepts no arguments." >&2; exit 2; fi
cd "$(dirname "$0")/.."
mkdir -p output/v4-tests
log="output/v4-tests/frontend-$(date -u +%Y%m%dT%H%M%SZ).log"
exec > >(tee "$log") 2>&1
echo "Frontend verification; log: $log"
if [[ ! -f web/package-lock.json ]]; then
  echo "NOT READY: frontend lockfile has not been created. No checks passed."
  exit 2
fi
cd web
npm ci --ignore-scripts --no-audit --no-fund
npm run typecheck
npm run test -- --run
npm run build
npm audit --audit-level=high
echo "Frontend verification passed."
