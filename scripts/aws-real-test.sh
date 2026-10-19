#!/usr/bin/env bash
# Runs the opt-in real-AWS Lambda Web Functions test using the resources from
# infra/aws for APPIT_ENV (default dev; run scripts/tf.sh <env> apply first).
# It deploys a tiny app, measures the cold start, and deletes the function.
# Uses your current AWS credentials, which need the control-plane policy that
# infra/aws creates.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"

# tf_output prints one string output. `terraform output -raw` exits 0 with a
# warning when there is no state, so read the JSON form, which fails properly.
tf_output() {
  local json
  if ! json="$("$root/scripts/tf.sh" "${APPIT_ENV:-dev}" output -json "$1" 2>/dev/null)"; then
    echo "Terraform output '$1' not found for ${APPIT_ENV:-dev}. Run 'scripts/tf.sh ${APPIT_ENV:-dev} apply' first." >&2
    exit 1
  fi
  json="${json#\"}"
  printf '%s' "${json%\"}"
}

export APPIT_TEST_LAMBDAWEB=1
APPIT_TEST_LAMBDAWEB_BUCKET="$(tf_output artifact_bucket)"
APPIT_TEST_LAMBDAWEB_ROLE_ARN="$(tf_output execution_role_arn)"
AWS_REGION="$(tf_output region)"
export APPIT_TEST_LAMBDAWEB_BUCKET APPIT_TEST_LAMBDAWEB_ROLE_ARN AWS_REGION

echo "Deploying a test Web Function in $AWS_REGION (bucket $APPIT_TEST_LAMBDAWEB_BUCKET)..."
cd "$root"
go test -count=1 -v -timeout 20m -run TestRealLambdaWebFunctions ./pkg/deployer/ "$@"
