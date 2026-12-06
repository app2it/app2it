#!/bin/bash
# Install a release on the running control-plane host through SSM: the same
# verified download-and-install steps as the first-boot script. Usage:
#   APP2IT_ENV=dev scripts/upgrade-control-plane.sh <release sha256> <installer sha256>
# APP2IT_ENV defaults to dev.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ $# != 2 || ! $1 =~ ^[a-f0-9]{64}$ || ! $2 =~ ^[a-f0-9]{64}$ ]]; then
  echo 'Usage: scripts/upgrade-control-plane.sh <release sha256> <installer sha256>' >&2
  exit 1
fi
. scripts/tf-env.sh
require_account
bucket=$(tf_out artifact_bucket)
region=$(tf_out region)
instance=$(tf_out control_plane_instance_id)
secret=$(tf_out control_plane_config_secret_arn)
script=$(cat <<SCRIPT
set -euo pipefail
installer=\$(mktemp)
aws s3 cp s3://$bucket/releases/installer/$2.sh "\$installer" --only-show-errors --region $region
echo "$2  \$installer" | sha256sum -c --quiet
AWS_DEFAULT_REGION=$region bash "\$installer" s3://$bucket/releases/control-plane/$1.tar.gz $1 $secret
rm -f "\$installer"
systemctl is-active app2it-build-network app2it-git-server app2it-control-plane
SCRIPT
)
params=$(python3 -c 'import json,sys; print(json.dumps({"commands": [sys.argv[1]], "executionTimeout": ["1800"]}))' "$script")
id=$(aws ssm send-command --region "$region" --instance-ids "$instance" --document-name AWS-RunShellScript \
  --comment "app2it release ${1:0:12}" --parameters "$params" --query Command.CommandId --output text)
echo "SSM command $id on $instance"
while :; do
  status=$(aws ssm get-command-invocation --region "$region" --command-id "$id" --instance-id "$instance" --query Status --output text 2>/dev/null || echo Pending)
  case $status in Pending|InProgress|Delayed) sleep 10 ;; *) break ;; esac
done
aws ssm get-command-invocation --region "$region" --command-id "$id" --instance-id "$instance" \
  --query '[StandardOutputContent,StandardErrorContent]' --output text | tail -40
echo "Status: $status"
[[ $status == Success ]]
