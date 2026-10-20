# V4 unattended verification

Run these from the repository checkout. They accept no arguments, stop on
failure, and save timestamped logs under `output/v4-tests/`.

| Script | Checks and local effects |
|---|---|
| `scripts/v4-test-backend.sh` | `make test` (including race tests, local PostgreSQL/Floci/container integrations), `make build`, whitespace check. Writes Go caches, test fixtures and binaries. Review skips before claiming integration coverage. |
| `scripts/v4-test-frontend.sh` | Installs locked npm dependencies with lifecycle scripts disabled; TypeScript, unit tests, production build and high-severity dependency audit. Uses npm registry access. |
| `scripts/v4-test-browser.sh` | Installs locked dependencies and Playwright Chromium, builds frontend and runs browser acceptance with a loopback test server. Browser and test fixtures stay local. |

The browser harness is `web/playwright.config.ts`, `web/e2e/` and
`cmd/console-test-server`. The server listens on loopback only, embeds the
built console, and with SSO on creates a temporary Keycloak realm that it
deletes on shutdown. The script exits 2 with **NOT READY** when
`web/playwright.config.ts` or `web/package-lock.json` is missing. That is
not a passing test result. A failed Keycloak start is a failed run, not a
skip.

These scripts do not deploy, run Terraform, mutate AWS resources, push,
commit, merge or create worktrees. Production rollout remains separate.
