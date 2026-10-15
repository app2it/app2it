#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
mkdir -p dist/control-plane
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o dist/control-plane/control-plane ./cmd/control-plane
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o dist/control-plane/git-server ./cmd/git-server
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
