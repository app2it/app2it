#!/bin/sh
# Create (or re-harden) the S3 bucket that holds infra/aws's Terraform state,
# and write infra/aws/<environment>.tfbackend for `terraform init`.
#
#   scripts/bootstrap-state.sh --region us-east-1 --environment dev
#
# Safe to rerun: an existing bucket is kept and its settings are reapplied.
# The bucket is shared by every environment in the account; each environment
# gets its own key (<prefix>/<environment>/terraform.tfstate) and lock.
# Uses your current AWS credentials (and AWS_ENDPOINT_URL, for emulators).
set -eu
export LC_ALL=C

usage() {
  echo "usage: $0 --region REGION --environment ENV [--name-prefix PREFIX] [--bucket NAME] [--kms-key-arn ARN] [--existing-bucket]" >&2
  exit 2
}

region=""
environment=""
prefix="app2it"
bucket=""
kms_key=""
existing=""
while [ $# -gt 0 ]; do
  case "$1" in
    --region) region="${2:-}"; shift 2 ;;
    --environment) environment="${2:-}"; shift 2 ;;
    --name-prefix) prefix="${2:-}"; shift 2 ;;
    --bucket) bucket="${2:-}"; shift 2 ;;
    --kms-key-arn) kms_key="${2:-}"; shift 2 ;;
    --existing-bucket) existing=1; shift ;;
    -h|--help) usage ;;
    *) echo "unknown argument: $1" >&2; usage ;;
  esac
done
[ -n "$region" ] && [ -n "$environment" ] || usage
case "$environment$prefix" in
  *[!a-z0-9-]*) echo "--environment and --name-prefix may contain only a-z, 0-9 and -" >&2; exit 2 ;;
esac

cd "$(dirname "$0")/.."
# AWS CLI releases before 2.13 ignore AWS_ENDPOINT_URL; pass it explicitly.
aws() {
  if [ -n "${AWS_ENDPOINT_URL:-}" ]; then
    command aws --endpoint-url "$AWS_ENDPOINT_URL" "$@"
  else
    command aws "$@"
  fi
}
if [ -n "$existing" ]; then
  [ -n "$bucket" ] || { echo "--existing-bucket requires --bucket" >&2; exit 2; }
else
  account=$(aws sts get-caller-identity --query Account --output text)
  [ -n "$bucket" ] || bucket="$prefix-tfstate-$account"
fi
case "$bucket" in
  *[!a-z0-9.-]*|'') echo "invalid bucket name" >&2; exit 2 ;;
esac
case "$region$kms_key" in
  *[!a-zA-Z0-9:/_.-]*) echo "invalid region or KMS key ARN" >&2; exit 2 ;;
esac
key="$prefix/$environment/terraform.tfstate"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# Refuse before touching AWS if this environment already points elsewhere.
backend="infra/aws/$environment.tfbackend"
cat >"$tmp/backend" <<HCL
# Written by scripts/bootstrap-state.sh. Per installation; not committed.
bucket       = "$bucket"
key          = "$key"
region       = "$region"
encrypt      = true
use_lockfile = true
HCL
[ -z "$kms_key" ] || echo "kms_key_id   = \"$kms_key\"" >>"$tmp/backend"
if [ -f "$backend" ] && ! cmp -s "$tmp/backend" "$backend"; then
  echo "$backend already exists with different settings; leaving it unchanged. Wanted:" >&2
  cat "$tmp/backend" >&2
  exit 1
fi

if [ -n "$existing" ]; then
  cp "$tmp/backend" "$backend"
  echo "Backend configured for customer-managed s3://$bucket/$key; bucket settings were not checked or changed."
  exit 0
fi

if aws s3api head-bucket --bucket "$bucket" --expected-bucket-owner "$account" --region "$region" >/dev/null 2>&1; then
  echo "Bucket s3://$bucket exists in account $account; reapplying its settings."
else
  echo "Creating s3://$bucket in $region (account $account)."
  if [ "$region" = "us-east-1" ]; then
    aws s3api create-bucket --bucket "$bucket" --region "$region" \
      --object-ownership BucketOwnerEnforced >/dev/null
  else
    aws s3api create-bucket --bucket "$bucket" --region "$region" \
      --object-ownership BucketOwnerEnforced \
      --create-bucket-configuration "LocationConstraint=$region" >/dev/null
  fi
  aws s3api wait bucket-exists --bucket "$bucket" --region "$region"
fi

cat >"$tmp/public-access.json" <<'JSON'
{"BlockPublicAcls": true, "IgnorePublicAcls": true, "BlockPublicPolicy": true, "RestrictPublicBuckets": true}
JSON
if [ -n "$kms_key" ]; then
  # A customer-managed key (DECISIONS.md D40); Terraform must be able to use it.
  cat >"$tmp/encryption.json" <<JSON
{"Rules": [{"ApplyServerSideEncryptionByDefault": {"SSEAlgorithm": "aws:kms", "KMSMasterKeyID": "$kms_key"}, "BucketKeyEnabled": true}]}
JSON
else
  cat >"$tmp/encryption.json" <<'JSON'
{"Rules": [{"ApplyServerSideEncryptionByDefault": {"SSEAlgorithm": "AES256"}, "BucketKeyEnabled": true}]}
JSON
fi
cat >"$tmp/lifecycle.json" <<'JSON'
{"Rules": [{"ID": "state-history", "Filter": {}, "Status": "Enabled",
  "NoncurrentVersionExpiration": {"NoncurrentDays": 90},
  "AbortIncompleteMultipartUpload": {"DaysAfterInitiation": 7}}]}
JSON
cat >"$tmp/policy.json" <<JSON
{"Version": "2012-10-17", "Statement": [{"Sid": "DenyInsecureTransport", "Effect": "Deny",
  "Principal": "*", "Action": "s3:*",
  "Resource": ["arn:aws:s3:::$bucket", "arn:aws:s3:::$bucket/*"],
  "Condition": {"Bool": {"aws:SecureTransport": "false"}}}]}
JSON

s3() { aws s3api "$@" --bucket "$bucket" --region "$region" --expected-bucket-owner "$account"; }
s3 put-public-access-block --public-access-block-configuration "file://$tmp/public-access.json"
s3 put-bucket-versioning --versioning-configuration Status=Enabled
s3 put-bucket-encryption --server-side-encryption-configuration "file://$tmp/encryption.json"
s3 put-bucket-lifecycle-configuration --lifecycle-configuration "file://$tmp/lifecycle.json" >/dev/null
s3 put-bucket-policy --policy "file://$tmp/policy.json"
s3 put-bucket-tagging --tagging 'TagSet=[{Key=app2it:managed-by,Value=bootstrap-state},{Key=app2it:purpose,Value=terraform-state}]'

cp "$tmp/backend" "$backend"

cat <<NEXT

State: s3://$bucket/$key
Backend settings: $backend

Next, from infra/aws:
  terraform init -reconfigure -backend-config=$environment.tfbackend
NEXT
