# appit-managed authentication

Status: **future roadmap feature; opt-in direction approved** (October 21,
2026, D84). No implementation, release number or delivery date is assigned.
This brief records the intended behavior and the decisions needed before a build.

## Purpose and approved direction

A hosted application can recognize the same user who signs into the appit
console, using authentication managed by appit. The user approved the name
**appit-managed authentication** and explicitly required it to be **opt-in only**.

Appit owns the sessions, application-access decisions and tokens supplied to
hosted applications. Okta is an upstream sign-in provider; hosted applications
trust appit and do not integrate with Okta or receive its tokens or credentials.
The same approach should work with another configured upstream OIDC provider.

Existing sites keep their current behavior unless an authorized operator
explicitly enables this feature for that project. Enabling it must not happen
as a side effect of SSO configuration, SCIM provisioning, an upgrade or deployment.

## User journey

1. A person opens a protected hosted app, such as Lantern.
2. The appit authentication integration directs them through appit's sign-in
   flow. A valid existing appit session, or an upstream SSO session accepted
   by the configured provider policy, may avoid another password prompt.
3. Appit checks the person's current appit account and access to this application.
4. Appit establishes a separate application-specific session and supplies a
   signed identity token scoped to that application.
5. The Lambda application verifies the appit-issued identity and receives a
   stable appit user ID, name, email and explicitly approved application roles.

An illustrative developer API is:

```ts
const user = await appit.auth.currentUser(request);
// { id, email, name, roles }
```

This is an API sketch, not an existing package, endpoint or promised signature.
The implementation must make the difference between anonymous, forbidden,
expired-session and temporarily unavailable authentication clear to developers.

## Current platform behavior

Project roles currently authorize the console, API, Git and deployment actions.
They do not protect a live website's URL. Live sites are public at the platform
layer unless the application supplies its own authentication. Private previews
and releases awaiting promotion use signed links, not user identity.

See [organizations and roles](organizations.md), [SSO](sso.md),
[console sessions](v4-foundation.md), [routing](phase6-routing.md) and
[private previews](previews.md). Managed authentication extends these boundaries;
it must not describe existing project-management roles as an already implemented
site-access policy.

## Intended scope

- A per-project opt-in setting, available through API, CLI and console, with an
  explicit indication of whether a site is public or protected.
- Appit-controlled application-access policy using appit identities and grants.
  SCIM may update appit's records; authorization is evaluated by appit.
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
  appit's control plane. Each app has its own host-scoped session; do not share
  a parent-domain cookie across tenant apps.
- Identity tokens are issued and signed by appit. Apps validate the signature,
  issuer, exact application audience, expiry and the required claims. A token
  issued for Lantern must not authenticate a request to another project or
  installation. Email is profile data; the stable subject is the appit user ID.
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
| MA2: appit identity service | Implement app sessions, token issuance and verification keys, access evaluation, logout/revocation and audit events. | Backend tests prove appit is authoritative, with explicit lifetimes, key rotation and isolation. |
| MA3: hosted-app integration | Integrate protected routing and the first supported SDK/middleware with current-user access. | A reference Lambda app recognizes the correct appit user; direct-origin and spoofed-header attempts fail. |
| MA4: project controls | API/CLI/console opt-in and access management, clear public/protected status and operator docs. | Authorized users can enable/disable the feature; existing projects stay unchanged by upgrade. |
| MA5: release acceptance | Automated browser and real-provider regression coverage, package/operator checks and a reviewed dev rollout. | Public and protected apps coexist; login, denial, logout, revocation, caching and cross-app isolation tests pass. |

These are planning milestones, not implementation authorization or a version
commitment. Write task-level implementation plans after MA1 settles the contracts.

## Decisions still needed before implementation

1. **Who may visit a protected app?** Choose explicit app-access grants or a
   documented reuse of selected project/team grants. Deployment/log access and
   hosted-app roles must not become equivalent implicitly. Decide how users who
   only consume an app are represented and what console access they receive.
2. **Policy administration:** who may enable/disable protection, grant access,
   set claim/role mappings and choose session lifetimes; audit each operation.
3. **Sessions and revocation:** application idle/absolute/token lifetimes,
   single-app versus global logout, refresh behavior, revocation latency and
   what happens when upstream SSO expires. Do not assume console defaults apply.
4. **Architecture:** gateway, app middleware or both; supported app types,
   static assets, API clients, SDK languages, failure behavior and operating cost.
5. **Token and callback contracts:** claims, audiences, signing algorithms,
   verification-key distribution, rotation overlap, callback registration and
   one-time exchange/replay protection.
6. **Scope and release order:** preview environments, service accounts and
   non-browser consumers; select a release and reference-app rollout only when
   the feature is scheduled. Basic server-to-server end-user identity is not
   silently assumed to cover those consumers.

## Future acceptance scenarios

- An unchanged public site stays public before and after platform upgrades.
- An authorized user already signed into appit can enter a protected app without
  an unnecessary second credential prompt; provider policy can still require it.
- An unauthenticated visitor is sent through sign-in, and an authenticated user
  without app access receives a clear refusal.
- The app receives the correct appit subject and only its approved profile and
  application roles. Tokens and cookies from another app or installation fail.
- Disabling a user, removing an app grant, logout and session/token expiry take
  effect within the documented revocation contract, including an already-open app.
- Key rotation, control-plane/provider outages, concurrent requests, private
  previews, deployment/promote/rollback and cache reuse preserve the boundary.
- Forged identity headers, direct-origin requests, callback replay, foreign
  redirects and cross-site mutation attempts do not gain access.
- Automation verifies the supported flows using local fixtures on each PR and
  an explicitly configured isolated real-provider environment for acceptance.
