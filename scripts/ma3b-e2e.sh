#!/usr/bin/env bash
# App2it sign-in browser tests: local only; no AWS, no deployment.
# Needs Keycloak (started by internal/testutil) and Playwright's Chromium.
set -euo pipefail
if [[ $# -ne 0 ]]; then echo "This script accepts no arguments." >&2; exit 2; fi
cd "$(dirname "$0")/.."
make web-build
npm --prefix sdk/node ci --ignore-scripts --no-audit --no-fund
npm --prefix web exec -- playwright install chromium
npm --prefix web exec -- playwright test -c web/playwright.appauth.config.ts
