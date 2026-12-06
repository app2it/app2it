# Sourced by scripts that act on one installed environment. Sets install_env
# (from APP2IT_ENV, default dev) and defines tf_out NAME, which prints one
# Terraform output for it, and require_account, which stops unless the current
# AWS credentials belong to that environment's account.
install_env="${APP2IT_ENV:-dev}"
tf_out() { scripts/tf.sh "$install_env" output -raw "$1"; }
require_account() {
  _want=$(sed -n 's/^[[:space:]]*account_id[[:space:]]*=[[:space:]]*"\([0-9]*\)".*/\1/p' "infra/aws/$install_env.tfvars" | tail -n 1)
  _have=$(aws sts get-caller-identity --query Account --output text)
  if [ -z "$_want" ] || [ "$_want" != "$_have" ]; then
    echo "Environment $install_env is account ${_want:-<unset in $install_env.tfvars>}, but your credentials are for $_have." >&2
    exit 1
  fi
  echo "Environment $install_env, account $_have." >&2
}
