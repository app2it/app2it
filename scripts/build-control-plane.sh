#!/bin/sh
# Build the Linux arm64 daemons into dist/control-plane-linux-arm64.tar.gz.
# GO_LDFLAGS (set by scripts/release.sh) stamps the release version.
set -eu
cd "$(dirname "$0")/.."
make web-build
mkdir -p dist/control-plane
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "${GO_LDFLAGS:-}" -o dist/control-plane/control-plane ./cmd/control-plane
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "${GO_LDFLAGS:-}" -o dist/control-plane/git-server ./cmd/git-server
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "${GO_LDFLAGS:-}" -o dist/build-agent-linux-arm64 ./cmd/build-agent
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "${GO_LDFLAGS:-}" -o dist/build-proxy-linux-arm64 ./cmd/build-proxy
python3 - <<'PY'
import hashlib
import tarfile
from pathlib import Path
root = Path('dist/control-plane')
with (root / 'SHA256SUMS').open('w') as checksums:
    for name in ('control-plane', 'git-server'):
        checksums.write(f'{hashlib.sha256((root / name).read_bytes()).hexdigest()}  {name}\n')
with tarfile.open('dist/control-plane-linux-arm64.tar.gz', 'w:gz') as archive:
    for name in ('control-plane', 'git-server', 'SHA256SUMS'):
        archive.add(root / name, arcname=name)
artifact = Path('dist/control-plane-linux-arm64.tar.gz')
Path(str(artifact) + '.sha256').write_text(f'{hashlib.sha256(artifact.read_bytes()).hexdigest()}  {artifact.name}\n')
PY
