---
title: Sample data for previews
description: Fill a branch preview's empty database with made-up data, so there is something to look at and test.
sidebar:
  order: 7
---

A [branch preview](previews.md) starts with an empty database. app2it doesn't fill it. Your app does, with a file of made-up
rows that you keep in the repository.

app2it sets `APP2IT_PREVIEW` to the branch's name on previews only, so the live app never loads the file.

## 1. Write the file

`sample-data.sql`, next to your server file:

```sql
INSERT INTO customers (name, email) VALUES
  ('Ada Example', 'ada@example.com'),
  ('A customer with a very long name that may not fit in the table', 'long@example.com'),
  ('Zoë Ünicode', 'zoe@example.com');

-- Many rows, to see paging and slow queries.
INSERT INTO customers (name, email)
SELECT 'Customer ' || n, 'customer' || n || '@example.com' FROM generate_series(1, 500) AS n;
```

- **Never copy real people's data into it.** It stays in Git, and anyone with a preview link can see it through the app.
- **Use `example.com` addresses.** A preview has the live app's keys, so it can send real email.
- **Leave out `id` columns** that Postgres numbers by itself, or your app's next insert may clash with them.
- **Include awkward cases:** long names, empty values, old dates, and enough rows to fill a page.

## 2. Load it after the migrations

Load it in the [deploy task](deploy-tasks.md) that creates the tables. The task runs on every push and the data stays between
pushes, so check first whether it's already there.

In Node, with the `migrate` function from [Databases](databases.md#migrate-with-a-deploy-task):

```js
import { readFile } from 'node:fs/promises';

async function loadSampleData(pool) {
  const { rows } = await pool.query('SELECT EXISTS (SELECT 1 FROM customers) AS loaded');
  if (rows[0].loaded) return;
  await pool.query(await readFile(new URL('./sample-data.sql', import.meta.url), 'utf8'));
}

app.post('/tasks/migrate', async (req, res) => {
  if (!verifyJob(req.headers, req.originalUrl)) return res.sendStatus(401);
  try {
    const applied = await migrate(pool);
    if (process.env.APP2IT_PREVIEW) await loadSampleData(pool);
    res.send(`applied ${applied.length} migrations`);
  } catch (err) {
    res.status(500).send(err.message);
  }
});
```

In Python, with `psycopg`:

```python
import os
from pathlib import Path

import psycopg

def load_sample_data():
    with psycopg.connect(os.environ["DATABASE_URL"]) as db:
        if db.execute("SELECT EXISTS (SELECT 1 FROM customers)").fetchone()[0]:
            return
        db.execute((Path(__file__).parent / "sample-data.sql").read_text())

@app.post("/tasks/migrate")
def run_migrations(request: Request):
    if not verify_job(request.headers, "/tasks/migrate"):
        raise HTTPException(401)
    try:
        migrate()
        if os.environ.get("APP2IT_PREVIEW"):
            load_sample_data()
    except psycopg.Error as err:
        raise HTTPException(500, str(err))
    return "done"
```

Both load the whole file or nothing. If a statement fails, the task fails, the deploy log shows the reason, and the next push tries again.

## Test a migration on existing rows

On a new preview, every migration runs before the sample data is loaded, so a new migration only meets empty tables. A migration can
work there and still fail on production, for example when it adds a required column. To test it on rows:

1. Create the branch and push it before you add the migration. The preview gets today's tables and the sample data.
2. Add the migration and push again. It now runs on the sample rows.

## Change the sample data

The file is loaded once for each preview. After you change it, start the preview again with an empty database:

```bash
app2it preview rm feature/login     # wait until app2it preview list no longer shows it
git commit --allow-empty -m "Reload sample data"
git push app2it feature/login
```

When a migration renames or removes a column, update the file in the same commit. New previews load it into the newest tables.

## Without a deploy task

If your app migrates [after it starts listening](databases.md#or-migrate-after-listen), call `loadSampleData` right after that, inside
the same lock. Two copies of the app can start at the same time.
