# Single sign-on and SCIM: design proposal (V2 E2)

Status: **approved** (October 15, 2026; DECISIONS.md D33) and **implemented**
except the Okta-org verification: token expiry, OIDC sign-in and the device
flow (D34), SCIM (D35). Organizations and teams need their own proposal.

## What the roadmap asks for

- Browser sign-in through OIDC: Okta first, Keycloak for development and CI,
  other OIDC providers by configuration.
- CLI sign-in through a device-code flow that yields a **short-lived** token.
- SCIM 2.0 provisioning (required for the first customer): the identity
  provider creates, updates and deactivates users and groups. Deactivation
  maps to disable or soft delete, groups to teams.

## Findings that change the plan

1. **Keycloak cannot test SCIM provisioning out of the box.** app2it is the
   SCIM *server*; the identity provider is the *client* that pushes users.
   Keycloak's native SCIM work (preview in 26.7, reportedly supported in 26.8)
   is inbound only: Keycloak as a SCIM server. Outbound provisioning needs a
   third-party extension. ([Keycloak SCIM survey, Feb 2026](https://www.keycloak.org/2026/02/scim-support-survey-feedback);
   [Skycloak on 26.7](https://skycloak.io/blog/keycloak-native-scim-api-preview-26-7/);
   [Stalwart's Keycloak SCIM notes](https://stalw.art/docs/auth/scim/providers/keycloak/))
   **Proposal:** keep Keycloak for OIDC tests. Test SCIM with our own
   conformance suite that replays the requests Okta sends (users and groups,
   `PATCH`, filters, deactivation), then verify against a real Okta developer
   org before calling it done, as the roadmap already requires.
2. **Okta's device grant needs a custom authorization server**, which in
   production requires Okta's paid API Access Management add-on.
   ([Okta device authorization guide](https://developer.okta.com/docs/guides/device-authorization-grant/main/);
   [developer forum on org vs custom servers](https://devforum.okta.com/t/device-authorization-grant-flow-custom-claims/19793))
   Requiring that add-on would be a real cost for customers.
   **Proposal:** app2it runs the device flow itself (below). Okta, or any OIDC
   provider, only sees a standard authorization-code login from the browser,
   which every Okta plan supports.
3. **Okta's SCIM wizard requires `PATCH` on users** and supports only SCIM 2.0,
   with token (not Basic) authentication. Groups are optional.
   ([Okta Integration Wizard provisioning settings](https://help.okta.com/en-us/content/topics/apps/oiw/provisioning-settings.htm))
   The detailed group `PATCH` rules still need checking in Okta's "Build a
   SCIM provisioning integration" guide before implementation.

## Proposed design

### Browser sign-in (OIDC authorization code with PKCE)

- `GET /auth/login` redirects to the provider. `GET /auth/callback` exchanges
  the code, validates the ID token (issuer, audience, nonce, signature through
  JWKS), and matches the user by the `sub` claim, falling back to a verified
  email on first sign-in.
- It issues an **httpOnly, Secure, SameSite=Lax session cookie** for
  `api.<domain>`, kept server-side (a sessions table holding only the hash),
  with an idle and an absolute expiry. State-changing browser requests also
  need a CSRF token. The browser UIs (E6) are the first consumers.
- Unknown users are rejected unless SCIM (or an admin) created them. No
  just-in-time accounts by default, so access stays under the IdP's
  assignment and app2it's own records.
- Configuration: issuer URL, client ID and secret (Secrets Manager through
  `host-config`), allowed email domains, and the claim that carries groups.

### CLI sign-in (device flow run by app2it)

1. `app2it login --sso` calls `POST /auth/device` and gets a device code, a
   short user code and a URL.
2. The user opens `https://api.<domain>/auth/device?code=ABCD-EFGH`, signs in
   through the browser flow above, and approves the request.
3. The CLI polls `POST /auth/device/token` and receives an app2it token named
   `sso:<host>` that **expires** (proposed: 12 hours), plus no refresh token.
   Signing in again is one browser approval.

This needs token expiry (`expires_at` on `api_tokens`, which E2 scoped tokens
want anyway). Disabling a user in the IdP and app2it's 30-second Git cache
bound how long a removed user keeps access: until SCIM deactivates them, or
until the token expires.

### SCIM 2.0 server

- `/scim/v2/Users`, `/scim/v2/Groups`, `ServiceProviderConfig`,
  `ResourceTypes`, `Schemas`; `GET` with `filter=userName eq "…"`, `POST`,
  `PUT`, `PATCH`, and paging.
- Authenticated by a dedicated bearer token per installation (stored hashed;
  rotated through the admin API), not a user token.
- `active: false` **disables** the user. `DELETE` **soft-deletes** with the
  reason "deprovisioned by SCIM". Both reuse D31 and are audited, with the
  actor recorded as `scim`.
- Groups become teams once organizations and teams exist. Until then, SCIM
  groups are stored and listed, but grant nothing.

### Order of work

1. Token expiry and the sessions table (small; needed by both flows).
2. OIDC browser flow, tested against Keycloak in a container (the same
   pattern as the Floci and Postgres test helpers).
3. The device flow and `app2it login --sso`.
4. SCIM users, then groups, with the replayed Okta conformance suite.
5. A verification run against an Okta developer org (needs the user's Okta
   account).
6. Organizations, teams and roles (a separate proposal), which give SCIM
   groups their meaning.

## Questions for the user (answered: the recommendations, D33)

1. **Device flow run by app2it** (no Okta add-on) rather than Okta's native
   device grant: agreed?
2. **SCIM test strategy:** replayed Okta conformance tests plus a final run
   against a real Okta org, instead of Keycloak as the SCIM client: agreed?
3. **CLI token lifetime** for SSO sign-ins: 12 hours, or another value? Do
   existing long-lived personal tokens stay allowed once SSO is on (CI needs
   something; scoped service accounts come later in E2)?
4. **First sign-in matching:** match existing users by verified email once,
   then by `sub`, and never create users just in time: agreed?
5. **An Okta developer org** for the final verification: can you provide one?
