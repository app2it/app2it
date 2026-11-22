# Rollback (V3 item 1)

Status: **implemented**, October 18, 2026 (D58); not yet exercised on AWS. First V3 feature; the
"point live at a release" step it adds is reused later by verify-before-switch
and promote ([roadmap](roadmap.md#v3-developer-experience)).

## Goal

Undo a bad release in seconds without rebuilding: `app2it rollback` puts an
earlier deployment's bundle back live. Most apps are low traffic, so a quick
undo is worth more than gradual rollouts.

## Behavior

- `app2it rollback [deployment-id] [--yes]`
  - Without an ID, the target is the release that was live before the current
    one. Repeated rollbacks keep walking back (A → B → C) rather than
    flipping between the last two (see [Target selection](#target-selection)).
  - Shows the target's commit, branch and age and asks for confirmation
    unless `--yes`; then follows progress like `app2it deploy`.
  - Ends by saying auto-deploy is paused and how to resume
    (`app2it auto-deploy on`, or `app2it deploy`).
- The restored release runs with **today's** environment variables, secrets
  and `DATABASE_URL`, not the ones it was deployed with. A rotated secret stays
  rotated. (User decision: current env over an exact old revision.)
- **Auto-deploy is paused** by turning on the project's existing
  `manual_deploy` setting, so a teammate's push cannot put the bad code
  straight back. Pushes are still recorded. (User decision.)

## API

`POST /api/projects/{slug}/rollback` with an optional body
`{"deployment_id": "dep_…"}`. Developer role, as for deploy.

The target must belong to the project, be `READY`, and have a different
bundle from the live release. A rollback deployment named as the target stands
for its source. Otherwise the request returns 4xx with a clear message (`404` unknown
deployment, `409` not READY or already live).

In one store transaction it:
1. queues a new deployment with trigger `rollback`, `source_deployment_id` set
   to the target, and the target's commit and branch;
2. sets `manual_deploy = true` (only if it was off);
3. records one `deploy.rollback` audit event whose detail includes the target
   and `auto_deploy_paused`.

The response is the queued deployment, the target, and `auto_deploy_paused`
(whether this request paused it). `{"dry_run": true}` returns only the target
and changes nothing; the CLI uses it to show what it will restore before
asking for confirmation, then rolls back to exactly that deployment.

## Data model

Two new nullable columns on `deployments`:

| Column | Meaning |
|---|---|
| `source_deployment_id` | Deployment whose bundle is reused. Empty for builds. |
| `entry` | Entry file detected by the build (`Plan.Entry`). Recorded for every build from now on. |

The rollback deployment copies the source's `s3_artifact_key`,
`artifact_version` and `entry` when it is released.

### Target selection

"Live" is the most recently completed `READY` deployment. Its *origin* is its
`source_deployment_id` if set, otherwise itself. The default target is the
most recent `READY` deployment created before the origin whose bundle differs
from the live one's. So after A, B, C (C bad), a rollback restores B; a second
rollback restores A, not C.

## Pipeline

- Workers claim rollbacks like any queued deployment, so per-project
  serialization and "a newer queued deployment supersedes an older one" still
  apply. A rollback queued during a build waits behind it.
- A claimed rollback skips the build and goes straight to `DEPLOYING`.
- Release environment assembly (project variables, `DATABASE_URL`, database CA
  variables) moves out of `runBuild` into one function used by builds and
  rollbacks.
- The deployer path is unchanged. A rollback creates a new revision, so the D25
  502/504 health check also guards it.
- **Fallback:** a source deployment without a recorded `entry` (built before
  this change) is rebuilt from its commit. The log says why.
- A target without a bundle fails before anything is released. If the
  release step fails for a rollback (for example, a bundle removed from S3),
  the error adds that the bundle of `dep_…` was reused and suggests deploying
  its commit. Bundles are currently never deleted, so this is a safeguard
  rather than a pre-check; a bundle retention policy would need a check
  (`HeadObject` on the recorded version) before queuing.
- The database CA file is whatever the old bundle contains. A CA added later
  is not added on rollback (rare; documented).

## Testing

- Store conformance (MemStore and Postgres): entry recorded by builds; the
  rollback is queued, auto-deploy paused and audited atomically; duplicates
  and unknown projects leave nothing behind.
- Target selection (unit): linear history, repeated rollbacks, failed and
  queued deployments, requested and already-live targets, no earlier release.
- API: permissions, wrong project, unknown, non-READY and already-live
  targets, auto-deploy pausing, audit events.
- Pool: build skipped, source bundle reused, current env applied, fallback
  rebuild, missing bundle message.
- CLI end-to-end against the in-process control plane.
- `make test`, `make build`. A real-AWS check on dev is optional and needs
  approval.

## Out of scope

- Restoring the exact old revision (old env). Can be added later as an option.
- Database rollback. Schema changes are not undone; this is why migrations
  should be backward compatible.
- Verify-before-switch and previews (next V3 item).
