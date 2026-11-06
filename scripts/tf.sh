#!/bin/sh
# Run Terraform in infra/aws for one environment:
#
#   scripts/tf.sh dev plan
#   scripts/tf.sh stage apply
#   scripts/tf.sh prod output -raw control_plane_public_url
#
# Uses infra/aws/<env>.tfbackend (from scripts/bootstrap-state.sh) and
# <env>.tfvars, both per installation and ignored by Git. It reinitializes the
# backend when the working directory points at another environment's state,
# and passes -var-file=<env>.tfvars -var environment=<env> to the commands that
# take variables. The provider's allowed_account_ids (var.account_id) stops a
# run with credentials for the wrong account.
#
# <env>-bootstrap runs infra/bootstrap instead, as the customer admin:
#
#   scripts/tf.sh acc-bootstrap plan
#
# It uses infra/bootstrap/<env>.tfvars and the settings of the same
# infra/aws/<env>.tfbackend, with the state key <prefix>/<env>/bootstrap.tfstate.
# The module's manifest check stops a run with credentials for the wrong account.
set -eu
export LC_ALL=C

if [ $# -lt 2 ]; then
  echo "usage: $0 <environment> <terraform command> [args...]" >&2
  exit 2
fi
env="$1"
shift
case "$env" in
  ''|*[!a-z0-9-]*) echo "environment may contain only a-z, 0-9 and -" >&2; exit 2 ;;
esac

module=aws
backend="$env.tfbackend"
guide="infra/aws/README.md (scripts/bootstrap-state.sh, example.tfvars)"
case "$env" in
  -bootstrap) echo "usage: $0 <environment>-bootstrap <terraform command> [args...]" >&2; exit 2 ;;
  *-bootstrap)
    module=bootstrap
    env=${env%-bootstrap}
    backend="../aws/$env.tfbackend"
    guide="infra/bootstrap/README.md"
    ;;
esac

cd "$(dirname "$0")/../infra/$module"
for auto in terraform.tfvars terraform.tfvars.json *.auto.tfvars *.auto.tfvars.json; do
  if [ -e "$auto" ]; then
    echo "infra/$module/$auto is loaded for every environment. Rename it to <environment>.tfvars." >&2
    exit 1
  fi
done
if [ ! -f "$backend" ]; then
  echo "infra/aws/$env.tfbackend is missing. See $guide." >&2
  exit 1
fi
if [ ! -f "$env.tfvars" ]; then
  echo "infra/$module/$env.tfvars is missing. See $guide." >&2
  exit 1
fi

# The value of a `name = "value"` line in an HCL file, or empty.
hcl_value() {
  sed -n "s/^[[:space:]]*$1[[:space:]]*=[[:space:]]*\"\\([^\"]*\\)\".*/\\1/p" "$2" | tail -n 1
}
declared=$(hcl_value environment "$env.tfvars")
if [ -n "$declared" ] && [ "$declared" != "$env" ]; then
  echo "infra/$module/$env.tfvars sets environment = \"$declared\", not \"$env\"." >&2
  exit 1
fi

state_key=$(hcl_value key "$backend")
backend_config="-backend-config=$env.tfbackend"
if [ "$module" = bootstrap ]; then
  # The main stack's backend settings; a later -backend-config overrides an
  # earlier one, which gives the module its own key.
  case "$state_key" in
    */terraform.tfstate) state_key="${state_key%terraform.tfstate}bootstrap.tfstate" ;;
    *) echo "infra/aws/$env.tfbackend: expected a key ending in /terraform.tfstate, got \"$state_key\"." >&2; exit 1 ;;
  esac
  backend_config="-backend-config=$backend -backend-config=key=$state_key"
fi

# Reinitialize unless the working directory already uses this backend.
want="$(hcl_value bucket "$backend")/$state_key"
have=""
if [ -f .terraform/terraform.tfstate ]; then
  have=$(python3 -I -c 'import json,sys
c=(json.load(open(sys.argv[1])).get("backend") or {}).get("config") or {}
print("%s/%s" % (c.get("bucket") or "", c.get("key") or ""))' .terraform/terraform.tfstate)
fi
if [ "$1" = "init" ]; then
  shift
  # shellcheck disable=SC2086 # one word per flag; env and the key have no spaces
  exec terraform init -reconfigure -input=false $backend_config "$@"
fi
if [ "$have" != "$want" ]; then
  echo "Switching infra/$module to the $env backend (s3://$want)." >&2
  # shellcheck disable=SC2086
  terraform init -reconfigure -input=false $backend_config >/dev/null
fi

vars="-var-file=$env.tfvars -var=environment=$env"
export TF_CLI_ARGS_plan="$vars" TF_CLI_ARGS_apply="$vars" TF_CLI_ARGS_destroy="$vars" \
  TF_CLI_ARGS_import="$vars" TF_CLI_ARGS_refresh="$vars" TF_CLI_ARGS_console="$vars"
exec terraform "$@"
