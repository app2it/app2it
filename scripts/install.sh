#!/bin/sh
# Install (or finish installing) app2it in one AWS account and environment:
#
#   scripts/install.sh <environment> [--admin-email EMAIL] [--admin-token-file PATH] [--yes]
#     [--oidc-issuer URL --oidc-client-id ID --oidc-client-secret-file FILE]
#   scripts/install.sh <environment> --check    # report each step; change nothing
#
# Prerequisite: infra/aws/<environment>.tfvars with at least account_id,
# region, app_domain and app_hosted_zone_id (see example.tfvars and
# docs/operators/install.md). Every step is safe to rerun; an interrupted install
# continues where it stopped.
#
#   1. State bucket and backend file (scripts/bootstrap-state.sh).
#   2. Base stack: databases, routing and the log forwarder (terraform apply).
#   3. Control-plane release, uploaded once; its digests go into the tfvars.
#   4. Control-plane host (terraform apply).
#   5. Host configuration (cmd/host-config); the host then installs itself.
#   6. First admin: once the API is healthy, the admin gets a token of their
#      own (written to --admin-token-file) and the bootstrap token is revoked
#      and removed from the configuration.
#
# With the three --oidc options, single sign-on is set up at install, so the
# sign-in deploy check starts in block mode. Without them, connect it later with
# scripts/configure.sh.
#
# Each apply shows its plan and asks for approval unless --yes is given.
# By default the release is built from this checkout. To install a published
# release, set APP2IT_RELEASE_DIR and APP2IT_RELEASE_VERSION (vX.Y.Z), or
# APP2IT_RELEASE_KEY for a release signed with your own cosign key; it is
# verified before anything from it is used.
set -eu
export LC_ALL=C

usage() {
  echo "usage: $0 <environment> [--admin-email EMAIL] [--admin-token-file PATH] [--yes] [--oidc-issuer URL --oidc-client-id ID --oidc-client-secret-file FILE] | --check" >&2
  exit 2
}
[ $# -ge 1 ] || usage
env="$1"
shift
admin_email=""
token_file=""
approve=""
check=""
oidc_issuer=""
oidc_client_id=""
oidc_secret_file=""
while [ $# -gt 0 ]; do
  case "$1" in
    --admin-email) admin_email="${2:-}"; shift 2 ;;
    --admin-token-file) token_file="${2:-}"; shift 2 ;;
    --yes) approve="-auto-approve"; shift ;;
    --check) check=1; shift ;;
    --oidc-issuer) oidc_issuer="${2:-}"; shift 2 ;;
    --oidc-client-id) oidc_client_id="${2:-}"; shift 2 ;;
    --oidc-client-secret-file) oidc_secret_file="${2:-}"; shift 2 ;;
    *) usage ;;
  esac
done
case "$env" in
  ''|*[!a-z0-9-]*) echo "environment may contain only a-z, 0-9 and -" >&2; exit 2 ;;
esac
if [ -n "$oidc_issuer$oidc_client_id$oidc_secret_file" ]; then
  if [ -z "$oidc_issuer" ] || [ -z "$oidc_client_id" ] || [ -z "$oidc_secret_file" ]; then
    echo "Single sign-on needs all three: --oidc-issuer, --oidc-client-id and --oidc-client-secret-file." >&2
    exit 2
  fi
  [ -r "$oidc_secret_file" ] || { echo "Can't read $oidc_secret_file." >&2; exit 2; }
fi
if [ -z "$token_file" ]; then
  token_file="$HOME/app2it-$env-admin-token"
fi

cd "$(dirname "$0")/.."
APP2IT_ENV="$env"
export APP2IT_ENV
. scripts/tf-env.sh
tfvars="infra/aws/$env.tfvars"

step() { printf '\n==> %s\n' "$*"; }
# tfvar NAME prints a string variable from the tfvars file, or nothing.
tfvar() { sed -n "s/^[[:space:]]*$1[[:space:]]*=[[:space:]]*\"\\([^\"]*\\)\".*/\\1/p" "$tfvars" | tail -n 1; }
# set_tfvar NAME HCL_VALUE replaces NAME's line in the tfvars file, or appends it.
set_tfvar() {
  python3 -I - "$tfvars" "$1" "$2" <<'PY'
import re, sys
path, name, value = sys.argv[1:]
text = open(path).read()
line = f"{name} = {value}"
pattern = re.compile(rf"^[ \t]*{re.escape(name)}[ \t]*=.*$", re.M)
if pattern.search(text):
    text = pattern.sub(lambda _: line, text, count=1)
else:
    text = text.rstrip("\n") + "\n" + line + "\n"
open(path, "w").write(text)
PY
}

step "Preflight ($env)"
for tool in terraform aws go python3 curl; do
  command -v "$tool" >/dev/null || { echo "$tool is required" >&2; exit 1; }
done
[ -f "$tfvars" ] || { echo "Create $tfvars from infra/aws/example.tfvars first." >&2; exit 1; }
region=$(tfvar region)
domain=$(tfvar app_domain)
for name in account_id region app_domain app_hosted_zone_id; do
  [ -n "$(tfvar "$name")" ] || { echo "Set $name in $tfvars." >&2; exit 1; }
done
case "$region" in
  us-east-1|us-east-2|us-west-2|ap-northeast-1|eu-west-1) ;;
  *) echo "Lambda Web Functions are not available in $region (see docs/operators/install.md)." >&2; exit 1 ;;
esac
require_account
zone=$(tfvar app_hosted_zone_id)
zone_name=$(aws route53 get-hosted-zone --id "$zone" --query HostedZone.Name --output text)
if [ "${zone_name%.}" != "$domain" ]; then
  echo "Hosted zone $zone is for ${zone_name%.}, not $domain." >&2
  exit 1
fi
# The first host configuration needs the first admin's email; check now
# rather than after both applies.
if [ -z "$check" ] && [ -z "$admin_email" ]; then
  existing_secret=$(tf_out control_plane_config_secret_arn 2>/dev/null || true)
  versions=0
  case "$existing_secret" in
    arn:*) versions=$(aws secretsmanager list-secret-version-ids --secret-id "$existing_secret" --region "$region" \
      --query 'length(Versions)' --output text 2>/dev/null || echo 0) ;;
  esac
  if [ "$versions" = 0 ]; then
    echo "This is a first install: pass --admin-email for the first platform admin." >&2
    exit 2
  fi
fi

if [ -n "$check" ]; then
  # status DONE LABEL prints one line of the report.
  status() { if [ "$1" = 1 ]; then printf '  done     %s\n' "$2"; else printf '  pending  %s\n' "$2"; fi; }
  is_true() { grep -Eq "^[[:space:]]*$1[[:space:]]*=[[:space:]]*true" "$tfvars" && echo 1 || echo 0; }
  backend="infra/aws/$env.tfbackend"
  state=0
  if [ -f "$backend" ]; then
    bucket=$(sed -n 's/^[[:space:]]*bucket[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$backend")
    key=$(sed -n 's/^[[:space:]]*key[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$backend")
    # Listing only the state key needs no more than the installer's grant
    # (s3:ListBucket limited to that prefix); head-bucket would need it unlimited.
    aws s3api list-objects-v2 --bucket "$bucket" --prefix "$key" --max-keys 1 --region "$region" \
      >/dev/null 2>&1 && state=1
  fi
  base=1
  for flag in enable_databases enable_routing enable_log_forwarder; do [ "$(is_true $flag)" = 1 ] || base=0; done
  release=0
  [ -n "$(tfvar control_plane_release_digest)" ] && [ -n "$(tfvar control_plane_installer_digest)" ] && release=1
  configured=0 retired=0 healthy=0 host=0
  case "$(tf_out control_plane_instance_id 2>/dev/null || true)" in i-*) host=1 ;; esac
  secret=$(tf_out control_plane_config_secret_arn 2>/dev/null || true)
  public_url=$(tf_out control_plane_public_url 2>/dev/null || true)
  case "$secret" in
    arn:*)
      # Only a yes/no leaves this pipeline; the secret's values are never printed.
      answer=$(aws secretsmanager get-secret-value --secret-id "$secret" --region "$region" --query SecretString --output text 2>/dev/null |
        python3 -I -c 'import json,sys
try:
    c = json.load(sys.stdin)
except ValueError:
    print("0 0"); raise SystemExit
print("1", "0" if c.get("control-plane", {}).get("APP2IT_BOOTSTRAP_ADMIN_TOKEN") else "1")' || echo "0 0")
      configured=${answer% *}
      retired=${answer#* }
      ;;
  esac
  case "$public_url" in
    https://*) [ "$(curl -s -o /dev/null -w '%{http_code}' "$public_url/healthz" || true)" = 200 ] && healthy=1 ;;
  esac
  step "Status ($env, $region)"
  status "$state" "1 Terraform state bucket and $backend"
  status "$base" "2 Base stack enabled in $tfvars (apply state is not checked; run scripts/tf.sh $env plan)"
  status "$release" "3 Release digests recorded"
  status "$host" "4 Control-plane host created"
  status "$configured" "5 Host configuration written"
  status "$healthy" "6a API healthy${public_url:+ at $public_url}"
  status "$retired" "6b Bootstrap admin token retired"
  exit 0
fi

step "1/6 Terraform state"
if [ -n "${APP2IT_STATE_BUCKET:-}" ]; then
  # Keep the prefix of an existing backend file (installs from before the
  # rename used "app2it"), so a rerun finds the same state.
  state_prefix=${APP2IT_STATE_PREFIX:-}
  if [ -z "$state_prefix" ] && [ -f "infra/aws/$env.tfbackend" ]; then
    state_prefix=$(sed -n "s|^[[:space:]]*key[[:space:]]*=[[:space:]]*\"\([a-z0-9-]*\)/$env/terraform.tfstate\".*|\1|p" "infra/aws/$env.tfbackend")
  fi
  scripts/bootstrap-state.sh --region "$region" --environment "$env" \
    --existing-bucket --bucket "$APP2IT_STATE_BUCKET" \
    --name-prefix "${state_prefix:-app2it}" \
    --kms-key-arn "${APP2IT_STATE_KMS_KEY_ARN:-}" >/dev/null
else
  scripts/bootstrap-state.sh --region "$region" --environment "$env" >/dev/null
fi
echo "State backend: infra/aws/$env.tfbackend"

step "2/6 Base stack (databases, routing, log forwarder)"
if [ -n "${APP2IT_RELEASE_DIR:-}" ]; then
  if [ -n "${APP2IT_RELEASE_VERSION:-}" ]; then
    scripts/verify-release.sh "$APP2IT_RELEASE_DIR" --official "$APP2IT_RELEASE_VERSION"
  elif [ -n "${APP2IT_RELEASE_KEY:-}" ]; then
    scripts/verify-release.sh "$APP2IT_RELEASE_DIR" --key "$APP2IT_RELEASE_KEY"
  else
    scripts/verify-release.sh "$APP2IT_RELEASE_DIR" --checksums-only
  fi
  mkdir -p dist
  cp "$APP2IT_RELEASE_DIR/log-forwarder.zip" dist/log-forwarder.zip
else
  scripts/build-log-forwarder.sh
fi
set_tfvar enable_databases true
set_tfvar enable_routing true
set_tfvar enable_log_forwarder true
set_tfvar log_ingest_url "\"https://api.$domain/internal/logs\""
scripts/tf.sh "$env" apply -input=false $approve

step "3/6 Control-plane release"
if [ -n "$(tfvar control_plane_release_digest)" ] && [ -n "$(tfvar control_plane_installer_digest)" ]; then
  bucket=$(tf_out artifact_bucket)
  for key in "releases/control-plane/$(tfvar control_plane_release_digest).tar.gz" \
    "releases/installer/$(tfvar control_plane_installer_digest).sh"; do
    if ! aws s3api head-object --bucket "$bucket" --key "$key" --region "$region" >/dev/null 2>&1; then
      echo "$tfvars records a release that is not in s3://$bucket ($key). Remove both digests to upload one, then rerun." >&2
      exit 1
    fi
  done
  echo "Using the release already recorded in $tfvars."
else
  out=$(scripts/upload-control-plane-release.sh)
  echo "$out"
  release=$(printf '%s\n' "$out" | sed -n 's/^control_plane_release_digest *= *"\([a-f0-9]\{64\}\)"$/\1/p')
  installer=$(printf '%s\n' "$out" | sed -n 's/^control_plane_installer_digest *= *"\([a-f0-9]\{64\}\)"$/\1/p')
  [ -n "$release" ] && [ -n "$installer" ] || { echo "Could not read the release digests." >&2; exit 1; }
  set_tfvar control_plane_release_digest "\"$release\""
  set_tfvar control_plane_installer_digest "\"$installer\""
fi

step "4/6 Control-plane host"
set_tfvar enable_control_plane_host true
scripts/tf.sh "$env" apply -input=false $approve

step "5/6 Host configuration"
secret=$(tf_out control_plane_config_secret_arn)
public_url=$(tf_out control_plane_public_url)
set -- --secret-id "$secret" --public-url "$public_url" --log-ingest-secret "$(tf_out log_ingest_secret_arn)"
[ -z "$admin_email" ] || set -- "$@" --admin-email "$admin_email"
[ -z "$oidc_issuer" ] || set -- "$@" --oidc-issuer "$oidc_issuer" --oidc-client-id "$oidc_client_id" --oidc-client-secret-file "$oidc_secret_file"
tf_out control_plane_env | go run ./cmd/host-config "$@"

step "6/6 First admin"
printf 'Waiting for %s/healthz' "$public_url"
tries=0
until [ "$(curl -s -o /dev/null -w '%{http_code}' "$public_url/healthz" || true)" = 200 ]; do
  tries=$((tries + 1))
  if [ $tries -ge 120 ]; then
    printf '\nThe control plane did not become healthy in 40 minutes. Check the host (journalctl -t app2it-bootstrap through SSM), then rerun.\n' >&2
    exit 1
  fi
  printf '.'
  sleep 20
done
echo " healthy."
go run ./cmd/host-config --secret-id "$secret" --public-url "$public_url" \
  --retire-bootstrap-admin --admin-token-file "$token_file" --token-name "$env-first-admin"

cat <<DONE

app2it is installed for $env: $public_url (apps at https://<slug>.$domain).
If $token_file was just created, sign in with it, then delete the file:
  app2it login --api-url $public_url < $token_file
DONE
