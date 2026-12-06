#!/bin/bash
# Restart the control plane so it reads its host configuration again, for
# example after scripts/configure.sh. Settings reach the daemons when the host
# installer runs, so this reruns the release the host already has.
#
#   APP2IT_ENV=prod scripts/restart-control-plane.sh
#
# The release and installer digests come from infra/aws/<env>.tfvars. The host
# is checked first, so a stale tfvars file can't install a different release.
set -euo pipefail
cd "$(dirname "$0")/.."
. scripts/tf-env.sh
tfvars="infra/aws/$install_env.tfvars"
digest() { sed -n "s/^[[:space:]]*$1[[:space:]]*=[[:space:]]*\"\([a-f0-9]*\)\".*/\1/p" "$tfvars" 2>/dev/null | tail -n 1; }
release=$(digest control_plane_release_digest)
installer=$(digest control_plane_installer_digest)
if [[ ! $release =~ ^[a-f0-9]{64}$ || ! $installer =~ ^[a-f0-9]{64}$ ]]; then
  echo "$tfvars has no control_plane_release_digest and control_plane_installer_digest." >&2
  echo "Set them to the release this environment runs, then rerun." >&2
  exit 1
fi
require_account
region=$(tf_out region)
instance=$(tf_out control_plane_instance_id)

params=$(python3 -c 'import json; print(json.dumps({"commands": ["readlink -f /opt/app2it/current"]}))')
id=$(aws ssm send-command --region "$region" --instance-ids "$instance" --document-name AWS-RunShellScript \
  --comment "app2it: check the running release" --parameters "$params" --query Command.CommandId --output text)
status=Pending
for _ in $(seq 1 30); do
  status=$(aws ssm get-command-invocation --region "$region" --command-id "$id" --instance-id "$instance" --query Status --output text 2>/dev/null || echo Pending)
  case $status in Pending|InProgress|Delayed) sleep 2 ;; *) break ;; esac
done
if [[ $status != Success ]]; then
  echo "Couldn't read the running release from the host (status $status)." >&2
  exit 1
fi
running=$(aws ssm get-command-invocation --region "$region" --command-id "$id" --instance-id "$instance" \
  --query StandardOutputContent --output text | tr -d '[:space:]')
running=${running##*/}
if [[ $running != "$release" ]]; then
  echo "The host runs release ${running:0:12}…, but $tfvars names ${release:0:12}…." >&2
  echo "Update $tfvars to the running release's digests, then rerun." >&2
  exit 1
fi
echo "Restarting with the running release ${release:0:12}…" >&2
exec scripts/upgrade-control-plane.sh "$release" "$installer"
