# app2it-managed authentication

Status (October 22 PDT / October 23 UTC, 2026): **MA1–MA3 implemented; MA3
rolled out on the dev installation** (PRs #21, #23 and #30). This is opt-in.
The platform supplies app-scoped sessions, ES256 identities, protected edge
routing, owner APIs, Node SDK and browser helpers. Owners manage
protection in the console and with `app2it protect` (MA4, merged and released
to the dev installation on November 2, 2026). MA5 release acceptance passed on
the dev installation on November 3, 2026. No general-availability version or delivery date is assigned.

### MA3 dev rollout evidence

The previous session installed control-plane release `863c2228…` and the user
applied the reviewed Terraform plan (1 add, 3 changes, 0 destroys). This session
verified that rollout, deployed auth-demo, enabled protection and granted the
explicit app role `admin` to developer@apps.example.com and the original CLI account.
Full identifiers and inherited versus fresh evidence are in
[the session handoff](../handoffs/2026-10-22-managed-auth-live-acceptance.md).

Initial deployment: HTTP 200 in 461 ms. Protected redeployment passed its signed
private-next probe (200 in 484 ms) and live check (200 in 860 ms). Protection
propagated by 03:23:00Z after briefly serving the public demo; policy PUT success
alone does not establish that edge propagation has finished.

Real sign-in exposed a CloudFront instruction-limit failure in the manual JWT
decoder. A native-decoder fix passed isolated and LIVE AWS runtime checks, and
an approved Terraform apply changed only the route function (0 added, 1 changed,
0 destroyed). Published source matches the tested fix. See
[runtime failure and fix evidence](../research/cloudfront-auth-instruction-limit.md).
No new control-plane release was needed.

Automated post-fix checks: health and four public apps 200; anonymous and forged
identity 401; navigation/start 302; existing private next 401. Earlier fresh
checks confirmed JWKS 200 with one ES256 key, internal endpoints 404 and a forged
forwarded host at the control-plane origin refused with 403. The previous
session's explicit direct-ALB check returned 403. `make test` and `make build`
passed, with only the two opt-in real-AWS tests skipped.

User-reported real-Okta browser checks pass: viewer signed in and was denied app
access; after the hotfix, sign-in worked following app sign-out; the Admin page
and background `/api/me` action both worked. Exact rendered identity JSON was
not separately reported. These results do not imply the full future MA5 matrix
has been rerun or that a fresh automated real-provider browser suite ran here.

## Purpose and approved direction

A hosted application can recognize the same user who signs into the app2it
console, using authentication managed by app2it. The user approved the name
**app2it-managed authentication** and explicitly required it to be **opt-in only**.

App2it owns the sessions, application-access decisions and tokens supplied to
hosted applications. Okta is an upstream sign-in provider; hosted applications
trust app2it and do not integrate with Okta or receive its tokens or credentials.
The same approach should work with another configured upstream OIDC provider.

Existing sites keep their current behavior unless an authorized operator
explicitly enables this feature for that project. Enabling it must not happen
as a side effect of SSO configuration, SCIM provisioning, an upgrade or deployment.

## User journey

1. A person opens a protected hosted app, such as Lantern.
2. The app2it authentication integration directs them through app2it's sign-in
   flow. A valid existing app2it session, or an upstream SSO session accepted
   by the configured provider policy, may avoid another password prompt.
3. App2it checks the person's current app2it account and access to this application.
4. App2it establishes a separate application-specific session and supplies a
   signed identity token scoped to that application.
5. The Lambda application verifies the app2it-issued identity and receives a
   stable app2it user ID, name, email and explicitly approved application roles.

An illustrative developer API is:

```ts
const user = await app2it.auth.currentUser(request);
// { id, email, name, roles }
```

This is an API sketch, not an existing package, endpoint or promised signature.
The implementation must make the difference between anonymous, forbidden,
expired-session and temporarily unavailable authentication clear to developers.

## Current platform behavior

Project roles authorize console, API, Git and deployment actions. Hosted sites
remain public unless protection is explicitly enabled. Protected projects use
app2it sign-in on live, next and preview hosts; explicit app grants carry app
roles, while management access also grants the default app role. Unprotected
private previews and releases awaiting promotion continue to use signed links.

See [organizations and roles](organizations.md), [SSO](sso.md),
[console sessions](v4-foundation.md), [routing](phase6-routing.md) and
[private previews](previews.md). Managed authentication extends these boundaries;
it must not describe existing project-management roles as an already implemented
site-access policy.

## Intended scope

- A per-project opt-in setting, available through API, CLI and console, with an
  explicit indication of whether a site is public or protected.
- App2it-controlled application-access policy using app2it identities and grants.
  SCIM may update app2it's records; authorization is evaluated by app2it.
- Application-specific sessions and signed tokens, with verification support
  for hosted applications and a documented way to obtain the current user.
- Auditing of policy changes, sign-in outcomes, access refusals and revocations,
  with secrets excluded from audit records and logs.
- Logout, idle/absolute expiry, account disabling, membership/access removal,
  signing-key rotation and recovery behavior defined before release.
- Automated lifecycle, isolation and browser tests, plus an authorized rollout
  of a disposable protected reference app.

This does not schedule customer sign-up, passwords, social login, custom domains,
arbitrary third-party OAuth clients or authorization to call unrelated external
APIs on the user's behalf. Existing applications may keep their own auth.

## Security and isolation requirements for the design

- The console's session cookie and CLI/API bearer credentials stay private to
  app2it's control plane. Each app has its own host-scoped session; do not share
  a parent-domain cookie across tenant apps.
- Identity tokens are issued and signed by app2it. Apps validate the signature,
  issuer, exact application audience, expiry and the required claims. A token
  issued for Lantern must not authenticate a request to another project or
  installation. Email is profile data; the stable subject is the app2it user ID.
- Do not forward raw Okta tokens or expose provider client secrets to hosted apps.
  Minimize claims and expose only the roles relevant to the receiving app.
- Choose a redirect and exchange protocol that binds the transaction to the
  requesting app/session, rejects replay and open redirects, and keeps reusable
  tokens out of URLs, browser history and logs. Specify CSRF protection.
- Authentication must be enforced on all intended protected routes. Define the
  trust boundary between CloudFront, an authentication component and app
  middleware; prevent origin bypass and forged identity headers. The current
  preview-link edge function is not an implemented managed-auth gateway.
- Prevent CDN or application caches from serving one user's identity or private
  response to another. Handle protected static sites explicitly if supported.
- Reject new grants for disabled accounts and users lacking access. Define and
  test the maximum time before existing sessions/tokens stop working after
  revocation. A short-lived signed token alone does not guarantee immediate
  revocation. Choose online validation, bounded caching or another documented
  mechanism according to that requirement.
- Protected requests fail closed during authentication failures. Public projects
  retain their normal routing. Define how preview-link protection composes with
  managed authentication so a preview link cannot silently bypass a site's
  user-access policy.

## Delivery milestones

| Milestone | Deliverable | Acceptance gate |
|---|---|---|
| MA1: contracts and threat model | Choose app-access policy, sessions, revocation bounds, token/exchange protocol and gateway/middleware placement; document trust boundaries. | Reviewed design and test matrix covering forgery, replay, cross-app access, disabling and upstream outages. |
| MA2: app2it identity service | Implement app sessions, token issuance and verification keys, access evaluation, logout/revocation and audit events. | Backend tests prove app2it is authoritative, with explicit lifetimes, key rotation and isolation. **Implemented (backend tests).** |
| MA3: hosted-app integration | Integrate protected routing and the first supported SDK/middleware with current-user access. | A reference Lambda app recognizes the correct app2it user; direct-origin and spoofed-header attempts fail. |
| MA4: project controls | API/CLI/console opt-in and access management, clear public/protected status and operator docs. | Authorized users can enable/disable the feature; existing projects stay unchanged by upgrade. **Implemented (PRs #36, #37, #39); released to the dev installation November 2, 2026.** |
| MA5: release acceptance | Automated browser and real-provider regression coverage, package/operator checks and a reviewed dev rollout. | Public and protected apps coexist; login, denial, logout, revocation, caching and cross-app isolation tests pass. **Passed on the dev installation November 3, 2026** (release `9be83e74…`; `scripts/ma5-live.sh` against real Okta: `11 passed (1.0m)`; reviewed by the user). |

**MA4 operator notes.** Every member sees a project's protection: in the
console's Public/Protected badge, in `app2it protect`, and as `app_protected` on
`GET /api/projects` (an admin with `?all=1` sees every project). Owners change
it in the console's Access tab or with `app2it protect on|off|grant|revoke`.
The upgrade gate (existing projects stay public) is covered by
`TestProjectsShowAppProtection` (pkg/api) and `TestPublishFollowsProtection`
(pkg/router/protection_test.go). MA4 merged in PRs #36, #37 and #39; it reaches an installation
with the next control-plane release.

These are planning milestones, not implementation authorization or a version
commitment. MA1's design is below; write task-level implementation plans
after the user approves it and the prerequisite prototype succeeds.

## Decisions

The user chose these on October 22, 2026, while designing MA1. They answer the
six questions this brief left open.

1. **Who may visit:** explicit per-project **app-access grants** to teams
   (including SCIM-linked teams) or individual users. They are separate from
   management roles. Anyone with a management role (viewer and up) may also
   visit. People who only use the app get no console project access.
2. **Application roles:** each grant carries an app-defined role name (default
   `user`). The token lists the distinct role names of all grants that match
   the user; when access comes only from a management role, it lists `user`. The app decides what each role means.
3. **Revocation bound:** an already-open app stops serving a user **within
   15 minutes** of disabling, deletion, grant or membership removal, app2it
   logout or root-session expiry.
4. **Session lifetimes:** app sessions ride on the app2it browser session (the
   console's: 1 hour idle, 24 hours maximum, operator-configurable).
   Using an app is activity for the idle timer. There are no per-app lifetime
   settings.
5. **Administration:** the project owner, organization owners and platform
   administrators turn protection on or off and manage grants, matching who
   manages project access today. Every change is audited.
6. **Scope of the first version:** on a protected project, preview and next
   hosts also require sign-in and app access; share links are not used there.
   Browsers only: scripts, mobile apps and server-to-server callers get 401.
7. **Architecture:** the edge gate with an app2it-signed identity token
   (option A below), with `/_app2it/*` on app hosts served by the control
   plane.

## MA1 design: contracts and threat model

### Approaches considered

- **A. Edge gate and signed identity token (chosen).** The existing CloudFront
  viewer-request function enforces protection; the control plane issues tokens.
  Protection needs no app changes; reading the identity is optional.
- **B. SDK or middleware only.** Rejected: enforcement would depend on every
  app protecting every route correctly.
- **C. Lambda@Edge gateway with online checks.** Rejected: latency and cost on
  every request, multi-region deployment, and an outage dependency on every
  request. That is more than a 15-minute bound needs. A Lambda@Edge limited
  to `/_app2it/*` remains the fallback if the prototype below fails.

### Components

1. **Protection setting and grants** (control plane). A project has
   `protected` (off by default) and a list of app-access grants:
   team or user → role name. Only the administrators in decision 5 change them.
2. **Route marking.** When protection is on, the route-store values for the
   project's live, next and preview hosts carry a protection marker, as `p:`
   marks private hosts today. Turning protection off removes the marker. The
   value also carries the project ID, so the edge knows the audience.
3. **Edge function** (the existing viewer-request function), new branch for
   marked hosts. It checks the session cookie, redirects browsers to sign in,
   answers other requests 401, removes app2it cookies and incoming identity
   headers, forwards the identity token, and sends `/_app2it/*` to the control
   plane. Unmarked hosts keep today's exact code path.
4. **Control-plane endpoints.** `/_app2it/start`, `/_app2it/callback` and
   `/_app2it/logout` on app hosts (reached through the edge),
   `/auth/app/authorize` on the API host, and the JWKS at
   `/.well-known/app2it/jwks.json`. These live in their own package with their own
   tables and keys, so the identity service could later be split out
   without changing the token contract.
5. **SDK** (optional for apps). Verifies the token and returns the current
   user. Any standard JWT library can do the same against the JWKS.

### Trust boundaries

| Party | Trusted with | Never holds |
|---|---|---|
| Browser | Nothing | Usable credentials for other hosts |
| Edge | Gating; the HMAC seal key (in the route store) | The token-signing key; user data beyond the token |
| Control plane | Issuing tokens; evaluating access; the ES256 private key | Okta passwords |
| App (tenant code) | Its own users' identity for its own host | app2it cookies, codes, state, keys, Okta tokens |
| Okta (or another OIDC provider) | Upstream sign-in only | Anything hosted apps receive |

The app depends only on a versioned token format and the JWKS URL. Requests
never wait on the control plane. Sign-in and renewal do, so control-plane
availability is part of protected-app availability; people already signed in
keep working for up to 15 minutes during an outage. Control-plane HA remains
in the enterprise backlog.

### Identity token (version 1)

An ES256 JWT. Header: `alg: ES256`, `kid`, `typ: app2it-id+jwt`.

| Claim | Value |
|---|---|
| `iss` | `https://api.<platform domain>` |
| `aud` | `app2it:project:<project ID>` |
| `host` | The exact hostname it was issued for (live, next or a preview) |
| `sub` | The app2it user ID (stable; email is profile data only) |
| `email`, `name` | Profile data |
| `roles` | The distinct role names of every grant that matches the user (directly or through a team); `["user"]` when access comes only from a management role |
| `iat`, `exp` | At most 15 minutes apart, never past the root session's absolute expiry |
| `jti`, `sid` | Token ID; the app2it session it rides on |
| `v` | `1` |

No Okta claims and nothing about other projects. Verifiers check the signature,
`iss`, `aud`, `exp` (60 seconds of clock skew) and `v`; the SDK also checks
`host` against the request. The SDK fetches and caches the JWKS, refreshes it
every 10 minutes, and refetches on an unknown `kid` at most once a minute. Deploy-time keys are only an optional
warm start, not part of the contract.

**Signing-key rotation:** a new key is published at least 24 hours before it
signs anything; an old key stays published until 15 minutes after its last use.

### Session cookie

`__Host-app2it-auth=<jwt>.<seal>` with
`seal = base64url(HMAC-SHA256(sealKey, "v1|" + host + "|" + jwt))`, set with
`Secure; HttpOnly; SameSite=Lax; Path=/` and expiring with the token. One
cookie per host, never on a parent domain. The seal key is 32 random bytes in
the route store, separate from the preview-link key. The current and previous
seal keys are accepted during a rotation. The edge checks the seal, `exp` and
`host` (CloudFront Functions can compute HMACs but not verify ECDSA).

### Sign-in flow

1. **Edge:** with no valid cookie, a page navigation (`GET` with
   `Sec-Fetch-Mode: navigate`, or `Accept` including `text/html` when that
   header is absent) gets `302 /_app2it/start?next=<path>`. Any other request
   gets `401` with `{"error":"app2it_auth_required"}`.
2. **`/_app2it/start`** (control plane, app host): validates `next`, stores a
   transaction (host, `next`, SHA-256 of a random state value, 10-minute
   expiry), sets `__Host-app2it-state` (same attributes, 10 minutes) and
   redirects to `https://api.<domain>/auth/app/authorize?txn=<id>`.
3. **`/auth/app/authorize`** (API host): requires the app2it browser session;
   without one it runs the existing SSO sign-in and returns. It checks that
   the user is active and has app access. Without access it shows a refusal
   page that names the app and says to ask its owner, with no details of who
   does have access. Otherwise it binds the transaction to the user and
   session and issues a code (32 random bytes, single use, 60 seconds, stored
   hashed), then redirects to `https://<host>/_app2it/callback?code=<code>`.
4. **`/_app2it/callback`** (control plane, app host): consumes the code
   atomically, checks the state cookie against the transaction's hash and the
   host against the transaction, re-checks access, mints the token and seal,
   sets `__Host-app2it-auth`, clears the state cookie and redirects to `next`.

Only the transaction ID and the one-time code ever appear in a URL.

### Requests, renewal and logout

- **Forwarding:** the edge removes all `__Host-app2it-*` cookies and any incoming
  `App2it-Identity` header, then sets `App2it-Identity: <jwt>`.
- **Edge-to-control-plane trust:** for `/_app2it/*`, the edge adds
  `X-App2it-Edge: <unix time>.<HMAC(sealKey, host + "|" + time)>`. The control
  plane refuses `/_app2it/*` without a valid value less than 60 seconds old, so
  a direct call to its load balancer cannot claim an app host.
- **Renewal:** on a page navigation with less than 5 minutes left, the edge
  restarts the flow; with a live root session it is silent. Background requests
  never redirect; the SDK's browser helper treats `app2it_auth_required` as
  "reload to renew".
- **Logout:** `POST /_app2it/logout` (Origin must equal the host) clears that
  host's cookie and offers to sign out of app2it too. Signing out of app2it ends
  every app at its next renewal, within 15 minutes.
- **Redirect safety:** `next` must be a path starting with `/` and not with `//` or
  `/\`. `authorize` redirects only to protected hosts of this installation.
- **Caching:** app2it doesn't cache protected hosts, and `App2it-Identity` is
  part of the cache key. The app cache policy allows up to one second of
  app-requested caching, and the edge removes the sign-in cookie before the
  cache key is computed, so without the header one user's response could be
  served to another.
- **Platform paths:** every `/_app2it/` path other than the three sign-in paths
  and the preview-link path answers 404 on every host; the namespace belongs to
  the platform. The preview-link path works only on private hosts.

### Revocation and lifecycle

| Event | Effect on an already-open app |
|---|---|
| User disabled or deleted (including SCIM), grant or membership removed, app2it logout, root session expired | Within 15 minutes, at the next renewal |
| App logout | Immediate on that host |
| Protection turned on | Within seconds; visitors must sign in |
| Protection turned off | Within seconds; requests are public and carry no identity |
| Project deleted | Within seconds; the host returns 404 |
| Seal key rotated (emergency) | Rotate twice: the first rotation keeps the old key as previous (for a normal rollover); a second rotation drops it, which ends every app session in the installation at once. Users with a live root session re-sign-in silently |
| Signing key compromised (emergency) | Rotate both keys and remove the old key from the JWKS; apps reject old tokens within 10 minutes, at their next key refresh |

There is no immediate per-user kill switch; the 15-minute bound is the contract.

### Failure behavior

Protected hosts fail closed; public hosts are unaffected.

- **Control plane down:** existing cookies work until they expire; `/_app2it/*`
  shows "Sign-in is temporarily unavailable" instead of a CloudFront 502.
- **Upstream provider down:** users with a live app2it session are unaffected;
  new sign-ins fail.
- **Seal key missing at the edge:** protected hosts answer 503.
- **SDK results:** `user`, `anonymous` (no identity header), `invalid` (bad signature,
  audience or host), `expired`, and `unavailable` (no keys and the JWKS fetch
  failed). It never treats an unverified token as a user.

### Previews and next

On a protected project, preview and next hosts use the same sign-in, and
minting a share link is refused. Existing share links stop working when
protection is turned on. The deployer's warm-up probe keeps its own
short-lived internal token.

### Audit

Recorded: protection turned on or off; grant added or removed (with role);
the first sign-in per root session per host; every refusal; app logout; key
rotations. A 15-minute renewal is a log metric, not an audit event. Tokens,
codes, state values and keys never appear in audit records or logs.

### Performance

The edge adds an HMAC and a small JSON decode per protected request
(microseconds) and one route-store read for the seal key. Requests never call
the control plane. Sign-in and renewal add two or three redirects, a few hundred
milliseconds, at most once per user every 15 minutes; 100 active users mean about
7 renewals a minute. SDK verification is under a millisecond, plus one JWKS
fetch per cold start.

### Threat model

| # | Threat | Mitigation |
|---|---|---|
| T1 | Forged `App2it-Identity` header | Edge removes and overwrites it; SDK verifies the signature |
| T2 | Direct request to the Lambda | Function URLs accept only CloudFront (OAC), and the control plane's role for [scheduled jobs](long-jobs.md), which carry no identity |
| T3 | Direct request to the control plane's `/_app2it/*` with a forged host | `X-App2it-Edge` HMAC, 60 seconds |
| T4 | Cookie or token replayed on another app or installation | Seal binds the host; `aud`, `host`, `iss` checks; host-only cookie |
| T5 | Forged or altered cookie | Edge checks the seal; SDK checks the ES256 signature |
| T6 | Code replay or theft | Single use, 60 seconds, stored hashed, bound to host, transaction and state |
| T7 | Login CSRF | State cookie must match the transaction at the callback |
| T8 | Open redirect | Relative `next` only; redirects only to this installation's protected hosts |
| T9 | Access after revocation | Re-checked at every renewal; 15-minute bound; seal-key rotation |
| T10 | Cache serving one user's response to another | `App2it-Identity` in the cache key; gate responses are `no-store` |
| T11 | Tenant code stealing app2it credentials | The app never sees app2it cookies, codes, keys or Okta tokens |
| T12 | Share link bypassing protection | Share links are refused on protected projects |
| T13 | A failure leaves the app open | Fail closed (503, error page) |
| T14 | Logout CSRF | `POST` only with an exact Origin check |
| T15 | Secrets in logs or audit | Redaction, and tests that search the outputs |
| T16 | Silent enabling by an upgrade or SSO setup | Off by default; only an explicit audited call turns it on; upgrade test |

### Test matrix

| Layer | Covers |
|---|---|
| Go unit tests | Token minting and verification, seal, `next` validation, code single use and expiry, key rotation overlap |
| Store conformance (memory and Postgres) | Grants, transactions, codes (atomic consume), the protection flag, audit |
| API handlers | Who may change protection and grants; refusal for disabled users and missing access; `X-App2it-Edge` required |
| Edge function (Node unit tests against the deployed source) | T1, T4, T5, T12, T13, renewal timing, cookie removal, 401 for background requests |
| SDK | Each result type, unknown-`kid` refetch, clock skew, wrong audience or host |
| Browser end-to-end (`scripts/ma3b-e2e.sh`: local Keycloak, the real edge function in a harness, public and protected fixture apps) | Sign-in, silent renewal, refusal, app logout, app2it logout within the bound, disabled user, cross-app cookie rejection, open-redirect and replay attempts |
| Live dev acceptance (needs the user's approval) | A disposable protected reference app beside public apps; direct-origin and forged-header attempts; real Okta sign-in |

### Prerequisite before MA3: routing probe (passed October 22, 2026)

MA2 does not depend on edge routing, so it was built first; this check gated
MA3. The question was whether `/_app2it/*` on an app host can reach the control
plane's load balancer, and whether a `Set-Cookie` in that response lands on
the app host. The routing checkpoint had found that only changing the origin's
domain name worked in the live setup, so neither was assumed.

**Method (user-approved, on `the dev installation`, removed afterwards).** Instead of
switching origins inside the route function, the probe used ordinary
CloudFront configuration:
- a second origin, `api.apps.example.com`, with HTTPS only and no origin access control;
- a `/_app2it/probe*` cache behavior using the existing cache and
  origin-request policies;
- a small viewer-request function on that behavior that overwrote
  `X-Forwarded-Host` and a test edge header.

A temporary load-balancer rule sent `/_app2it/probe*` to a Lambda that echoed
the headers it received and set a `__Host-` cookie. The default behavior and
the route function were unchanged.

**Results.**
- GET and POST to `https://lantern.apps.example.com/_app2it/probe` reached the load
  balancer.
- Forged `X-Forwarded-Host` and edge headers arrived as the edge's own values.
- Viewer cookies and the query string were forwarded.
- `Host` at the origin was `api.apps.example.com`.
- The `__Host-` cookie was stored for `lantern.apps.example.com` only: it was sent back
  there and not to `kite-loft.apps.example.com`.
- The app root still returned its page, and the preview-link path
  `/_app2it/auth` on a private host still got the route function's 401.
- A request sent straight to the load balancer was accepted with any
  `X-Forwarded-Host` and no edge header. This confirms the need for the signed
  `X-App2it-Edge`.

**Consequences for MA3.**
- Use a dedicated cache behavior, origin and viewer-request function for the
  sign-in paths; no Lambda@Edge or in-function origin switching is needed.
- Keep the preview-link path `/_app2it/auth` on the default behavior: use
  narrower patterns (`/_app2it/start`, `/_app2it/callback`, `/_app2it/logout`) or
  move preview-link handling into the new function.
- The route function must refuse, not forward, any other `/_app2it/*` request,
  so a missing or misordered behavior can never send sign-in URLs (with their
  one-time code) to the app.
- The control plane takes the app host only from the edge-set
  `X-Forwarded-Host` and its signed `X-App2it-Edge`, as MA2 already does. It
  needs a load-balancer rule for `/_app2it/*` and `/.well-known/app2it/*`.

**Route-store capacity (checked October 22, 2026).** The CloudFront quotas page
([source](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/cloudfront-limits.html))
gives 5 MB per key value store, 512-byte keys and 1 KB values, and a 10 KB
function size that can't be raised. Today's entries average about 59 bytes; a
protected entry (`a:prj_<16 hex>:<domain>`) is about 80. With live, next and a
few previews per app, 10,000 apps use about 2.5 MB, and the ceiling is around
15,000 to 20,000 apps. The edge function is 10,096 bytes after MA3a (about 120 bytes of room), so further
edge logic needs room made first. The sync loop lists the whole store 50
entries per call; at tens of thousands of entries it should write only the
drift it finds. That isn't needed yet.

**Edge function size guard.** CloudFront rejects a function over 10 KB only at
apply time, so two checks catch it earlier. `TestEdgeFunctionFitsCloudFront`
(`pkg/router/edge_size_test.go`, run by `make test` in CI) renders `edge.js`
as Terraform does, with the longest `app_domain` allowed, and fails above
10,240 bytes. Terraform caps `app_domain` at 62 characters (ACM's 64-character
limit on `*.<app_domain>`), and a precondition on `aws_cloudfront_function.route`
stops a plan whose rendered code is too large. With the longest domain the
function is 10,144 bytes, which leaves 96.

## Future acceptance scenarios

- An unchanged public site stays public before and after platform upgrades.
- An authorized user already signed into app2it can enter a protected app without
  an unnecessary second credential prompt; provider policy can still require it.
- An unauthenticated visitor is sent through sign-in, and an authenticated user
  without app access receives a clear refusal.
- The app receives the correct app2it subject and only its approved profile and
  application roles. Tokens and cookies from another app or installation fail.
- Disabling a user, removing an app grant, logout and session/token expiry take
  effect within the documented revocation contract, including an already-open app.
- Key rotation, control-plane/provider outages, concurrent requests, private
  previews, deployment/promote/rollback and cache reuse preserve the boundary.
- Forged identity headers, direct-origin requests, callback replay, foreign
  redirects and cross-site mutation attempts do not gain access.
- Automation verifies the supported flows using local fixtures on each PR and
  an explicitly configured isolated real-provider environment for acceptance.
