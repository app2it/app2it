#!/bin/sh
# Build a versioned release into dist/release/<version>/:
#
#   scripts/release.sh v0.2.0 [--allow-dirty]
#
#   app2it-<os>-<arch>                CLI for macOS and Linux (arm64, amd64)
#   control-plane-linux-arm64.tar.gz  control plane and git server
#   build-agent-linux-arm64           disposable build VM agent
#   build-proxy-linux-arm64           separate registry CONNECT proxy
#   log-forwarder.zip                 CloudWatch log forwarder (Lambda)
#   install-control-plane.sh          host installer
#   sbom.cdx.json                     CycloneDX SBOM of every Go module built in
#   SHA256SUMS                        checksums of the files above
#   SHA256SUMS.sigstore.json          keyless cosign signature of SHA256SUMS
#                                     (SHA256SUMS.sig when signed with a key)
#   NOTES.md                          this version's CHANGELOG.md section
#
# Signing (scripts/verify-release.sh checks it):
#   COSIGN_KEY=<key file or env://VAR>  sign with a key; no transparency-log
#                                       entry, for private builds
#   COSIGN_KEYLESS=1                    Sigstore keyless signing (OIDC identity,
#                                       public Rekor entry) into
#                                       SHA256SUMS.sigstore.json; the release
#                                       workflow signs this way
# Without either, the release is checksummed but unsigned. No binary contacts
# the operator's control plane, AWS and configured build registries (no telemetry).
set -eu
export LC_ALL=C

version="${1:-}"
allow_dirty="${2:-}"
if ! printf '%s' "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'; then
  echo "usage: $0 vMAJOR.MINOR.PATCH[-PRERELEASE] [--allow-dirty]" >&2
  exit 2
fi
cd "$(dirname "$0")/.."

if [ "$allow_dirty" != "--allow-dirty" ] && [ -n "$(git status --porcelain)" ]; then
  echo "The working tree has uncommitted changes; commit them or pass --allow-dirty for a test build." >&2
  exit 1
fi
if git rev-parse -q --verify "refs/tags/$version" >/dev/null &&
  [ "$(git rev-parse "$version^{commit}")" != "$(git rev-parse HEAD)" ]; then
  echo "Tag $version exists but is not HEAD; check out the tag to rebuild it." >&2
  exit 1
fi

out="dist/release/$version"
rm -rf "$out"
mkdir -p "$out"

# Release notes: the CHANGELOG.md section headed "## <version>". A prerelease
# (v0.2.0-rc.1) without its own section uses the one for its final version.
python3 -I - "$version" "$out/NOTES.md" <<'PY'
import re, sys
version, dest = sys.argv[1:]
text = open("CHANGELOG.md").read()
def section(v):
    return re.search(rf"^## {re.escape(v)}(?!\S)[^\n]*$(.*?)(?=^## |\Z)", text, re.M | re.S)
match = section(version) or section(version.split("-", 1)[0])
if not match or not match.group(1).strip():
    sys.exit(f"CHANGELOG.md has no section '## {version}'; rename Unreleased to it first.")
open(dest, "w").write(match.group(1).strip() + "\n")
PY

GO_LDFLAGS="-s -w -X github.com/app2it/app2it/internal/version.Version=$version"
export GO_LDFLAGS
for target in darwin-arm64 darwin-amd64 linux-amd64 linux-arm64; do
  CGO_ENABLED=0 GOOS="${target%-*}" GOARCH="${target#*-}" \
    go build -trimpath -ldflags "$GO_LDFLAGS" -o "$out/app2it-$target" ./cmd/app2it
done
scripts/build-control-plane.sh
scripts/build-log-forwarder.sh
cp dist/control-plane-linux-arm64.tar.gz dist/build-agent-linux-arm64 dist/build-proxy-linux-arm64 dist/log-forwarder.zip scripts/install-control-plane.sh "$out/"
go run github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@v1.12.0 mod -json -licenses \
  -output "$out/sbom.cdx.json" . 2>/dev/null

(
  cd "$out"
  shasum -a 256 app2it-* build-agent-linux-arm64 build-proxy-linux-arm64 control-plane-linux-arm64.tar.gz log-forwarder.zip install-control-plane.sh sbom.cdx.json >SHA256SUMS
)

if [ -n "${COSIGN_KEY:-}" ]; then
  cosign sign-blob --yes --tlog-upload=false --key "$COSIGN_KEY" \
    --output-signature "$out/SHA256SUMS.sig" "$out/SHA256SUMS"
  signed="key-signed (SHA256SUMS.sig)"
elif [ "${COSIGN_KEYLESS:-}" = 1 ]; then
  cosign sign-blob --yes --new-bundle-format --bundle "$out/SHA256SUMS.sigstore.json" "$out/SHA256SUMS"
  signed="keyless-signed (SHA256SUMS.sigstore.json)"
else
  signed="UNSIGNED (set COSIGN_KEY or COSIGN_KEYLESS=1)"
fi

echo "Release $version in $out: $signed"
cat "$out/SHA256SUMS"
