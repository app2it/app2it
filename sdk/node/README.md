# app2it sign-in SDK for Node

Reads the signed-in app2it user in a Node app hosted on app2it, on hosts
protected by app2it sign-in. See [Sign-in for your app](../../docs/users/app-sign-in.md).

The SDK has no runtime dependencies and targets Node 24. It verifies the
ES256 `App2it-Identity` token that app2it's edge adds, using Node's built-in
`fetch` and `crypto`. It reads `APP2IT_ISSUER`, `APP2IT_PROJECT_ID` and
`APP2IT_JWKS_URL`, which app2it sets on every deployment.

## Server

```ts
import { app2itAuth } from "./vendor/app2it-auth/index.js";

const auth = app2itAuth();                      // reads the APP2IT_* variables
const result = await auth.verify(req.headers); // Node, Express, Fastify or fetch headers
if (result.status === "user") {
  console.log(result.user.id, result.user.email, result.user.name, result.user.roles);
}

app.use(auth.middleware()); // sets req.app2itUser; 401 without a user, 503 without keys
```

`verify` returns one of five results:

| Status | Meaning |
|---|---|
| `user` | A valid token; `result.user` has `id`, `email`, `name`, `roles` and `expiresAt`. |
| `anonymous` | No `App2it-Identity` header. |
| `invalid` | A bad signature, type, version, issuer, audience or host, an unknown key, or a repeated header. |
| `expired` | The token expired more than 60 seconds ago. |
| `unavailable` | No signing keys could be fetched. |

Only `user` means someone is signed in. An unverified token is never a user.

The middleware also lets a [scheduled job](../../docs/users/jobs.md) through, without a user, when app2it signed the
call for that path. It sets `req.app2itJob` to the job's name. Without the middleware, use
`verifyJob(req.headers, req.originalUrl)`, which returns the name or `undefined`.

Signing keys are fetched from `APP2IT_JWKS_URL` and refreshed every 10 minutes,
so a key app2it withdraws stops working within that time. An unknown key
triggers a refetch at most once a minute. A fetch gives up after 3 seconds.
A failed fetch, or one with no usable keys, keeps the keys already loaded.

## Browser

```ts
import { app2itFetch, logout } from "./vendor/app2it-auth/browser.js";

const response = await app2itFetch("/api/items"); // reloads the page once if sign-in has lapsed
logout();                                       // signs out of this app
```

## Use it in an app

Vendor it: `npm --prefix sdk/node run build`, then copy `sdk/node/dist/` into
your app (for example `vendor/app2it-auth/`). It isn't published to npm yet.

## Development

```sh
npm --prefix sdk/node ci --ignore-scripts --no-audit --no-fund
npm --prefix sdk/node test
```

The tests use `test/fixtures.json`, which `pkg/appauth` generates so the Go and
Node checks can't drift. Regenerate it with
`APP2IT_UPDATE_SDK_FIXTURE=1 go test ./pkg/appauth -run TestSDKFixture`.
