# Sourced by scripts that act on one installed environment. Sets appit_env
# (from APP2IT_ENV, default dev) and defines tf_out NAME, which prints one
# Terraform output for it, and require_account, which stops unless the current
# AWS credentials belong to that environment's account.
appit_env="${APP2IT_ENV:-${APPIT_ENV:-dev}}"
tf_out() { scripts/tf.sh "$appit_env" output -raw "$1"; }
require_account() {
  _want=$(sed -n 's/^[[:space:]]*account_id[[:space:]]*=[[:space:]]*"\([0-9]*\)".*/\1/p' "infra/aws/$appit_env.tfvars" | tail -n 1)
  _have=$(aws sts get-caller-identity --query Account --output text)
  if [ -z "$_want" ] || [ "$_want" != "$_have" ]; then
    echo "Environment $appit_env is account ${_want:-<unset in $appit_env.tfvars>}, but your credentials are for $_have." >&2
    exit 1
  fi
  echo "Environment $appit_env, account $_have." >&2
}
