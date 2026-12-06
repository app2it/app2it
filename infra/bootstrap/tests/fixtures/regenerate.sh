#!/bin/sh
# Regenerates the policy-directory fixtures for infra/bootstrap/tests with the
# real generators, so their manifests carry real SHA-256s. Offline: no AWS calls.
# Run from anywhere: infra/bootstrap/tests/fixtures/regenerate.sh
set -eu
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../../../.." && pwd)
config="$here/acc.installer.json"

rm -rf "$here/ok" "$here/inline" "$here/eleven" "$here/tampered" "$here/missing" "$here/unlisted" \
  "$here/tampered-boundary" "$here/missing-boundary" "$here/raised" "$here/empty"

# ok/: the generator output for acc.installer.json (app2it/acc, account 123456789012).
python3 "$repo/scripts/installer-policy.py" --config "$config" --out-dir "$here/ok" >/dev/null
python3 "$repo/scripts/boundary-policy.py" --config "$config" --out-dir "$here/ok"

python3 - "$here" <<'EOF'
import hashlib, json, shutil, sys
from pathlib import Path

here = Path(sys.argv[1])
ok = here / "ok"

def write_manifest(directory, manifest):
    (directory / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")

def entry(data):
    return {"characters": len(data), "statements": 1, "sources": ["fixture"],
            "sha256": hashlib.sha256(data).hexdigest()}

def trivial(sid):
    document = {"Version": "2012-10-17", "Statement": [
        {"Sid": sid, "Effect": "Allow", "Action": ["s3:ListAllMyBuckets"], "Resource": ["*"]}]}
    return (json.dumps(document, indent=2) + "\n").encode()

# inline/: ok/ plus a small inline-01.json listed in the manifest.
inline = here / "inline"
shutil.copytree(ok, inline)
manifest = json.loads((inline / "manifest.json").read_text())
data = trivial("FixtureInline")
(inline / "inline-01.json").write_bytes(data)
manifest["policies"]["inline-01"] = entry(data)
write_manifest(inline, manifest)

# eleven/: eleven trivial managed policies with a matching manifest and boundaries.
eleven = here / "eleven"
eleven.mkdir()
manifest = json.loads((ok / "manifest.json").read_text())
manifest["policies"] = {}
for n in range(1, 12):
    data = trivial(f"Fixture{n:02d}")
    (eleven / f"managed-{n:02d}.json").write_bytes(data)
    manifest["policies"][f"managed-{n:02d}"] = entry(data)
for name in ("platform-boundary.json", "project-boundary.json"):
    shutil.copy(ok / name, eleven / name)
write_manifest(eleven, manifest)

# raised/: eleven/ with the managed policy limit raised, as after a quota increase.
raised = here / "raised"
shutil.copytree(eleven, raised)
manifest = json.loads((raised / "manifest.json").read_text())
manifest["limits"]["max_managed_policies"] = 20
write_manifest(raised, manifest)

# empty/: ok/ without any policy file; the manifest still lists them.
empty = here / "empty"
empty.mkdir()
for name in ("manifest.json", "platform-boundary.json", "project-boundary.json"):
    shutil.copy(ok / name, empty / name)

# tampered/: ok/ with one byte of managed-01.json changed; manifest unchanged.
tampered = here / "tampered"
shutil.copytree(ok, tampered)
path = tampered / "managed-01.json"
data = bytearray(path.read_bytes())
data[data.index(b"Allow")] = ord("a")  # "Allow" -> "allow"
path.write_bytes(bytes(data))

# missing/: ok/ without managed-10.json; the manifest still lists it.
missing = here / "missing"
shutil.copytree(ok, missing)
(missing / "managed-10.json").unlink()

# unlisted/: ok/ plus an inline-01.json the manifest doesn't list (a stale file).
unlisted = here / "unlisted"
shutil.copytree(ok, unlisted)
(unlisted / "inline-01.json").write_bytes(trivial("FixtureUnlisted"))

# tampered-boundary/: ok/ with one byte of platform-boundary.json changed.
tampered_boundary = here / "tampered-boundary"
shutil.copytree(ok, tampered_boundary)
path = tampered_boundary / "platform-boundary.json"
data = bytearray(path.read_bytes())
data[data.index(b"Allow")] = ord("a")  # "Allow" -> "allow"
path.write_bytes(bytes(data))

# missing-boundary/: ok/ without project-boundary.json; its manifest hash remains.
missing_boundary = here / "missing-boundary"
shutil.copytree(ok, missing_boundary)
(missing_boundary / "project-boundary.json").unlink()
EOF
