#!/usr/bin/env bash
# MA5 live acceptance against an installed environment (default dev).
#   scripts/ma5-live.sh            grant the test users, run the suite, restore
#   scripts/ma5-live.sh setup      one-time: create test accounts and auth-demo-2
#                                  (MA5_REFERENCE_APP: path to the auth-demo reference app)
#   scripts/ma5-live.sh --dry-run  print what a run would do; touches nothing
# Test users come from Secrets Manager (app2it-<env>/ma5-live-users), a JSON
# object {alice:{username,password,email}, bob:{...}, carol:{...}}. Every run
# needs the operator's approval: it changes grants on app2it-<env>.
set -euo pipefail
cd "$(dirname "$0")/.."
mode=run
case "${1:-}" in
  setup) mode=setup ;;
  --dry-run) mode=dry ;;
  "") ;;
  *) echo "usage: $0 [setup|--dry-run]" >&2; exit 2 ;;
esac

# who (as in MA5_<WHO>_EMAIL), role, project
grant_specs=(
  "ALICE admin auth-demo"
  "ALICE user auth-demo-2"
  "CAROL user auth-demo"
)
# grant_args sets args for one spec, without eval.
grant_args() {
  set -- $1
  local v="MA5_$1_EMAIL"
  args=(--user "${!v}" --role "$2" --project "$3")
}

if [[ $mode == dry ]]; then
  domain=${MA5_DOMAIN:-<app_domain from terraform>}
  echo "Would use https://api.$domain and https://auth-demo.$domain, https://auth-demo-2.$domain, https://lantern.$domain"
  for g in "${grant_specs[@]}"; do set -- $g; echo "app2it protect grant --user \$MA5_$1_EMAIL --role $2 --project $3"; done
  echo "(cd web && npx playwright test -c playwright.live.config.ts)"
  for g in "${grant_specs[@]}"; do set -- $g; echo "app2it protect revoke --user \$MA5_$1_EMAIL --role $2 --project $3   # always, on exit"; done
  exit 0
fi

. scripts/tf-env.sh
require_account
domain=$(tf_out app_domain)
region=$(tf_out region)
secret_id="app2it-$install_env/ma5-live-users"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
go build -o "$work/app2it" ./cmd/app2it
app2it() { "$work/app2it" "$@"; }

# Parse the secret once, through pipes (no here-strings: bash 3.2 writes them
# to temp files). Values stay in unexported shell variables; only the
# Playwright command receives them. Errors name keys, never values.
secret_names=()
for who in ALICE BOB CAROL; do
  for key in USERNAME PASSWORD EMAIL; do secret_names+=("MA5_${who}_$key"); done
done
unset "${secret_names[@]}"
while IFS= read -r -d '' name && IFS= read -r -d '' value; do
  known=
  for k in "${secret_names[@]}"; do [[ $k == "$name" ]] && known=1; done
  if [[ -z $known ]]; then echo "ma5-live: unexpected key in the secret parse output." >&2; exit 1; fi
  printf -v "$name" '%s' "$value"
done < <(aws secretsmanager get-secret-value --secret-id "$secret_id" --region "$region" --query SecretString --output text |
  python3 -c '
import json, sys
d = json.load(sys.stdin)
for who in ("alice", "bob", "carol"):
    for key in ("username", "password", "email"):
        v = d.get(who, {}).get(key)
        if isinstance(v, str) and v and "\0" not in v:
            sys.stdout.write("MA5_%s_%s\0%s\0" % (who.upper(), key.upper(), v))
' 2>/dev/null)
need=("${secret_names[@]}")
[[ $mode == setup ]] && need=(MA5_ALICE_EMAIL MA5_BOB_EMAIL MA5_CAROL_EMAIL)
for name in "${need[@]}"; do
  if [[ -z ${!name:-} ]]; then
    echo "ma5-live: secret $secret_id has no non-empty $name (expected {alice:{username,password,email},bob:{...},carol:{...}}), or it could not be read." >&2
    exit 1
  fi
done

app2it admin users >/dev/null 2>&1 || { echo "Log in as a platform admin on app2it-$install_env first (app2it login)." >&2; exit 1; }

if [[ $mode == setup ]]; then
  for who in ALICE BOB CAROL; do
    email_var="MA5_${who}_EMAIL"
    if ! app2it admin user "${!email_var}" >/dev/null 2>&1; then
      app2it admin create-user --email "${!email_var}" --name "ma5-$(tr A-Z a-z <<<"$who")" >/dev/null
      app2it admin reset-tokens "${!email_var}" >/dev/null
      echo "Created app2it account ${!email_var} (its first token was revoked)."
    fi
  done
  if ! app2it protect --project auth-demo-2 >/dev/null 2>&1; then
    src=${MA5_REFERENCE_APP:?set MA5_REFERENCE_APP to a checkout of the auth-demo reference app}
    git clone -q "$src" "$work/auth-demo-2"
    (cd "$work/auth-demo-2" && app2it init --name auth-demo-2 --slug auth-demo-2 >/dev/null && git push -q app2it HEAD:main)
  fi
  ready=
  for _ in $(seq 1 60); do
    if app2it deployments --project auth-demo-2 2>/dev/null | grep -q 'READY'; then ready=1; break; fi
    sleep 10
  done
  if [[ -z $ready ]]; then
    echo "ma5-live: auth-demo-2 has no READY deployment after 10 minutes; check: app2it deployments --project auth-demo-2" >&2
    exit 1
  fi
  echo "Deployed auth-demo-2 (a READY deployment exists)."
  app2it protect on --project auth-demo-2
  exit 0
fi

restore() {
  trap '' INT
  local g out failed=0
  for g in "${grant_specs[@]}"; do
    grant_args "$g"
    if ! out=$(app2it protect revoke "${args[@]}" 2>&1) && ! grep -q 'no such grant' <<<"$out"; then
      echo "Could not revoke: ${args[*]}" >&2
      failed=1
    fi
  done
  if [[ $failed == 1 ]]; then
    echo "Restore incomplete: revoke manually." >&2
    rm -rf "$work"
    exit 1
  fi
  echo "Restored test-user grants."
}
trap 'restore; rm -rf "$work"' EXIT
for g in "${grant_specs[@]}"; do
  grant_args "$g"
  out=$(app2it protect grant "${args[@]}" 2>&1) || grep -q 'already exists' <<<"$out" || { echo "$out" >&2; exit 1; }
done
# The suite revokes and restores carol itself; it calls the CLI built above.
rc=0
(
  export MA5_APP2IT_BIN="$work/app2it" MA5_REGION="$region" APP2IT_ENV="$install_env" MA5_DOMAIN="$domain" "${secret_names[@]}"
  cd web && exec npx playwright test -c playwright.live.config.ts
) || rc=$?
echo "Report: output/playwright-live/report"
exit $rc
