#!/usr/bin/env bash
# Local backend verification only: no deployment, AWS mutations or Git writes.
set -euo pipefail
if [[ $# -ne 0 ]]; then echo "This script accepts no arguments." >&2; exit 2; fi
cd "$(dirname "$0")/.."
mkdir -p output/v4-tests
log="output/v4-tests/backend-$(date -u +%Y%m%dT%H%M%SZ).log"
exec > >(tee "$log") 2>&1
echo "Backend verification; log: $log"
make test
make build
git diff --check
echo "Backend verification passed. Review test output for integration skips."
