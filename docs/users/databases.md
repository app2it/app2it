---
title: Databases
description: The project PostgreSQL database, TLS, and how to migrate and seed.
sidebar:
  order: 4
---

A project can have one Postgres database. It belongs to the project. Deploys reuse it, and a new deploy does not wipe it.

## Turn it on

Either of these creates it. Doing both, or creating it twice, keeps the same database and the same data.

```bash
app2it db create
```

```toml
[database]
enabled = true
```

With the manifest, the database is created on the first build that contains that setting. `app2it db create` from the CLI still needs a deploy before the running app can see it:

```bash
app2it deploy
```

```bash
app2it db info            # host, database name, role, size, connections, largest tables
app2it db info --url      # DATABASE_URL, including the password
```

The URL is a secret. `--url` prints it.

The role and the database are both named `app2it_<project id>`. The role can log in and can create tables in its own database. It cannot create databases, roles, or extensions that need superuser rights. Create tables from the app. Do not run `CREATE DATABASE`.

## What the running app receives

`DATABASE_URL` is set on the running function whenever the project has a database. It is a normal Postgres URL with `sslmode=require`.

The build does not receive `DATABASE_URL`. The build cannot reach the database, so a build script cannot migrate. A start script cannot migrate either, because the platform imports one file instead of running a command. Use a [deploy task](deploy-tasks.md).

While this database exists, `app2it env set DATABASE_URL=...` is rejected. `app2it db create` is rejected if you already set `DATABASE_URL` yourself. Pick one: the managed database, or your own URL in the environment.

On the hosted platform the release also sets `NODE_EXTRA_CA_CERTS` and `PGSSLROOTCERT` to the RDS certificate bundle it places at `.app2it/database-ca.pem`. Leave both unset so that happens. Node's `pg` driver treats `sslmode=require` as full certificate verification, and the RDS authorities are not in Node's default trust store. This path was verified with `pg` 8.16.3. Do not pass `ssl: { rejectUnauthorized: false }`. That disables the check. Do not pass a custom `ssl` object at all. Let `pg` read `sslmode` from the URL.

`pg` 8.x logs `SECURITY WARNING: The SSL modes 'prefer', 'require', and 'verify-ca' are treated as aliases for 'verify-full'` to stderr when it connects. That is expected: it confirms the connection is fully verified. It appears in `app2it logs` as an `ERROR`-level line, and you can ignore it.

```js
const { Pool } = require('pg');

const pool = new Pool({
  connectionString: process.env.DATABASE_URL,
  max: 2,
  idleTimeoutMillis: 10000,
  connectionTimeoutMillis: 8000
});
```

`max: 2` matters. The role allows 20 connections for the whole project, or 10 on a small installation, and more than one copy of the app can be warm at once. A default pool of 10 on two copies uses the whole budget, and the next connection fails.

## Previews

Each [branch preview](previews.md#what-a-preview-shares-with-the-live-app) gets its own empty database, unless `preview = "shared"`
is set under `[database]`. Your app can fill it with [sample data](sample-data.md).

## Migrate with a deploy task

Run migrations in a [deploy task](deploy-tasks.md). app2it calls it on the new release before visitors reach it, and keeps the old
release if it fails.

```toml
[[tasks]]
name = "migrate"
trigger = "deploy"
path = "/tasks/migrate"
timeout = "2m"
```

Apply SQL files from the repository in filename order. Record each filename in a `schema_migrations` table. Take a Postgres advisory lock for the whole run so two warm copies do not apply the same file together. Run each file in its own transaction. If a file fails, roll that transaction back, release the lock, and leave the version unrecorded so the next run tries it again.

```text
migrations/001_schema.sql
migrations/002_seed.sql
```

`001_schema.sql` creates the tables. `002_seed.sql` inserts demo rows with `ON CONFLICT DO NOTHING` (or `WHERE NOT EXISTS` when there is no unique key to conflict on). Seeds then run once per database. A restart does not duplicate them. Deleting a seeded row does not bring it back. Editing a file that has already been applied does nothing. Add `003_something.sql` for the next change.

With the `pg` package:

```js
import { readdir, readFile } from 'node:fs/promises';

const LOCK = 727274; // any constant number that is yours alone

export async function migrate(pool) {
  const dir = new URL('./migrations/', import.meta.url);
  const db = await pool.connect();
  const applied = [];
  try {
    await db.query('SELECT pg_advisory_lock($1)', [LOCK]);
    await db.query('CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY, applied_at timestamptz DEFAULT now())');
    const done = new Set((await db.query('SELECT name FROM schema_migrations')).rows.map(r => r.name));
    for (const name of (await readdir(dir)).filter(f => f.endsWith('.sql')).sort()) {
      if (done.has(name)) continue;
      const sql = await readFile(new URL(name, dir), 'utf8');
      try {
        await db.query('BEGIN');
        await db.query(sql);
        await db.query('INSERT INTO schema_migrations (name) VALUES ($1)', [name]);
        await db.query('COMMIT');
      } catch (err) {
        await db.query('ROLLBACK');
        throw new Error(`${name}: ${err.message}`);
      }
      applied.push(name);
    }
    return applied;
  } finally {
    await db.query('SELECT pg_advisory_unlock($1)', [LOCK]).catch(() => {});
    db.release();
  }
}
```

## Or migrate after listen

Without a task, an app can migrate when it starts. The new release may then have visitors when a migration fails. Listen first, then migrate: a slow migration can't spend the nine-second import limit, and the platform can mark the process ready.

Serve HTML as soon as the process is listening if the page does not need the database. Hold API routes until migration finishes. If it fails, answer those routes with `503` and the error. The `dock-slips` example is a todo list that does this. The `screening-room` example uses the same boot sequence for a video catalog, play counts, and notes.

A sketch of the boot sequence:

```js
const http = require('http');
const { Pool } = require('pg');

const port = Number(process.env.PORT || 3000);
let ready = null;

const server = http.createServer(async (req, res) => {
  if (req.url === '/') {
    res.end('/* page HTML */');
    return;
  }
  try {
    await ready;
  } catch (err) {
    res.writeHead(503, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ error: err.message }));
    return;
  }
  // read the body to the end, then query and respond
});

server.listen(port, '0.0.0.0', () => {
  ready = migrate(new Pool({ connectionString: process.env.DATABASE_URL, max: 2 }));
});
```

Use one advisory-lock key per app, a constant 64-bit integer, and unlock it in a `finally` block.

## Try it locally

Create an empty database on your own Postgres and point the app at it. Local URLs use `sslmode=disable`. The hosted URL keeps `sslmode=require`.

```bash
createdb dock_slips
DATABASE_URL='postgres://127.0.0.1:5432/dock_slips?sslmode=disable' npm start
```

The same migration files run locally and in production.

## Take a copy

`app2it projects export <slug>` saves the database as SQL, with the project's code and settings. See [Export or delete a project](export-delete.md).

## Remove it

```bash
app2it db destroy --confirm <slug>
```

`<slug>` has to be the project slug. This terminates connections and deletes the data. Then deploy so the running app loses `DATABASE_URL`.

If `app2it.toml` still says `enabled = true`, the next build creates a new empty database. Remove that setting when you mean for the database to stay gone.

## Size and connections

`app2it db info` also reports the database's size, open connections against the
project's connection limit, the number of tables, and the five largest tables
with their size (including indexes) and estimated rows. It reads PostgreSQL's
catalog only, never your data. Row counts are estimates from the last
`ANALYZE` or autovacuum, so a table just filled can still show 0.
