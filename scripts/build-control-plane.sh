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
# Also in the release: CodeBuild builds upload it to each build VM.
cp dist/build-agent-linux-arm64 dist/control-plane/build-agent
# The secrets scanner for deploy checks, pinned and verified.
gitleaks_version=8.30.1
gitleaks_sha256=e4a487ee7ccd7d3a7f7ec08657610aa3606637dab924210b3aee62570fb4b080
gitleaks_tar="dist/gitleaks_${gitleaks_version}_linux_arm64.tar.gz"
if [ ! -f "$gitleaks_tar" ] || ! echo "$gitleaks_sha256  $gitleaks_tar" | shasum -a 256 -c --quiet 2>/dev/null; then
  curl -fsSL -o "$gitleaks_tar" "https://github.com/gitleaks/gitleaks/releases/download/v${gitleaks_version}/gitleaks_${gitleaks_version}_linux_arm64.tar.gz"
  echo "$gitleaks_sha256  $gitleaks_tar" | shasum -a 256 -c --quiet
fi
tar -xzf "$gitleaks_tar" -C dist/control-plane gitleaks
chmod 755 dist/control-plane/gitleaks
# The scanner for the dependency check, pinned and verified the same way.
osv_version=2.8.1
osv_sha256=883a9bd165b837e92a745ec87d7a307d663420009f553d1a78415a399a7d63fc
osv_bin="dist/osv-scanner_${osv_version}_linux_arm64"
if [ ! -f "$osv_bin" ] || ! echo "$osv_sha256  $osv_bin" | shasum -a 256 -c --quiet 2>/dev/null; then
  curl -fsSL -o "$osv_bin" "https://github.com/google/osv-scanner/releases/download/v${osv_version}/osv-scanner_linux_arm64"
  echo "$osv_sha256  $osv_bin" | shasum -a 256 -c --quiet
fi
cp "$osv_bin" dist/control-plane/osv-scanner
chmod 755 dist/control-plane/osv-scanner
python3 - <<'PY'
import hashlib
import tarfile
from pathlib import Path
root = Path('dist/control-plane')
with (root / 'SHA256SUMS').open('w') as checksums:
    for name in ('control-plane', 'git-server', 'build-agent', 'gitleaks', 'osv-scanner'):
        checksums.write(f'{hashlib.sha256((root / name).read_bytes()).hexdigest()}  {name}\n')
with tarfile.open('dist/control-plane-linux-arm64.tar.gz', 'w:gz') as archive:
    for name in ('control-plane', 'git-server', 'build-agent', 'gitleaks', 'osv-scanner', 'SHA256SUMS'):
        archive.add(root / name, arcname=name)
artifact = Path('dist/control-plane-linux-arm64.tar.gz')
Path(str(artifact) + '.sha256').write_text(f'{hashlib.sha256(artifact.read_bytes()).hexdigest()}  {artifact.name}\n')
PY
