#!/bin/sh
# Verify a release directory (downloaded or from scripts/release.sh):
#
#   scripts/verify-release.sh <dir> --official vX.Y.Z
#   scripts/verify-release.sh <dir> --key cosign.pub
#   scripts/verify-release.sh <dir> --keyless --identity <signer> --issuer <oidc issuer>
#   scripts/verify-release.sh <dir> --checksums-only
#
# Checks the SHA256SUMS signature with cosign, then every file against
# SHA256SUMS. Exits non-zero on any mismatch. --checksums-only skips the
# signature and only proves the files match their list, not who made them.
# --official accepts only app2it's own release workflow, run for that version's tag.
set -eu
export LC_ALL=C

usage() {
  echo "usage: $0 <dir> (--official VERSION | --key PUBLIC_KEY | --keyless --identity ID --issuer URL | --checksums-only)" >&2
  exit 2
}
[ $# -ge 2 ] || usage
dir="$1"
shift
mode="" key="" identity="" issuer=""
while [ $# -gt 0 ]; do
  case "$1" in
    --official)
      mode=keyless
      [ -n "${2:-}" ] || usage
      identity="https://github.com/app2it/app2it/.github/workflows/release.yml@refs/tags/$2"
      issuer="https://token.actions.githubusercontent.com"
      shift 2 ;;
    --key) mode=key; key="${2:-}"; shift 2 ;;
    --keyless) mode=keyless; shift ;;
    --identity) identity="${2:-}"; shift 2 ;;
    --issuer) issuer="${2:-}"; shift 2 ;;
    --checksums-only) mode=checksums; shift ;;
    *) usage ;;
  esac
done
[ -f "$dir/SHA256SUMS" ] || { echo "$dir/SHA256SUMS not found" >&2; exit 1; }

case "$mode" in
  key)
    [ -n "$key" ] && [ -f "$dir/SHA256SUMS.sig" ] || { echo "Need --key and $dir/SHA256SUMS.sig" >&2; exit 1; }
    cosign verify-blob --key "$key" --signature "$dir/SHA256SUMS.sig" \
      --insecure-ignore-tlog=true "$dir/SHA256SUMS"
    ;;
  keyless)
    [ -n "$identity" ] && [ -n "$issuer" ] && [ -f "$dir/SHA256SUMS.sigstore.json" ] ||
      { echo "Need --identity, --issuer and $dir/SHA256SUMS.sigstore.json" >&2; exit 1; }
    cosign verify-blob --new-bundle-format --bundle "$dir/SHA256SUMS.sigstore.json" \
      --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" "$dir/SHA256SUMS"
    ;;
  checksums) echo "Skipping the signature check (--checksums-only)." >&2 ;;
  *) usage ;;
esac

if command -v sha256sum >/dev/null; then
  (cd "$dir" && sha256sum -c --strict SHA256SUMS)
else
  (cd "$dir" && shasum -a 256 -c --strict SHA256SUMS)
fi
echo "Release in $dir verified."
