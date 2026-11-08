#!/bin/bash
# Change an installation's settings, then restart the control plane to apply
# them. It fills in what host-config needs from Terraform, so you pass only
# what changes. Existing settings and generated credentials are kept.
#
#   APP2IT_ENV=prod scripts/configure.sh --oidc-issuer https://example.okta.com \
#     --oidc-client-id <client id> --oidc-client-secret-file <file>
#   APP2IT_ENV=prod scripts/configure.sh --check-signin block
#   APP2IT_ENV=prod scripts/configure.sh --no-restart --check-owner report
#
# Any host-config option works except the ones this script sets. Run
# `go run ./cmd/host-config -h` to list them.
set -euo pipefail
cd "$(dirname "$0")/.."
. scripts/tf-env.sh

restart=1
args=()
for arg in "$@"; do
  case $arg in
    --no-restart) restart=0 ;;
    --secret-id|--secret-id=*|--public-url|--public-url=*|--log-ingest-secret|--log-ingest-secret=*|--terraform-env|--terraform-env=*|--retire-bootstrap-admin|--retire-bootstrap-admin=*)
      echo "configure.sh sets ${arg%%=*} itself; leave it out." >&2
      exit 2 ;;
    *) args+=("$arg") ;;
  esac
done
if [ ${#args[@]} -eq 0 ]; then
  echo "Nothing to change. Pass host-config options, such as --check-signin block." >&2
  exit 2
fi

require_account
secret=$(tf_out control_plane_config_secret_arn)
public_url=$(tf_out control_plane_public_url)
ingest=$(tf_out log_ingest_secret_arn)
tf_out control_plane_env | go run ./cmd/host-config --secret-id "$secret" --public-url "$public_url" \
  --log-ingest-secret "$ingest" "${args[@]}"

if [ $restart -eq 1 ]; then
  scripts/restart-control-plane.sh
else
  echo "Saved. The control plane uses the new settings after scripts/restart-control-plane.sh." >&2
fi
