# Python apps

**Status:** approved December 28, 2026, with option A and uv. The AWS trial passed the same day. Built, and
accepted on the demo installation the same day.

## Goal

`git push app2it main` deploys a FastAPI, Flask or Django app the way it deploys a Node app: same address,
sign-in, database, logs, previews and rollback.

**Not goals in the first version**

- Streamlit and other tools that need WebSockets. Web Functions don't pass them through.
- A Python app and a Node frontend built together. Commit the built frontend, or use two projects.
- Python versions other than 3.15, and builds on disposable EC2 instances.
- Background workers such as Celery. Scheduled jobs already work, because they are HTTP requests.

## The main constraint: AWS's preview

Web Functions offer one Python runtime, `python3.15`, in **public preview**. AWS says preview runtimes have
no SLA or technical support, can still change, and "should not be used for production workloads". It has
given no date for general availability (checked December 28, 2026).

| Option | For | Against |
|---|---|---|
| **A. AWS's preview runtime, off until an administrator allows it (recommended)** | Least code. AWS runs the server and patches Python. Ready when the preview ends | Not for production until then |
| B. Bundle our own Python and start it from the supported Node runtime, as binaries work today | Supported by AWS now. Any Python version | We would patch Python in every app. Bigger bundles, a second process and probably slower cold starts |
| C. Wait | No work now | Builders keep hearing no. No date to plan for |

With A, a new installation setting, `configure.sh --preview-runtimes allow`, is off by default. When it's off, a Python app fails before its
build with a message naming the setting. When it's on, each deploy's log says the runtime is a preview. When
AWS makes Python generally available, the setting stops applying to it. B stays the fallback if that takes too
long.

## Detecting an app

1. `[run] type = "python"` in `app2it.toml` always wins.
2. Otherwise a project is Python when it has `requirements.txt`, `pyproject.toml` or `uv.lock`, and neither
   `package.json` nor `index.html`. **Existing projects therefore keep the type they have today.**

If `requires-python` rules out 3.15, the deploy fails and says so.

**Entry point.** AWS loads `module:callable`. app2it takes the first that applies:

1. `[run] entry = "api.main:app"`.
2. For Django, a `manage.py` and one `<package>/wsgi.py`: `<package>.wsgi:application`.
3. A top-level `app =` or `application =` in `main.py`, `app.py`, `asgi.py`, `wsgi.py` or `api.py`.

app2it reads the files as text and never runs app code to find this. An app built only by a factory function
needs a two-line `wsgi.py`; the error shows it. AWS tells ASGI and WSGI apart itself. Start commands such as
`uvicorn main:app` aren't needed and aren't read.

## Building

| Found | Install |
|---|---|
| `uv.lock` | Exactly the locked versions, without development groups |
| `requirements.txt` | As written, including hashes |
| `pyproject.toml` with dependencies | Resolved at build time, with a warning that versions aren't locked |
| Only `poetry.lock` or `Pipfile` | Fails, with the command that exports `requirements.txt` |

- **uv installs everything,** at a version pinned by checksum. AWS's build image has pip but not uv, so each
  build fetches uv from PyPI first.
- **Packages install into their own folder, then move to the bundle root,** where AWS expects them. If a package
  has the same name as one of the app's own files or folders, the build fails and names it. Folders that packages
  ship by mistake (`tests`, `docs`, `examples`) and scripts in `bin/` are left out.
- A project with a `src/` folder and a build system is installed too, so its own package can be imported.
- `[build] command` runs after the install with the packages importable, for example for Django's
  `collectstatic`.
- `.venv`, `venv` and `__pycache__` in the repository are left out of the bundle.
- Images are AWS's: `public.ecr.aws/lambda/python:3.15` for containers, and `python3.15` for CodeBuild. Neither
  needs new permissions.

## Running

- The release sets `AWS_LAMBDA_PYTHON_ENTRYPOINT`, and leaves out `NODE_ENV`, `NODE_EXTRA_CA_CERTS` and the
  Node entry. The runtime and entry are already stored with each deployment, so rollback and promote work.
- **Database:** `DATABASE_URL` and `PGSSLROOTCERT` stay the same. psycopg reads both. SQLAlchemy and Django are
  tested, and the guide shows a small connection pool, because each project has a connection limit.
- **A broken app** is caught as today: the release is warmed at its private `next` address, and the
  previous release goes back if the new one doesn't start.

## Sign-in

A Python version of the sign-in SDK: one file to copy into the app, with a `verify(headers)` that returns the
same five results as the Node one, plus middleware for FastAPI, Flask and Django. It needs the `cryptography`
package, because Python's standard library can't check ES256 signatures. It uses the same test fixtures as the Go and
Node versions, so the three can't drift apart.

Protecting a whole app needs no SDK. It works for Python with no code.

## Tried locally

In AWS's `python:3.15` image on arm64, December 28, 2026:

| Check | Result |
|---|---|
| FastAPI, Flask, Django, SQLAlchemy, psycopg, pandas, cryptography, OpenAI, Anthropic and boto3 together | All installed from prebuilt packages and imported |
| That set with pip | 58 s, 391 MB |
| That set with uv | 25 s, plus 8 s to fetch uv, 266 MB |
| `uv.lock`, and `pyproject.toml` alone | Both installed and imported |
| A package with the same name as an app folder | uv silently overwrote the app's folder; pip skipped the package. This is why clashes must fail |
| Import time on this laptop | FastAPI 0.5 s, pandas 1.4 s, OpenAI 1.1 s |

## Tried on AWS

Hand-made bundles on `python3.15` in us-east-1, December 28, 2026. Each is a few runs, not a benchmark.

| Check | Result |
|---|---|
| FastAPI with OpenAI, Anthropic, SQLAlchemy and psycopg | Works. Import 3.5 s, or 3.0 s with compiled files; first request 3.9 s |
| Flask with pandas, scikit-learn and matplotlib (354 MB) | Works. Import 5.9 s, first request 6.8 s |
| The same with compiled files (478 MB, 136 MB zipped) | Works. Import 2.0 s, first request 3.1 s |
| Django with a project database | Works. First request 1.2 s; migrations ran; TLS 1.3 with the certificate and host name verified |
| Warm requests | About 0.3 s from a laptop, most of it network |
| Streaming | First byte after 0.36 s of a 5 s response |
| ASGI startup events | Run |
| Worker processes | Two per environment, each importing the app, so in-memory state isn't shared |
| Wrong entry name | 502 in 2.8 s, with the traceback in the logs |
| Import longer than 10 s | 502 in 10.7 s |

What this changes in the design:

- **Builds compile the installed packages and the app** (`compileall`, hash-based and unchecked, so file times in the
  zip don't matter). It took 15 s for the two large sets and the Django app together, and the heaviest app started in
  under half the time.
- **The existing health check works as it is,** because a Python app that fails to start answers 502. Its message
  talks about `process.env.PORT`, so Python needs its own wording.
- **The guide says to keep state in the database,** because of the two processes, and to size the connection pool per
  process.

Still unknown: the maximum bundle size (478 MB works) and how many threads a WSGI app gets.

## Acceptance on an installation

December 28, 2026, on the demo with CodeBuild builds. Test projects were deleted afterwards.

| Check | Result |
|---|---|
| Setting off (the default) | Refused before the build, naming the setting |
| FastAPI from `uv.lock` | Built in 22 s. Streaming works |
| Flask with pandas and scikit-learn, from `requirements.txt` | Built in 40 s. Cold start 2.1 s |
| Django from `pyproject.toml`, with a database and `collectstatic` | Built in 24 s. Cold start 1.0 s. Migrations, static files, and TLS from both Django and SQLAlchemy |
| Three builds at once | All live in 97 s |
| Preview, new version, rollback | Work. The rollback took 16 s |
| App and package with the same name | Build stopped, naming `click`; the old release kept serving |
| Crash on import | 502 at the next host; live traffic didn't move; the traceback is in the runtime logs |
| Sign-in SDK | A missing identity is `anonymous`, a forged one `invalid`. A real signed-in user wasn't tested |
| Scheduled job | Not proven for Python. The app used app sign-in, so the edge answered 401 before the app. That isn't specific to Python: a job's call carries no sign-in |

`DATABASE_URL` has `sslmode=require`. With `PGSSLROOTCERT` that checks the certificate but not the host name, so the
guide's examples switch to `verify-full`.

## Order of work

1. **Trial on the demo:** done, see above. Typical apps start in time, so option A stands.
2. Detection, builds, release settings and the preview setting, with tests on containers and CodeBuild.
3. The sign-in SDK, guides, and the agent instructions builders copy.
4. **Acceptance on the demo:** the three apps with uv, `requirements.txt` and `pyproject.toml`; a protected app
   using the SDK; a preview, a rollback, a scheduled job; a name clash, a missing entry, an unsupported lockfile
   and a crash on import, each with a clear message.

All of it goes in one pull request.
