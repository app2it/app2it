#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
mkdir -p dist/cli
for target in darwin-arm64 darwin-amd64 linux-amd64 linux-arm64; do
    target_os=${target%-*}
    target_arch=${target#*-}
    CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" go build -trimpath -o "dist/cli/appit-$target" ./cmd/appit
done
python3 - <<'PY'
import hashlib
from pathlib import Path
root = Path('dist/cli')
with (root / 'SHA256SUMS').open('w') as checksums:
    for target in ('darwin-arm64', 'darwin-amd64', 'linux-amd64', 'linux-arm64'):
        name = 'appit-' + target
        checksums.write(f'{hashlib.sha256((root / name).read_bytes()).hexdigest()}  {name}\n')
PY
