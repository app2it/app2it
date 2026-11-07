# App2it sign-in

App2it sign-in puts your company's single sign-on in front of an app. When it's
on, visitors sign in before they reach the app, and only the people and teams
you grant get in. Your app receives the signed-in user with every request. It
is off for every project until a project owner turns it on.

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

While an app is protected and has no grants, only project members can sign in.

### With the CLI

```bash
app2it protect                                      # status, and grants for owners
app2it protect grant --user ada@example.com --role admin
app2it protect grant --team support
app2it protect on
app2it protect revoke --user ada@example.com --role admin   # use the same role
app2it protect off                                  # asks first; --yes in scripts
```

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
app2it. **Never trust that header without verifying it.** The app2it SDK for
Node verifies it for you. It has no dependencies and needs Node 24, the
runtime app2it deploys.

The SDK isn't published to a registry yet. Copy it into your app:

```bash
npm --prefix <app2it checkout>/sdk/node ci --ignore-scripts && npm --prefix <app2it checkout>/sdk/node run build
cp -R <app2it checkout>/sdk/node/dist vendor/appit-auth
```

Then:

```js
import { app2itAuth } from './vendor/appit-auth/index.js';

const auth = app2itAuth(); // configured by app2it (see below)

const result = await auth.verify(req.headers);
if (result.status === 'user') {
  const { id, email, name, roles } = result.user; // id is stable; email is profile data
}

// Or, with Express (or any (req, res, next) server):
app.use(auth.middleware()); // req.appitUser, or 401 / 503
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

app2it sets three variables on every deployment, so the SDK needs no
configuration: `APP2IT_PROJECT_ID`, `APP2IT_ISSUER` and `APP2IT_JWKS_URL`. Names
starting with `APPIT_` are reserved ([Configuration](configuration.md)).

### In the browser

```html
<script type="module">
  import { app2itFetch, logout } from '/appit-auth-browser.js'; // serve vendor/appit-auth/browser.js here
  const response = await app2itFetch('/api/orders'); // reloads once to sign in again after a lapse
  document.querySelector('#sign-out').onclick = () => logout();
</script>
```

The `auth-demo` app in `appit-test-apps` shows all of this in about 40 lines.

## Limits

- The SDK is for Node. Other runtimes can verify the token with any JWT library
  that supports ES256. The rules are in
  [the design](../design/appit-managed-authentication.md#identity-token-version-1).
- Protection covers the whole app. There are no per-path rules or public
  paths.
- A token lives at most 15 minutes, and renewal is silent while the visitor's
  app2it session lasts.

## Operators: release acceptance

`scripts/ma5-live.sh` checks a live installation end to end with real single
sign-on. It confirms that:

- public and protected apps coexist;
- sign-in, refusal and sign-out work;
- removing a grant refuses the user at their next renewal;
- CloudFront never serves one user's cached response to another;
- one app's cookie doesn't open another app.

It runs from an operator's machine, never in CI, and it changes grants for the
test users only.

**One-time setup:**

1. **Okta:**
   - Create a group, for example `appit-e2e`, and assign it to the app2it
     **OIDC** application (the sign-in app, not a SCIM provisioning app).
   - Add three users to the group, for example `ma5-alice@…`, `ma5-bob@…`
     and `ma5-carol@…`. Choose **Activate now** and **I will set password**,
     and clear **User must change password on first login**. No inbox is
     needed.
   - Okta sets sign-on rules on the app, not the group. In the app's
     **Sign On** tab, open its sign-in policy and add a rule for the group
     that needs only **Password**, above any rule that asks for more. If the
     global session or authenticator enrollment policy still asks for a
     second factor or enrollment, add a rule for the group there too.
   - Check by hand: in a private window, open a protected app and sign in as
     one user. A password alone should reach app2it (before setup, it says
     there is no app2it account).
2. **Store their credentials** in Secrets Manager as `appit-<env>/ma5-live-users`:

   ```bash
   # users.json: {"alice":{"username":"…","password":"…","email":"…"},"bob":{…},"carol":{…}}
   aws secretsmanager create-secret --name example-dev/ma5-live-users --secret-string file://users.json
   rm users.json
   ```

   The passwords must be the ones set in Okta. A mismatch shows as Okta's
   "Unable to sign in" in the failed test's screenshot.

3. **Run setup.** Sign in to the CLI as a platform admin (`app2it login`), then
   run `scripts/ma5-live.sh setup`. It does three things, and repeating it
   changes nothing:
   - creates the three app2it accounts, and revokes the first API token each
     account is given;
   - deploys `auth-demo-2` from the reference app;
   - protects `auth-demo-2`.

   The reference app at `appit-test-apps/auth-demo` must include its `/cached`
   route and be deployed to `auth-demo`. Creating `auth-demo-2` needs a free
   project slot for the operator; if you're at your limit, raise only your own
   with `app2it org quota <org> --member <you> --projects <n>` (a platform
   admin may first need `--ceiling user_projects=<n>`).

**A run:**

```bash
scripts/ma5-live.sh --dry-run   # shows the grants and command; touches nothing
scripts/ma5-live.sh             # grants the test users, runs the suite, restores the grants
```

- **Preflight first.** API checks run before any browser opens:
  - signing keys;
  - unknown sign-in paths return 404;
  - the load balancer refuses requests that bypass CloudFront;
  - anonymous visitors to public and protected apps get the right answer.

  If preflight fails, no browser test runs, and the failing check names the
  broken layer.
- **Grants are always restored**, even after a failure or Ctrl-C. If a revoke
  fails, the script prints the grant to remove by hand and exits non-zero.
  "Restored" means removed: if a test user already had one of these grants
  before the run, the run removes it too.
- **The report** is written to `output/playwright-live/report`. Traces are off,
  because they would record the test users' passwords.
- **Credentials stay private.** They are read once from Secrets Manager, passed
  only to the test runner, and never printed or written to disk.
