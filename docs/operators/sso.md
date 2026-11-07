# Single sign-on

app2it signs people in through your OpenID Connect identity provider: Okta
first, and any standards-compliant OIDC provider by configuration (app2it's
tests use Keycloak). Design and decisions: [sso.md](../design/sso.md),
DECISIONS.md D33–D34.

- **Browser:** `https://api.<domain>/auth/login` sends people to your
  provider and back.
- **CLI:** `app2it login --sso` shows a link and a code. The person opens it,
  signs in, checks the code and approves. The CLI then holds a token that
  **expires after 12 hours** (`SSO_CLI_TOKEN_TTL`). Your provider sees only a
  normal browser sign-in, so no extra Okta product is needed.
- **Who can sign in:** only people who already have an app2it account
  (created by an admin, or by SCIM provisioning once available). The first
  sign-in matches the account by **verified** email address and links the
  provider's user ID to it; later sign-ins use that ID, so a changed email
  address keeps working. Disabled and deleted users are refused.
- Personal API tokens (`app2it tokens create`) keep working for CI.

## Set up Okta

1. In the Okta Admin Console: **Applications → Create App Integration →
   OIDC - OpenID Connect → Web Application**.
2. **Grant type:** Authorization Code. **Sign-in redirect URI:**
   `https://api.<domain>/auth/callback`. No sign-out redirect is needed.
3. Assign the people (or groups) who may use app2it.
4. Note the **client ID** and **client secret**. The issuer is your Okta org
   URL, for example `https://example.okta.com` (the org authorization server is
   enough; a custom authorization server works too).

For Keycloak, create a confidential OpenID Connect client with the standard
flow, the same redirect URI and PKCE method S256. The issuer is
`https://<keycloak>/realms/<realm>`.

## Turn it on

Write the client secret to a file (not a command-line argument), then rerun
`host-config` with the settings and restart the daemons with an upgrade:

```bash
umask 077; printf '%s' "<client secret>" > /tmp/oidc-secret
scripts/tf.sh prod output -raw control_plane_env |
  go run ./cmd/host-config --secret-id "$(scripts/tf.sh prod output -raw control_plane_config_secret_arn)" \
    --public-url "$(scripts/tf.sh prod output -raw control_plane_public_url)" \
    --log-ingest-secret "$(scripts/tf.sh prod output -raw log_ingest_secret_arn)" \
    --oidc-issuer https://example.okta.com --oidc-client-id <client id> \
    --oidc-client-secret-file /tmp/oidc-secret
rm /tmp/oidc-secret
APP2IT_ENV=prod scripts/upgrade-control-plane.sh <release sha256> <installer sha256>
```

Later `host-config` runs keep the settings; `--disable-sso` removes them.
Browser sessions expire after one hour without explicit activity and always
after 24 hours. Configure these with `--sso-browser-idle-timeout` and
`--sso-browser-max-lifetime`; omitted flags preserve existing settings.
The idle timeout must be at least one second and no longer than the maximum;
the maximum cannot exceed 168 hours. API reads and log streams never renew
browser activity. Pointer, key and scroll activity on a visible console page
can renew the idle deadline, at most once a minute. Signing out revokes the
browser session and leaves CLI tokens unchanged. Setup and recovery continue
through the CLI.

The browser session cookie is `app2it_browser_session` (host-only, HttpOnly,
SameSite=Lax, and Secure on HTTPS). The console is served at `/console/` on
the same origin. When SSO is not configured, that page tells the operator to
use the CLI and offers no password or token form. Signed in, the console
follows the caller’s role. Builders deploy, promote, and roll back.
Maintainers change project settings. Organization owners manage teams,
grants, and service accounts. Platform administrators list users and
projects, transfer ownership, and read the audit log, the build queue,
failed deployments, and which optional features are configured. Secret
values stay hidden unless an audited reveal returns them. A token secret
is shown once. Project and build limits are on each organization's page
and on the admin **Quota ceilings** page (D78–D81). See
[Using the web console](../users/console.md).
The load balancer forwards
`/auth/*` (`hosting_api`) and `/console` plus `/console/*` (`hosting_console`)
to the control plane. Apply those rules once on installations created before
this release.

## Provisioning with SCIM

With SCIM 2.0, your identity provider creates, updates and deactivates app2it
accounts itself, so access follows its assignments.

1. Create the provisioning token on the console's **Identity & provisioning**
   page (Administration), or with `app2it admin scim-token --expires <days>`.
   - **Lifetime:** 30, 90 (the default), 180 or 365 days, or never (D82).
     An expired token stops working, and the page warns 14 days ahead.
   - **Rotating:** issues a new token, and earlier tokens keep working for
     24 hours, so provisioning continues while you update Okta.
   - **Revoking:** stops every token at once.
   - The token is shown once. The page lists each token's prefix, creator,
     expiry and last use.

2. **Okta:** an OIDC app integration has no **Provisioning** option. Add the
   catalog app **SCIM 2.0 Test App (OAuth Bearer Token)**, named for example
   "app2it provisioning" and hidden from users. On its **Provisioning** tab,
   choose **Configure API Integration** and enter:
   - **Base URL:** the URL shown on the page, `https://api.<domain>/scim/v2`
   - **Token:** the SCIM token. The Header Auth variant also works: app2it
     accepts the token with or without `Bearer`.
   - Then **Test API Credentials**.
3. Under **To App**, enable Create Users, Update User Attributes and
   Deactivate Users. Assign people and groups to this app to provision them,
   and to the OIDC app so they can sign in. For example, assign an
   `example-access` group to both apps and wait for its users to be provisioned.
4. Use separate groups for **Push Groups**, such as `appit-builders` and
   `appit-viewers`. Add the provisioned users to these groups, then push them
   from the provisioning app. Do not assign these groups to that app: Okta
   [does not support using one group for both app assignment and Group Push](https://help.okta.com/en-us/Content/topics/users-groups-profiles/app-assignments-group-push.htm).
   Link the pushed groups to app2it teams and grant project roles as described
   in [Access control](access.md).

What app2it does with each request:

| From the provider | In app2it |
|---|---|
| Create user | Creates the account (never an admin, no tokens). An account that already exists with that email, created by an admin, is **adopted** and keeps its projects. |
| Update user | Updates the email address and name; the provider's `userName` and IDs are kept alongside. |
| Deactivate (`active: false`) | **Disables** the account: API and Git access stop. Reactivating enables it again. |
| Delete (other providers; Okta never deletes) | **Soft-deletes** the account with the reason "deprovisioned by SCIM". |
| Groups | Stored with their members. They grant access once linked to a team ([Organizations, teams and access](access.md)). |

Every change is in the audit log with the actor `scim`.
**Revoke all tokens** on the page (or `app2it admin scim-token --revoke`)
turns provisioning off.

## Check it

```bash
app2it login --sso --api-url https://api.<domain>
app2it admin audit        # user.signin and device.approve events
```

## Limits

- **Okta itself is not yet verified** against a real Okta org. Sign-in is
  tested end to end against Keycloak, and SCIM against replayed Okta
  requests; the Okta run is pending an org.
- Sign-in records (sessions, device codes, sign-ins in progress) expire but
  are not yet cleaned up from the database.
