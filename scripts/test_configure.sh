#!/bin/sh
# scripts/configure.sh, restart-control-plane.sh and the installer's single
# sign-on options, with stub terraform, aws and go: no AWS calls, and they run
# from a copy of the tree, so real infra/aws/<env>.* files are never touched.
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

release=$(printf 'r%.0s' $(seq 1 64) | tr r a)
installer=$(printf 'r%.0s' $(seq 1 64) | tr r b)
tree="$tmp/tree"
mkdir -p "$tmp/bin" "$tree/scripts" "$tree/infra/aws"
for f in configure.sh restart-control-plane.sh upgrade-control-plane.sh tf-env.sh tf.sh install.sh; do
  cp "$repo/scripts/$f" "$tree/scripts/"
done
cat >"$tree/infra/aws/test.tfvars" <<EOF
account_id = "123456789012"
environment = "test"
control_plane_release_digest   = "$release"
control_plane_installer_digest = "$installer"
EOF
printf 'bucket = "state"\nkey = "app2it/test/terraform.tfstate"\n' >"$tree/infra/aws/test.tfbackend"

cat >"$tmp/bin/terraform" <<'EOF'
#!/bin/sh
[ "$1" = output ] || exit 0
case "$3" in
  control_plane_config_secret_arn) echo "arn:aws:secretsmanager:us-east-1:123456789012:secret:host-config" ;;
  control_plane_public_url) echo "https://api.apps.example.com" ;;
  log_ingest_secret_arn) echo "arn:aws:secretsmanager:us-east-1:123456789012:secret:log-ingest" ;;
  control_plane_env) echo "DEPLOYER=lambdaweb" ;;
  region) echo "us-east-1" ;;
  control_plane_instance_id) echo "i-0123456789abcdef0" ;;
  artifact_bucket) echo "bundles" ;;
  control_plane_config_secret_arn) echo "arn" ;;
esac
EOF
cat >"$tmp/bin/aws" <<'EOF'
#!/bin/sh
echo "aws $*" >>"$STUB_LOG"
case "$*" in
  *sts\ get-caller-identity*) echo 123456789012 ;;
  *ssm\ send-command*) echo cmd-1 ;;
  *--query\ Status*) echo Success ;;
  *--query\ StandardOutputContent\ *) echo "/opt/app2it/releases/$RUNNING" ;;
  *StandardOutputContent,StandardErrorContent*) printf 'active\nactive\nactive\n' ;;
esac
EOF
cat >"$tmp/bin/go" <<'EOF'
#!/bin/sh
echo "go $* | stdin=$(cat)" >>"$STUB_LOG"
EOF
chmod +x "$tmp/bin/terraform" "$tmp/bin/aws" "$tmp/bin/go"

log="$tmp/log"
out="$tmp/out"
fail() { echo "test_configure: $1"; cat "$log" "$out" 2>/dev/null; exit 1; }
run() {
  : >"$log"
  (cd "$tree" && PATH="$tmp/bin:$PATH" STUB_LOG="$log" RUNNING="${RUNNING:-$release}" APP2IT_ENV=test "$@") >"$out" 2>&1
}
want_log() { grep -qF -- "$1" "$log" || fail "missing from calls: $1"; }
no_log() { ! grep -qF -- "$1" "$log" || fail "unexpected call: $1"; }
want_out() { grep -qF -- "$1" "$out" || fail "missing from output: $1"; }

# A change is written with host-config, then applied by rerunning the running release.
run scripts/configure.sh --check-signin block || fail "configure failed"
want_log "go run ./cmd/host-config --secret-id arn:aws:secretsmanager:us-east-1:123456789012:secret:host-config --public-url https://api.apps.example.com --log-ingest-secret arn:aws:secretsmanager:us-east-1:123456789012:secret:log-ingest --check-signin block | stdin=DEPLOYER=lambdaweb"
want_log "readlink -f /opt/app2it/current"
want_log "app2it release aaaaaaaaaaaa"
want_log "releases/control-plane/$release.tar.gz"

# --no-restart saves without touching the host.
run scripts/configure.sh --no-restart --check-owner report || fail "configure --no-restart failed"
want_log "--check-owner report"
no_log "ssm send-command"
want_out "scripts/restart-control-plane.sh"

# Options configure.sh sets itself are refused.
if run scripts/configure.sh --secret-id other; then fail "accepted --secret-id"; fi
want_out "sets --secret-id itself"
# With no options it rewrites from Terraform's outputs, for example after an apply.
run scripts/configure.sh || fail "configure with no options failed"
want_log "--log-ingest-secret arn:aws:secretsmanager:us-east-1:123456789012:secret:log-ingest | stdin=DEPLOYER=lambdaweb"

# A host running another release stops the restart before anything is installed.
if RUNNING=$installer run scripts/restart-control-plane.sh; then fail "restarted a different release"; fi
want_out "Update infra/aws/test.tfvars"
no_log "app2it release"

# The installer needs all three single sign-on options together.
if run scripts/install.sh test --oidc-issuer https://example.okta.com; then fail "install accepted partial SSO options"; fi
want_out "needs all three"

echo "test_configure: ok"
