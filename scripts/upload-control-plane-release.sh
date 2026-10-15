#!/bin/sh
# Build the Linux arm64 daemons and upload the release and installer to the
# bundle bucket under content-addressed keys (releases/<kind>/<sha256>.*).
# Prints the digests for terraform.tfvars; uploads no credentials.
set -eu
cd "$(dirname "$0")/.."
scripts/build-control-plane.sh
bucket=$(terraform -chdir=infra/aws output -raw artifact_bucket)
region=$(terraform -chdir=infra/aws output -raw region)
release=dist/control-plane-linux-arm64.tar.gz
release_digest=$(shasum -a 256 "$release" | cut -d' ' -f1)
installer_digest=$(shasum -a 256 scripts/install-control-plane.sh | cut -d' ' -f1)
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
upload scripts/install-control-plane.sh "releases/installer/$installer_digest.sh"
cat <<VARS

Set in infra/aws/terraform.tfvars (new host), or pass to the SSM upgrade:
control_plane_release_digest   = "$release_digest"
control_plane_installer_digest = "$installer_digest"
VARS
