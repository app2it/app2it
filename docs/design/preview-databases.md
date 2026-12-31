# Preview databases

**Status:** approved December 31, 2026, with the recommended decisions. Built, and tested on a real
installation the same day ([results](#results-on-aws)).

## Problem

A branch preview uses the project's production database. So a branch that changes a table changes it for everyone, a test
order in a preview is a real order, and anyone with a preview link can reach production data through the app. For the same
reason, [deploy tasks](deploy-tasks.md) don't run on previews, so a migration is first tried on production.

The aim is that a branch can change its database without touching production.

## Proposal

Each preview of a project with an app2it database gets its own empty database:

```text
main ───────────► live app ──────────► app2it_prj_1a2b…
feature/login ──► its preview ───────► app2it_prj_1a2b…_pv_2ad5623197
feature/search ─► its preview ───────► app2it_prj_1a2b…_pv_9c01e4d7aa
```

- **Created** by the branch's first preview build, on the same Postgres server, with its own role and password.
- **Kept** across pushes to the branch, so data entered while testing stays.
- **Deleted** with the preview: when the branch is deleted, with `app2it preview rm`, or 7 days after the last push. To start
  again with an empty one, remove the preview and push again.
- **Filled** by the project's deploy tasks, which now run on these previews. The preview's `DATABASE_URL` is the only one it gets.

An app may want sample data in a preview. The release of a preview gets one more variable, `APP2IT_PREVIEW`, with the branch's name:

```js
if (process.env.APP2IT_PREVIEW) await loadSampleData(pool);
```

A project that wants today's behavior says so:

```toml
[database]
enabled = true
preview = "shared"     # previews use the production database
```

## Decisions

| | Recommended | Instead of | Why |
|---|---|---|---|
| 1. Default | **A separate database.** This changes the v0.5.0 plan | Sharing, unless `preview = "separate"` | The safe choice shouldn't need a setting, as with private apps. Nobody else runs app2it yet, so changing it later would cost more |
| 2. Contents | Empty | A copy of production | A copy puts real people's data behind preview links, and takes time and space |
| 3. Deploy tasks | Run on a preview with its own database, at the preview's address | Never on previews | It tests the migration before production sees it |
| 4. Connections | 5 for each preview | The project's 20, or 10 on a small installation | Eight previews must not use up the server's connections. A guide's pool of 2 fits |
| 5. `APP2IT_PREVIEW` | Set on every preview | Nothing | Without it an app can't tell that it should load sample data |

**The cost of decision 1:** an app without a deploy task that also doesn't migrate at startup gets an empty database, so its
preview fails until it does one or the other. The deploy log says that the database is new and empty, and links to the guide.

## Details

- **Which projects.** Any project with an app2it database, whether from `app2it.toml` or `app2it db create`. If the app sets its own
  `DATABASE_URL`, for example to a database elsewhere, previews still get that one, and the log says so.
- **A preview before the first live deploy** creates only the preview's database. Today it creates the production one.
- **The setting comes from the branch's own `app2it.toml`.** It prevents accidents. It isn't a barrier against someone who can
  push, because they can already deploy to production.
- **Failed tasks.** A preview has one address, so the new release is already there when its tasks run. If one fails, the
  address goes back to the release it had.
- **Waiting.** A project makes one release at a time, so a preview's tasks can hold up its live release for up to 5 minutes.
- **Task calls.** They are signed and skip the preview's sign-in, as for the live app. The app's access policy, which now names the
  `production` and `next` addresses, also gets `pv-*`. Only the control plane's role is allowed.
- **Isolation.** `dbprov.Provisioner` already makes a role that can open only its own database and closes that database to
  everyone else. The same code makes these, so neither the preview nor production can open the other's.
- **Storage.** A new table, `preview_databases`, holds the project, branch, name and encrypted URL. The encryption binds the URL
  to the project and branch, so one row's value can't be used in another.
- **Removal order:** address, database, record. Each step can be repeated.
- **A push during removal.** Today the cleanup can remove a preview that a push has just revived. It must check again right before
  it starts, and wait while that branch is building. This fixes an existing bug as well.
- **Deleting a project** also drops its previews' databases, without asking separately: they are copies for testing.
  `app2it db destroy` removes only the production database.
- **Showing it.** `app2it preview list` and the console say which database each preview uses.
- **Audit.** `database.create` and `database.delete` events, with the branch.

## What stays shared

A preview still gets the project's **other settings and secrets**. If the app sends email or takes payments, its preview does too,
with the same keys. The guide must say this first. Separate settings for previews are a later item.

## Limits

- 8 previews for each project, as now, so at most 8 more databases.
- An empty Postgres database takes about 8 MB. Eight previews of 50 projects are about 3 GB.
- An idle preview holds no connections, because its app isn't running.
- Aurora's backups include them for 7 days, like any database.

## Later: a copy of production data

An empty database shows that a change works, but not what it does to real data. A builder may want to see that before promoting. The
setting has room for it: `preview = "copy"`. It isn't built, and needs its own design. The questions to settle:

- **Who may turn it on.** A copy puts real people's data behind preview links. It should need an administrator's permission, or at
  least a project maintainer, and be in the audit log. It can't be only a line that any branch can change.
- **Which data.** Everything, or without the columns that a project lists as private.
- **How.** A dump and restore works everywhere, but is slow and doubles the storage. An Aurora clone is fast for any size, but
  copies the whole server, with every project's data, so it needs a separate server and more care.
- **How long.** A copy should expire sooner than 7 days, and refresh only when asked.
- **Side effects.** Real email addresses with the live app's email key means a preview can write to real customers. Separate preview
  settings should come first.

## Not included

- Copying production data, for now.
- Separate settings and secrets for previews.
- A database for the verify-first address. It is the next production release, so it uses the production database.
- `app2it db info` for a preview's database.

## Tests

- **Automatic, on real Postgres:** each role can't open the other's database; the connection limit; create, reuse and drop;
  the encrypted URL can't be moved to another branch; a push during removal; project deletion; `preview = "shared"`.
- **On the demo,** with a temporary app: a branch adds a column and production doesn't have it; a failed task puts the
  preview's old release back; sample data; removal drops the database; the server's list of databases is back to where it
  started.

## Size

80,000–110,000 tokens, 1 to 1.5 hours, including the tests on the demo. One database migration, no Terraform change.

## Results on AWS

Tested December 31, 2026, on a small installation, with a temporary Node app that used the code from the
[sample data guide](../users/sample-data.md). The app was deleted afterwards.

| Case | Result |
|---|---|
| Preview before the first live deploy | Created only the preview's database. The task made the tables and loaded 503 sample rows |
| Second push to the branch | Same database, and the rows were not loaded twice |
| First live deploy | Created the production database, with no sample rows and no `APP2IT_PREVIEW` |
| Each side opens the other's database | Refused both ways (`42501`, permission denied) |
| A migration that adds a required column | Failed on the sample rows. The preview went back to its previous release |
| The same migration with a default | Worked on the preview. The live app's table never changed |
| `app2it preview rm` | Gone in about 14 seconds, with its database. The next push made a new one |
| A push right after `app2it preview rm` | The preview and its data stayed |
| `preview = "shared"` | Used the production database, with a warning in the log, and ran no tasks |
| Deleting the project with a preview left | Dropped the preview's database. The app's log groups and their lines stayed, with 90-day retention |

After the upgrade, Terraform removed only the control plane's permission to delete log groups.

One finding: Express answers an error with "Internal Server Error" only, so the deploy log didn't say why the migration failed. The
guides now show how to answer with the reason.
