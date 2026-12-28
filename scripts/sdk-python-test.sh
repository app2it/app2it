#!/bin/bash
# Test sdk/python in a new virtual environment, with its one dependency.
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
python3 -m venv "$work/venv"
"$work/venv/bin/pip" install --quiet --disable-pip-version-check --only-binary :all: cryptography==51.0.1
cd sdk/python
PYTHONDONTWRITEBYTECODE=1 "$work/venv/bin/python" -W error::SyntaxWarning -m unittest test_app2it_auth
