# Appit sign-in

Appit sign-in puts your company's single sign-on in front of an app. When it's
on, visitors sign in before they reach the app, and only the people and teams
you grant get in. Your app receives the signed-in user with every request. It
is off for every project until a project owner turns it on.

It works on installations that use CloudFront routing and serve the control
plane at `api.<platform domain>`. These examples use `apps.example.com`.

## Turning it on

Project owners, owners of the project's organization and platform admins can
manage it. There is an API now; console and CLI screens come later. Use an API
token: `appit tokens create app-auth --expires 1h` prints one
([Configuration](configuration.md)).

```bash
API=https://api.apps.example.com
AUTH="Authorization: Bearer $APPIT_TOKEN"

# Who has access; whether it's on; whether this installation can enforce it.
curl -s -H "$AUTH" $API/api/projects/shop/app-auth

# Grant a user or a team (of the project's organization) a role. The role is
# yours to define (a lowercase letter, then up to 39 lowercase letters, digits,
# "_" or "-"); it reaches the app. Without one, the role is "user".
curl -s -H "$AUTH" -X POST $API/api/projects/shop/app-auth/grants -d '{"user":"ada@example.com","role":"admin"}'
curl -s -H "$AUTH" -X POST $API/api/projects/shop/app-auth/grants -d '{"team":"support"}'

# Turn it on (and later off).
curl -s -H "$AUTH" -X PUT $API/api/projects/shop/app-auth -d '{"enabled":true}'

# Remove a grant: name it the way you added it.
curl -s -H "$AUTH" -X DELETE $API/api/projects/shop/app-auth/grants -d '{"user":"ada@example.com","role":"admin"}'
```

Turning it on answers `409` when the installation can't enforce it. Turning it
off always works. Every change is recorded in the audit log.

## What changes for visitors

- **Signing in:** a page load without a valid sign-in goes to single sign-on
  and comes back to the same page. People already signed in to appit don't see
  a form. People without a grant see a page that says to ask the app's owner.
- **Background requests:** a `fetch` or API call whose sign-in has lapsed
  gets `401` with `{"error":"appit_auth_required"}` instead of a redirect.
  The browser helper below reloads the page to sign in again.
- **Signing out:** a `POST` to `/_appit/logout` from the app's own page (the
  browser helper's `logout()`) signs out of the app. Signing
  out of appit (in the console) ends access to every app within 15 minutes.
- **Revocation:** removing a grant, disabling a user and expired sessions take
  effect within 15 minutes.
- **Hosts:** the next host and branch previews need sign-in too, and
  [share links](previews.md) are refused while it's on.
- **Platform paths:** paths under `/_appit/` belong to the platform on every
  host. Your app never receives them.
- **Caching:** responses are never shared between users.

## Reading the user in your app

Your app receives the user in the `Appit-Identity` header, a token signed by
appit. **Never trust that header without verifying it.** The appit SDK for
Node verifies it for you. It has no dependencies and needs Node 24, the
runtime appit deploys.

The SDK isn't published to a registry yet. Copy it into your app:

```bash
npm --prefix <appit checkout>/sdk/node ci --ignore-scripts && npm --prefix <appit checkout>/sdk/node run build
cp -R <appit checkout>/sdk/node/dist vendor/appit-auth
```

Then:

```js
import { appitAuth } from './vendor/appit-auth/index.js';

const auth = appitAuth(); // configured by appit (see below)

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
| `unavailable` | The app couldn't fetch appit's signing keys | Answer 503; never treat it as a user |

The SDK refreshes appit's signing keys every 10 minutes, so a key appit
withdraws in an emergency stops working within that time.

`roles` lists the role names of every grant that matches the user, directly or
through a team. Project members who reach the app only through their project
role get `["user"]`.

appit sets three variables on every deployment, so the SDK needs no
configuration: `APPIT_PROJECT_ID`, `APPIT_ISSUER` and `APPIT_JWKS_URL`. Names
starting with `APPIT_` are reserved ([Configuration](configuration.md)).

### In the browser

```html
<script type="module">
  import { appitFetch, logout } from '/appit-auth-browser.js'; // serve vendor/appit-auth/browser.js here
  const response = await appitFetch('/api/orders'); // reloads once to sign in again after a lapse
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
  appit session lasts.
