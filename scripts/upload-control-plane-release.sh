#!/bin/sh
# Build the Linux arm64 daemons and upload the release and installer to the
# bundle bucket under content-addressed keys (releases/<kind>/<sha256>.*).
# Prints the digests for <env>.tfvars; uploads no credentials. APP2IT_ENV picks
# the environment (default dev).
#
# To upload a published release instead of building from this checkout, set
# APP2IT_RELEASE_DIR to its directory and APP2IT_RELEASE_VERSION to its version
# (or APP2IT_RELEASE_KEY to your own cosign public key, for a release you signed);
# the release is verified (scripts/verify-release.sh) before upload.
set -eu
cd "$(dirname "$0")/.."
. scripts/tf-env.sh
require_account
if [ -n "${APP2IT_RELEASE_DIR:-}" ]; then
  if [ -n "${APP2IT_RELEASE_VERSION:-}" ]; then
    scripts/verify-release.sh "$APP2IT_RELEASE_DIR" --official "$APP2IT_RELEASE_VERSION" >&2
  elif [ -n "${APP2IT_RELEASE_KEY:-}" ]; then
    scripts/verify-release.sh "$APP2IT_RELEASE_DIR" --key "$APP2IT_RELEASE_KEY" >&2
  else
    echo "Neither APP2IT_RELEASE_VERSION nor APP2IT_RELEASE_KEY is set: checking checksums only, not who signed the release." >&2
    scripts/verify-release.sh "$APP2IT_RELEASE_DIR" --checksums-only >&2
  fi
  release="$APP2IT_RELEASE_DIR/control-plane-linux-arm64.tar.gz"
  installer="$APP2IT_RELEASE_DIR/install-control-plane.sh"
else
  scripts/build-control-plane.sh
  release=dist/control-plane-linux-arm64.tar.gz
  installer=scripts/install-control-plane.sh
fi
bucket=$(tf_out artifact_bucket)
region=$(tf_out region)
release_digest=$(shasum -a 256 "$release" | cut -d' ' -f1)
installer_digest=$(shasum -a 256 "$installer" | cut -d' ' -f1)
upload() {
  # Keys are immutable: an existing object already has this content.
  if aws s3api head-object --bucket "$bucket" --key "$2" --region "$region" >/dev/null 2>&1; then
    echo "s3://$bucket/$2 already uploaded"
  else
    aws s3 cp "$1" "s3://$bucket/$2" --only-show-errors --region "$region"
    echo "Uploaded s3://$bucket/$2"
  fi
}
upload "$release" "releases/control-plane/$release_digest.tar.gz"
upload "$installer" "releases/installer/$installer_digest.sh"
cat <<VARS

Set in infra/aws/$install_env.tfvars (new host), or pass to the SSM upgrade:
control_plane_release_digest   = "$release_digest"
control_plane_installer_digest = "$installer_digest"
VARS
