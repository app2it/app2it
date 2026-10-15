#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
mkdir -p dist/log-forwarder
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o dist/log-forwarder/bootstrap ./cmd/log-forwarder
python3 - <<'PY'
from pathlib import Path
import zipfile
binary = Path('dist/log-forwarder/bootstrap')
with zipfile.ZipFile('dist/log-forwarder.zip', 'w', zipfile.ZIP_DEFLATED) as archive:
    entry = zipfile.ZipInfo('bootstrap')
    entry.create_system = 3
    entry.external_attr = 0o100755 << 16
    entry.compress_type = zipfile.ZIP_DEFLATED
    archive.writestr(entry, binary.read_bytes())
PY
