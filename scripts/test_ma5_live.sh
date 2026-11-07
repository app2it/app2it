#!/usr/bin/env bash
# The dry run touches neither AWS nor app2it and shows every grant it would add
# and restore.
set -euo pipefail
cd "$(dirname "$0")/.."
out=$(MA5_DOMAIN=apps.example.test scripts/ma5-live.sh --dry-run 2>&1)
for want in \
  'grant --user $MA5_ALICE_EMAIL --role admin --project auth-demo' \
  'grant --user $MA5_ALICE_EMAIL --role user --project auth-demo-2' \
  'grant --user $MA5_CAROL_EMAIL --role user --project auth-demo' \
  'revoke --user $MA5_ALICE_EMAIL --role admin --project auth-demo' \
  'revoke --user $MA5_ALICE_EMAIL --role user --project auth-demo-2' \
  'revoke --user $MA5_CAROL_EMAIL --role user --project auth-demo' \
  'playwright test -c playwright.live.config.ts' \
  'https://api.apps.example.test'; do
  grep -qF -- "$want" <<<"$out" || { echo "test_ma5_live: missing: $want"; echo "$out"; exit 1; }
done
if grep -qiE 'password|secret-string' <<<"$out"; then echo 'test_ma5_live: dry run mentions a secret'; exit 1; fi
echo 'test_ma5_live: ok'
