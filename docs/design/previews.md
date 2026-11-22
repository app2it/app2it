# Branch previews and verify-before-switch (V3 item 2)

Status: **implemented and verified on example-dev** (D58, D59, D61), October 19, 2026. Builds on
[rollback](rollback.md).

## What users get

| Command or event | Result |
|---|---|
| Push a branch other than the default | Builds and serves it at `https://<project>--<branch>.<domain>` (private) |
| Push again | Updates that preview |
| Delete the branch, 7 days without a push, or `app2it preview rm <branch>` | The preview is torn down |
| `app2it deploy --no-traffic` | Builds the default branch and serves it only at `https://<project>--next.<domain>` (private) |
| Project setting `verify-first on` | Every default-branch deploy, pushes included, waits at `--next` |
| `app2it promote` | Moves live traffic to the revision at `--next` (the exact revision you tested; no rebuild) |
| `app2it preview url [branch]` | Prints a signed link valid 24 hours (`--ttl`, up to 7 days) |
| `app2it preview list` | Previews with branch, URL, commit and last push |

Previews deploy on push regardless of the auto-deploy setting, which only
governs the default branch. Previews and `--next` share the production database
(D58), so migrations must be backward compatible.

## Hostnames

- `<label>` is one DNS label (the wildcard certificate covers one level):
  `<slug>--<branch>` with the branch lowercased, every run of other characters
  replaced by `-`, and trimmed. If the result is over 63 characters, or is
  already used by another preview or project, it is cut and given a 6-hex
  suffix from the branch name's SHA-256.
- New project slugs may no longer contain `--`, so preview labels cannot
  collide with project slugs. Existing slugs are unaffected; label allocation
  also checks for existing projects.
- `<slug>--next` is the verify host. A branch whose label would be `next` gets
  the hash suffix.

## AWS shape

- Each project keeps one Web Function. Previews and next are extra endpoints on
  it: `next`, and `pv-<10 hex of the branch's SHA-256>` per preview. A preview
  deploy creates a new revision and points only its endpoint at it, so live
  traffic never moves (endpoints use disabled auto-deployment).
- The function's resource policy grants CloudFront `InvokeWebFunctionEndpoint`
  on `…/endpoint/*` (all of the function's endpoints, which are all app2it's).
- Route store values for private hosts are `p:<endpoint domain>`. Public routes
  stay a bare domain. Startup reconciliation only touches bare-domain values, so
  it never removes private routes; previews remove their own.
- Web Functions allow 10 endpoints per function (verified Oct 19), so a
  project has at most 8 previews; a push that would create a ninth is refused
  with a message to remove one.

## Private links

- A random 32-byte key lives in the route store under `_key` (not a valid
  label, so never routable). The control plane creates it on first use and
  reads it at startup. Deleting it invalidates every link.
- A token is `<expiry unix seconds>.<hex HMAC-SHA256(key, "<label>.<expiry>")>`.
  It binds one host and one expiry.
- `https://<label>.<domain>/_appit/auth?t=<token>&next=<path>` is the link. The
  edge function checks the token, sets cookie `__Host-appit-preview=<token>`
  (`Secure; HttpOnly; SameSite=Lax; Path=/`, expiring with the token), and
  redirects to `next` (a relative path only).
- Every request to a private host needs a valid cookie. Otherwise the edge
  returns 401 with a short page telling the visitor to ask for a link. The
  cookie is removed before the request reaches the app.
- The deployer's first-request probe signs its own short-lived token.

## Deployments

- New deployment field `target`: `live` (default; existing rows), `next` or
  `preview`. New field `revision_id`.
- A push of a non-default branch queues a `preview` deployment. A default-branch
  push queues `next` when verify-first is on, otherwise `live` (as today).
  `app2it deploy --no-traffic` queues `next`.
- The "newer push supersedes an older queued push" rule now applies per
  branch, so a preview push never skips a production push.
- `app2it promote` queues a `promote` deployment (target `live`, source the
  READY `next` deployment that the next endpoint currently serves). The worker
  skips the build and points the live endpoint at the source's revision; the
  D25 health check applies. Rollback (D58) only considers `live` deployments.
- A deploy to `live` first serves the revision at `next`, probes it there
  (warming it and recording the first response), then switches live and probes
  again. Both times are stored and shown in `app2it deployments`. If the `next`
  probe returns 502/504, the deploy fails and live traffic never moves.

## Teardown

- The git server now reports branch deletions. The control plane marks the
  preview for removal.
- A preview reaper (once a minute) removes previews marked for removal or with
  no push for 7 days: removes the route (no new traffic), then the endpoint,
  then the record.
  Each step tolerates "already gone", so a crash midway is retried.
- Revisions are not deleted (none are today).

## Not in scope

Separate preview databases, preview environment-variable overrides, GitLab,
and comments on PRs (GitHub integration, next item).
