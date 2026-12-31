---
title: Python apps
description: Deploy FastAPI, Flask and Django apps, with uv or requirements.txt, a database and app sign-in.
sidebar:
  order: 3
---

app2it runs FastAPI, Flask, Django and other ASGI or WSGI apps on Python 3.15.

**This is a preview.** AWS calls its Python runtime a preview: it has no support or uptime commitment, it can
change, and AWS says not to use it for production. So Python is off until an administrator
[allows it](../operators/preview-runtimes.md). Until then a Python app stops before its build, with a message that says so.

Streamlit, Gradio and other tools that need WebSockets don't work.

## An app that deploys

`main.py`:

```python
from fastapi import FastAPI

app = FastAPI()

@app.get("/")
def home():
    return {"hello": "world"}
```

`requirements.txt`:

```text
fastapi
```

Then `git push app2it main`. AWS runs the web server, so there is no port to listen on and no start command. You
don't need `uvicorn` or `gunicorn`, and app2it doesn't read a `Procfile`.

## Which projects are Python

A project with `requirements.txt`, `pyproject.toml`, `uv.lock` or `Pipfile`, and neither `package.json` nor
`index.html`. To say so yourself:

```toml
[run]
type = "python"
```

A Python app and a Node frontend can't be built together. Commit the built frontend, or use two projects.

## The entry point

app2it needs the name of your app object, as `module:name`. It uses the first of these:

1. `[run] entry` in `app2it.toml`, such as `entry = "api.main:app"`.
2. For Django, the `wsgi.py` next to your settings.
3. `app = ...` or `application = ...` at the start of a line in `main.py`, `app.py`, `asgi.py`, `wsgi.py` or `api.py`.

If a function creates your app, add a `wsgi.py`:

```python
from shop import create_app

app = create_app()
```

The app has about nine seconds to import. If it fails or takes longer, the deploy fails and the previous release
keeps serving. The error is in the app's own logs, in the console or with `app2it logs -f`. Load large models and data on first use, not on import.

## Packages

app2it installs with [uv](https://docs.astral.sh/uv/), from the first of these it finds:

| File | What is installed |
| --- | --- |
| `uv.lock`, with `pyproject.toml` | Exactly the locked versions, without development groups. [Private indexes](private-packages.md#python) work too |
| `requirements.txt` | What it lists |
| `pyproject.toml` | Its `dependencies`, with a warning that versions aren't pinned |

`uv.lock` is best, because every build gets the same versions. For Poetry or Pipenv, export a `requirements.txt` and
commit it: `poetry export -o requirements.txt`, or `pipenv requirements > requirements.txt`.

- **Use packages with a prebuilt Linux arm64 version for Python 3.15.** The build has no C compiler and no git.
  FastAPI, Flask, Django, SQLAlchemy, psycopg, pandas, scikit-learn, OpenAI and Anthropic all work. For
  PostgreSQL use `psycopg[binary]`.
- **Don't name your own files after packages.** Your app and its packages share one folder, so the build stops if both
  have, say, `utils`.
- **`requires-python` must allow 3.15.** Otherwise the build stops.

`[build] command` runs after the install, with your packages available:

```toml
[build]
command = "python3 manage.py collectstatic --noinput"
```

For Django, serve those files with [WhiteNoise](https://whitenoise.readthedocs.io/).

## Database

Turn on the [project database](databases.md) and read `DATABASE_URL`. app2it also sets `PGSSLROOTCERT`, so psycopg
checks the database's certificate. The examples below ask for `verify-full`, which checks its host name too.

With SQLAlchemy, name the driver and keep the pool small:

```python
import os
from sqlalchemy import create_engine

url = os.environ["DATABASE_URL"].replace("postgres://", "postgresql+psycopg://", 1)
url = url.replace("sslmode=require", "sslmode=verify-full")
engine = create_engine(url, pool_size=2, max_overflow=1, pool_pre_ping=True)
```

With Django, add [`dj-database-url`](https://pypi.org/project/dj-database-url/) to your packages, and in `settings.py`:

```python
import dj_database_url

DATABASES = {"default": dj_database_url.config()}
if DATABASES["default"].get("OPTIONS", {}).get("sslmode") == "require":
    DATABASES["default"]["OPTIONS"]["sslmode"] = "verify-full"
```

The app runs as **two processes**, and more when it's busy. Each has its own memory and its own pool. Keep
anything that must be shared or kept, such as sessions and counters, in the database.

The build can't reach the database, so don't run migrations in `[build] command`. Use a
[deploy task](deploy-tasks.md).

## The signed-in user

[App sign-in](app-sign-in.md) protects a whole app with no code. To know who is signed in, copy
[`app2it_auth.py`](https://github.com/app2it/app2it/blob/main/sdk/python/app2it_auth.py) into your app and add
`cryptography` to its packages. See [Reading the user in your app](app-sign-in.md#python).

## Good to know

- Responses can stream, including server-sent events. A request lasts 30 seconds unless your platform team raised that.
- Print and `logging` output appears in `app2it logs -f`.
- [Scheduled jobs](jobs.md), previews and rollback work as they do for Node apps.
- The first request after a quiet spell starts the app again. In our tests that took about 1 to 4 seconds, longest with
  packages such as pandas and scikit-learn.
