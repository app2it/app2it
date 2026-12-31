---
title: Previews and verify-before-switch
description: Branch previews, private links, and checking a release before it goes live.
sidebar:
  order: 6
---

## Branch previews

Every branch you push, other than the default branch, is built and served at
its own private address:

```bash
git push app2it feature/login
# remote: app2it: preview dep_… queued for feature/login@1a2b3c4 at
#         https://shop--feature-login.apps.example.com (private: …)
app2it preview list               # branches, hosts, commits, last push
app2it preview url                # signed link for the checked-out branch
app2it preview url feature/login --ttl 2h --path /cart
app2it preview rm feature/login   # remove it now
```

- The host is `<project>--<branch>`, with the branch lowercased and other
  characters turned into `-`. Very long or clashing names get a short suffix;
  `app2it preview list` shows the actual host.
- Each push to the branch updates its preview. Previews deploy on push even
  when auto-deploy is off: that setting only governs the default branch.
- A preview is removed when you delete the branch
  (`git push app2it :feature/login`), 7 days after its last push, or with
  `app2it preview rm`.

### What a preview shares with the live app

**A preview gets the project's environment variables, secrets included.** If the app sends email or takes payments, so does its
preview.

**It gets its own database.** The first push of a branch creates an empty one. Changes there never reach production.

- It keeps its data across pushes, and is deleted with the preview. To start again with an empty one, run
  `app2it preview rm <branch>`, wait until `app2it preview list` no longer shows it, and push again.
- Create its tables with a [deploy task](deploy-tasks.md), which runs on each push, or when the app starts. An app that does neither
  finds no tables.
- It allows 5 connections, so keep your pool at 2.
- `app2it preview list` shows which database each preview uses.

**To have something to look at,** let the app load [sample data](sample-data.md). Previews get `APP2IT_PREVIEW`, the branch's name, so
the app knows when to do it. The live app doesn't have it.

To use the production database in previews instead:

```toml
[database]
enabled = true
preview = "shared"
```

Then a branch's migrations change production, and anyone with a preview link can reach production data through the app. Deploy tasks
don't run on these previews.

If you set `DATABASE_URL` yourself, previews use that database too.

## Private links

Previews are not public. `app2it preview url` prints a link that works for 24
hours (`--ttl` up to `168h`). Opening it sets a cookie for that one host, so
the rest of the site works normally afterwards. Anyone with the link can open
the preview until it expires, so share it like a password. Every link created
is recorded in the audit log. A visitor without a valid link sees
`This preview is private`.

## Verify before switching

To try a release before it takes live traffic:

```bash
app2it deploy --no-traffic        # builds main; serves it only at shop--next
app2it preview url --next         # open it
app2it promote                    # move live traffic to that exact release
```

`app2it promote` does not rebuild: live traffic moves to the same revision you
tried. [Deploy tasks](deploy-tasks.md) run before you try it, so they have already changed the production
database. If its first live request fails, the previous release is put back.

To make every deploy wait for `app2it promote`, pushes to the default branch
included:

```bash
app2it verify-first on
app2it verify-first off
```

Even without verify-first, app2it starts each new release at the private next
host and checks it there before moving live traffic, so a release that fails
to start never reaches your users. `app2it deployments` shows the first
request's time at the next host (cold) and after the switch (warm).

## Rolling back

`app2it rollback` restores an earlier live release; see
[Roll back](getting-started.md#roll-back). Releases that only ever served at
the next host or as previews are not rollback targets; promote them instead.
