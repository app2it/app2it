# Previews and verify-before-switch

## Branch previews

Every branch you push, other than the default branch, is built and served at
its own private address:

```bash
git push appit feature/login
# remote: appit: preview dep_… queued for feature/login@1a2b3c4 at
#         https://shop--feature-login.apps.example.com (private: …)
appit preview list               # branches, hosts, commits, last push
appit preview url                # signed link for the checked-out branch
appit preview url feature/login --ttl 2h --path /cart
appit preview rm feature/login   # remove it now
```

- The host is `<project>--<branch>`, with the branch lowercased and other
  characters turned into `-`. Very long or clashing names get a short suffix;
  `appit preview list` shows the actual host.
- Each push to the branch updates its preview. Previews deploy on push even
  when auto-deploy is off: that setting only governs the default branch.
- A preview is removed when you delete the branch
  (`git push appit :feature/login`), 7 days after its last push, or with
  `appit preview rm`.
- Previews use the project's environment variables and its **production
  database**. A branch that runs migrations changes the production schema, so
  keep migrations backward compatible: add columns and tables first, remove
  old ones in a later release.

## Private links

Previews are not public. `appit preview url` prints a link that works for 24
hours (`--ttl` up to `168h`). Opening it sets a cookie for that one host, so
the rest of the site works normally afterwards. Anyone with the link can open
the preview until it expires, so share it like a password. Every link created
is recorded in the audit log. A visitor without a valid link sees
`This preview is private`.

## Verify before switching

To try a release before it takes live traffic:

```bash
appit deploy --no-traffic        # builds main; serves it only at shop--next
appit preview url --next         # open it
appit promote                    # move live traffic to that exact release
```

`appit promote` does not rebuild: live traffic moves to the same revision you
tried. If its first live request fails, the previous release is put back.

To make every deploy wait for `appit promote`, pushes to the default branch
included:

```bash
appit verify-first on
appit verify-first off
```

Even without verify-first, appit starts each new release at the private next
host and checks it there before moving live traffic, so a release that fails
to start never reaches your users. `appit deployments` shows the first
request's time at the next host (cold) and after the switch (warm).

## Rolling back

`appit rollback` restores an earlier live release; see
[Roll back](getting-started.md#roll-back). Releases that only ever served at
the next host or as previews are not rollback targets; promote them instead.
