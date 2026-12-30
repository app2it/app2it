---
title: App sign-in
description: Put single sign-on in front of an app, grant access, and read the signed-in user.
sidebar:
  order: 5
---

App sign-in puts your company's single sign-on in front of an app. When it's
on, visitors sign in before they reach the app, and only the people and teams
you grant get in. Your app receives the signed-in user with every request.

**It's on for every new project** if your installation has single sign-on, and
only the project's owner can open the app until it's shared. Older
projects keep the setting they had.

It works on installations that use CloudFront routing and serve the control
plane at `api.<platform domain>`. These examples use `apps.example.com`.

## Turning it on

Project owners, owners of the project's organization and platform admins can
turn sign-in on and off and choose who gets in. Every project member can see
whether an app is protected. A **Protected** or **Public** badge appears next
to the project's name in the console, and `app2it protect` prints the status.

### In the console

Open the project and go to **Access**. The **App sign-in** card controls who
may use the deployed app. It sits beside **Console access**, which controls
who may manage the project.

- **Protect** turns sign-in on.
- **Make public** turns it off. It asks you to confirm first, because anyone
  with the link can then use the app. Grants are kept for the next time you
  protect the app.
- **Grant** adds a team of the project's organization, or a user by email.
  Each grant has a role, `user` by default. The role is yours to define: a
  lowercase letter, then up to 39 lowercase letters, digits, `_` or `-`. It
  reaches the app. **Remove** deletes a grant.

While an app is protected and has no grants, only its owner and the teams with
access to the project can open it. Platform admins and organization owners can
manage the project, but must give themselves a grant to open the app.

### With the CLI

```bash
app2it protect                                      # status, and grants for owners
app2it protect grant --user ada@example.com --role admin
app2it protect grant --team support
app2it protect on
app2it protect revoke --user ada@example.com --role admin   # use the same role
app2it protect off                                  # asks first; --yes in scripts
```

**Making an app public:** `app2it protect off` lets anyone with the link in.
Your installation may require sign-in on every app. Then add a reason, such as
`app2it protect off --reason "public status page"`:

- It asks the platform admins. The app stays private until one approves, and
  `app2it protect` shows that it's waiting. `app2it protect on` withdraws it.
- If you are a platform admin, the app becomes public at once.

Turning sign-in on or off can take about a minute to reach every visitor. After
`app2it protect on`, wait that long before you treat an app that was public as
private. A new app is private from its first deploy, if your installation uses
single sign-on. Without it, app2it can't ask visitors to sign in, so every app is public.

Each command acts on the current project: `--project`, `$APP2IT_PROJECT` or
the `app2it` Git remote.

Turning sign-in on fails with an explanation when the installation can't
enforce it. Turning it off always works. Every change is recorded in the audit
log.

### API (for automation)

Use an API token: `app2it tokens create app-auth --expires 1h` prints one
([Configuration](configuration.md)).

```bash
API=https://api.apps.example.com
AUTH="Authorization: Bearer $APP2IT_TOKEN"

# Who has access; whether it's on; whether this installation can enforce it.
# Each grant includes a readable "name": the team's slug or the user's email.
curl -s -H "$AUTH" $API/api/projects/shop/app-auth

# Grant a user or a team a role (default "user").
curl -s -H "$AUTH" -X POST $API/api/projects/shop/app-auth/grants -d '{"user":"ada@example.com","role":"admin"}'
curl -s -H "$AUTH" -X POST $API/api/projects/shop/app-auth/grants -d '{"team":"support"}'

# Turn it on (and later off).
curl -s -H "$AUTH" -X PUT $API/api/projects/shop/app-auth -d '{"enabled":true}'

# Remove a grant: name it the way you added it.
curl -s -H "$AUTH" -X DELETE $API/api/projects/shop/app-auth/grants -d '{"user":"ada@example.com","role":"admin"}'
```

Turning it on answers `409` when the installation can't enforce it. Project
responses (`GET /api/projects` and `GET /api/projects/<slug>`) include
`app_protected` for every member.

## What changes for visitors

- **Signing in:** a page load without a valid sign-in goes to single sign-on
  and comes back to the same page. People already signed in to app2it don't see
  a form. People without a grant see a page that says to ask the app's owner.
- **Background requests:** a `fetch` or API call whose sign-in has lapsed
  gets `401` with `{"error":"app2it_auth_required"}` instead of a redirect.
  The browser helper below reloads the page to sign in again.
- **Signing out:** a `POST` to `/_app2it/logout` from the app's own page (the
  browser helper's `logout()`) signs out of the app. Signing
  out of app2it (in the console) ends access to every app within 15 minutes.
- **Revocation:** removing a grant, disabling a user and expired sessions take
  effect within 15 minutes.
- **Hosts:** the next host and branch previews need sign-in too, and
  [share links](previews.md) are refused while it's on.
- **Platform paths:** paths under `/_app2it/` belong to the platform on every
  host. Your app never receives them.
- **Caching:** responses are never shared between users.

## Reading the user in your app

Your app receives the user in the `App2it-Identity` header, a token signed by
app2it. **Never trust that header without verifying it.** The app2it SDK
verifies it for you, in Node (below) and in [Python](#python).

The Node SDK has no dependencies and works on Node 24 and 26, the versions
app2it runs. It isn't published to a registry yet. Copy it into your app:

```bash
npm --prefix <app2it checkout>/sdk/node ci --ignore-scripts && npm --prefix <app2it checkout>/sdk/node run build
cp -R <app2it checkout>/sdk/node/dist vendor/app2it-auth
```

Then:

```js
import { app2itAuth } from './vendor/app2it-auth/index.js';

const auth = app2itAuth(); // configured by app2it (see below)

const result = await auth.verify(req.headers);
if (result.status === 'user') {
  const { id, email, name, roles } = result.user; // id is stable; email is profile data
}

// Or, with Express (or any (req, res, next) server):
app.use(auth.middleware()); // req.app2itUser, or 401 / 503
```

`verify` returns one of five results:

| `status` | Meaning | What to do |
| --- | --- | --- |
| `user` | A valid sign-in for this app and host | Use `result.user` |
| `anonymous` | No identity: the app isn't protected, or the request didn't come through the edge | Treat as signed out |
| `invalid` | A token for another app or host, an altered token, or a forged header | Treat as signed out |
| `expired` | The token has expired | Treat as signed out; the next page load renews it |
| `unavailable` | The app couldn't fetch app2it's signing keys | Answer 503; never treat it as a user |

The SDK refreshes app2it's signing keys every 10 minutes, so a key app2it
withdraws in an emergency stops working within that time.

`roles` lists the role names of every grant that matches the user, directly or
through a team. Project members who reach the app only through their project
role get `["user"]`.

[Scheduled jobs](jobs.md#apps-that-use-app-sign-in) have no user. The middleware lets them through only when app2it
signed the call.

app2it sets three variables on every deployment, so the SDK needs no
configuration: `APP2IT_PROJECT_ID`, `APP2IT_ISSUER` and `APP2IT_JWKS_URL`. Names
starting with `APP2IT_` are reserved ([Configuration](configuration.md)).

### Python

Copy [`sdk/python/app2it_auth.py`](https://github.com/app2it/app2it/blob/main/sdk/python/app2it_auth.py) into your app,
and add `cryptography` to its packages. `verify` returns the same five results.

```python
from app2it_auth import App2itAuth, ASGIMiddleware, WSGIMiddleware

# FastAPI and Starlette: request.state.app2it_user, or 401 / 503
app.add_middleware(ASGIMiddleware)

# Flask: request.environ["app2it.user"], or 401 / 503
app.wsgi_app = WSGIMiddleware(app.wsgi_app)

# Django, in wsgi.py: request.environ["app2it.user"], or 401 / 503
application = WSGIMiddleware(get_wsgi_application())

# Or check one request yourself. Create App2itAuth once: it keeps the signing keys.
auth = App2itAuth()
result = auth.verify(request.headers)
if result.status == "user":
    print(result.user.id, result.user.email, result.user.name, result.user.roles)
```

`verify` may fetch the signing keys. In async code, call it with `await asyncio.to_thread(auth.verify, request.headers)`.

### In the browser

```html
<script type="module">
  import { app2itFetch, logout } from '/app2it-auth-browser.js'; // serve vendor/app2it-auth/browser.js here
  const response = await app2itFetch('/api/orders'); // reloads once to sign in again after a lapse
  document.querySelector('#sign-out').onclick = () => logout();
</script>
```


## Limits

- The SDK is for Node and Python. Other languages can verify the token with any JWT library
  that supports ES256: check the signature against the platform's published keys, the issuer, the audience for your project, and the expiry.
- Protection covers the whole app. There are no per-path rules or public
  paths.
- A token lives at most 15 minutes, and renewal is silent while the visitor's
  app2it session lasts.

## Checking a live installation

Operators can check app sign-in end to end with real single sign-on using `scripts/ma5-live.sh`. It confirms that public and protected apps coexist, that sign-in, refusal and sign-out work, that removing a grant takes effect, and that one user's cached response is never served to another. It runs from an operator's machine, never in CI, and changes grants only for its test users.
