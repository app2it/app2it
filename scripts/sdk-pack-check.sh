#!/usr/bin/env bash
# Pack sdk/node and use the tarball as an app would: only dist/ ships, both
# entry points install, typecheck and import. No network: the SDK has no
# runtime dependencies.
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
npm --prefix sdk/node run --silent build >/dev/null
tarball=$(cd sdk/node && npm pack --silent --pack-destination "$work")
contents=$(tar -tzf "$work/$tarball" | sort)
unexpected=$(printf '%s\n' "$contents" | grep -v -E '^package/(package\.json|README\.md|dist/.*)$' || true)
if [[ -n $unexpected ]]; then
  echo "sdk-pack-check: unexpected files in the package:" >&2
  printf '%s\n' "$unexpected" | sed 's/^/  /' >&2
  exit 1
fi
printf '%s\n' "$contents" | grep -q '^package/dist/index.js$' || { echo 'sdk-pack-check: dist/index.js missing' >&2; exit 1; }
printf '%s\n' "$contents" | grep -q '^package/dist/browser.js$' || { echo 'sdk-pack-check: dist/browser.js missing' >&2; exit 1; }

app="$work/app"
mkdir -p "$app"
cat > "$app/package.json" <<'JSON'
{"name":"sdk-pack-check","private":true,"type":"module"}
JSON
npm --prefix "$app" install --silent --no-audit --no-fund --offline "$work/$tarball" >/dev/null
cat > "$app/check.ts" <<'TS'
import { app2itAuth } from '@app2it/auth';
import { app2itFetch } from '@app2it/auth/browser';
const auth = app2itAuth({ issuer: 'https://api.example.test', projectId: 'prj_x', jwksUrl: 'https://api.example.test/.well-known/app2it/jwks.json' });
export const types: [typeof auth.verify, typeof app2itFetch] = [auth.verify, app2itFetch];
TS
cat > "$app/tsconfig.json" <<'JSON'
{"compilerOptions":{"target":"es2023","module":"nodenext","moduleResolution":"nodenext","strict":true,"noEmit":true,"skipLibCheck":false,"lib":["es2023","dom"],"types":[]},"files":["check.ts"]}
JSON
sdk/node/node_modules/.bin/tsc -p "$app/tsconfig.json"
# The browser entry only touches window, document and sessionStorage inside
# functions, so importing it in Node is safe.
(cd "$app" && node --input-type=module -e "
const a = await import('@app2it/auth');
const b = await import('@app2it/auth/browser');
if (typeof a.app2itAuth !== 'function' || typeof b.app2itFetch !== 'function') process.exit(1);
")
echo "sdk-pack-check: ok ($tarball)"
