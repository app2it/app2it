#!/usr/bin/env bash
# Browser acceptance against the local test server, never a hosted installation.
set -euo pipefail
if [[ $# -ne 0 ]]; then echo "This script accepts no arguments." >&2; exit 2; fi
cd "$(dirname "$0")/.."
mkdir -p output/v4-tests
log="output/v4-tests/browser-$(date -u +%Y%m%dT%H%M%SZ).log"
exec > >(tee "$log") 2>&1
echo "Browser acceptance; log: $log"
if [[ ! -f web/package-lock.json || ! -f web/playwright.config.ts ]]; then
  echo "NOT READY: browser acceptance harness has not been created. No checks passed."
  exit 2
fi
export APP2IT_E2E_BASE_URL=http://127.0.0.1:4173
export APP_ENV=test
cd web
npm ci --ignore-scripts --no-audit --no-fund
npm exec --no -- playwright install chromium
npm run build
npm run test:e2e
echo "Browser acceptance passed."
