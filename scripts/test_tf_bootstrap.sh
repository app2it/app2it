#!/bin/sh
# scripts/tf.sh and make installer-policies, with a stub terraform: no AWS calls.
# tf.sh runs from a copy of the tree, and the make checks are a dry run or stop at
# the guard, so real infra/aws/<env>.* and policy directories are never touched.
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

mkdir -p "$tmp/bin" "$tmp/tree/scripts" "$tmp/tree/infra/aws" "$tmp/tree/infra/bootstrap"
cp "$repo/scripts/tf.sh" "$tmp/tree/scripts/"
cat >"$tmp/bin/terraform" <<'EOF'
#!/bin/sh
echo "$(basename "$PWD"): terraform $* | plan_args=${TF_CLI_ARGS_plan:-}" >>"$TF_STUB_LOG"
EOF
chmod +x "$tmp/bin/terraform"
log="$tmp/log"
out="$tmp/out"
aws="$tmp/tree/infra/aws"
boot="$tmp/tree/infra/bootstrap"

fail() { echo "test_tf_bootstrap: $1"; [ ! -f "$log" ] || cat "$log"; [ ! -f "$out" ] || cat "$out"; exit 1; }
run() {
  : >"$log"
  PATH="$tmp/bin:$PATH" TF_STUB_LOG="$log" sh "$tmp/tree/scripts/tf.sh" "$@" >"$out" 2>&1
}
want_log() { grep -qF -- "$1" "$log" || fail "missing from terraform calls: $1"; }
want_out() { grep -qF -- "$1" "$out" || fail "missing from output: $1"; }

# Bootstrap needs the main stack's backend file.
if run acc-bootstrap plan; then fail "ran without a backend file"; fi
want_out "infra/aws/acc.tfbackend"

cat >"$aws/acc.tfbackend" <<'EOF'
# Written by scripts/bootstrap-state.sh. Per installation; not committed.
bucket       = "b"
key          = "app2it/acc/terraform.tfstate"
region       = "us-east-1"
encrypt      = true
use_lockfile = true
EOF

# It uses its own variables file.
if run acc-bootstrap plan; then fail "ran without a bootstrap tfvars"; fi
want_out "infra/bootstrap/acc.tfvars"
: >"$boot/acc.tfvars"

# Same bucket and settings, its own state key, in infra/bootstrap.
run acc-bootstrap plan -out=x || fail "bootstrap plan failed"
want_log "bootstrap: terraform init -reconfigure -input=false"
want_log "-backend-config=../aws/acc.tfbackend -backend-config=key=app2it/acc/bootstrap.tfstate"
want_log "bootstrap: terraform plan -out=x | plan_args=-var-file=acc.tfvars -var=environment=acc"

# An explicit init reaches the same backend.
run acc-bootstrap init -upgrade || fail "bootstrap init failed"
want_log "-backend-config=key=app2it/acc/bootstrap.tfstate -upgrade"

# Never guess a state key: writing over another state would be destructive.
sed 's/terraform\.tfstate/other.tfstate/' "$aws/acc.tfbackend" >"$aws/odd.tfbackend"
: >"$boot/odd.tfvars"
if run odd-bootstrap plan; then fail "accepted an unexpected state key"; fi
want_out "infra/aws/odd.tfbackend"

if run -bootstrap plan; then fail "accepted an empty environment"; fi

# A file that would load for every environment is refused in the module too.
: >"$boot/terraform.tfvars"
if run acc-bootstrap plan; then fail "accepted infra/bootstrap/terraform.tfvars"; fi
want_out "infra/bootstrap/terraform.tfvars"
rm "$boot/terraform.tfvars"

# The main stack behaves as before.
if run acc plan; then fail "main stack ran without its tfvars"; fi
want_out "infra/aws/acc.tfvars"
: >"$aws/acc.tfvars"
run acc plan || fail "main stack plan failed"
want_log "aws: terraform init -reconfigure -input=false -backend-config=acc.tfbackend"
want_log "aws: terraform plan | plan_args=-var-file=acc.tfvars -var=environment=acc"
run acc init -upgrade || fail "main stack init failed"
want_log "aws: terraform init -reconfigure -input=false -backend-config=acc.tfbackend -upgrade"

# make installer-policies: dry run only.
cd "$repo"
make -n installer-policies ENV=acc >"$out"
want_out "installer-policy.py --config infra/aws/acc.installer.json --validate --out-dir infra/bootstrap/.new.acc.installer-policies"
want_out "boundary-policy.py --config infra/aws/acc.installer.json --out-dir infra/bootstrap/.new.acc.installer-policies"
want_out "mv infra/bootstrap/.new.acc.installer-policies infra/bootstrap/acc.installer-policies"
# By line number, because make can add lines of its own when run from make test.
line_of() { grep -nF -- "$1" "$out" | head -n 1 | cut -d: -f1; }
[ "$(line_of 'boundary-policy.py')" -lt "$(line_of 'rm -rf infra/bootstrap/acc.installer-policies')" ] ||
  fail "the old directory must go only after generation"
make -n installer-policies ENV=acc VALIDATE=0 >"$out"
if grep -q -- "--validate" "$out"; then fail "VALIDATE=0 still validates"; fi
# An exported ENV must not select what gets replaced: this stops at the guard.
if env -u MAKEFLAGS ENV=test-tf-bootstrap-exported make installer-policies >"$out" 2>&1; then fail "ran on an exported ENV"; fi
want_out "usage: make installer-policies ENV=<env>"
if make installer-policies 'ENV=../x' >"$out" 2>&1; then fail "accepted an unsafe ENV"; fi

# The committed fixtures must match what the generators write now.
fixtures="$repo/infra/bootstrap/tests/fixtures"
python3 "$repo/scripts/installer-policy.py" --config "$fixtures/acc.installer.json" --out-dir "$tmp/ok" >/dev/null
python3 "$repo/scripts/boundary-policy.py" --config "$fixtures/acc.installer.json" --out-dir "$tmp/ok"
diff -r "$tmp/ok" "$fixtures/ok" >"$out" || fail "fixtures are stale; run infra/bootstrap/tests/fixtures/regenerate.sh"

echo 'test_tf_bootstrap: ok'
