---
title: Single sign-on
description: Connect your OpenID Connect identity provider so people sign in to the console, CLI and protected apps with your existing accounts.
sidebar:
  order: 3
---

app2it signs people in through your OpenID Connect identity provider: Okta first, and any
standards-compliant OIDC provider by configuration. app2it's tests use Keycloak. To create and
remove accounts from your provider as well, set up [SCIM provisioning](scim.md) after this page.

- **Browser:** `https://api.<domain>/auth/login` sends people to your provider and back.
- **CLI:** `app2it login --sso` shows a link and a code. The person opens it, signs in, checks the
  code and approves. The CLI then holds a token that **expires after 12 hours**
  (`SSO_CLI_TOKEN_TTL`). Your provider sees only a normal browser sign-in, so no extra Okta product
  is needed.
- **Who can sign in:** only people who already have an app2it account, created by an admin or by
  [SCIM provisioning](scim.md). The first sign-in matches the account by **verified** email address
  and links the provider's user ID to it; later sign-ins use that ID, so a changed email address keeps
  working. Disabled and deleted users are refused.
- Personal API tokens (`app2it tokens create`) keep working for CI.

## Recommended setup: one Okta app for sign-in and provisioning

The preferred deployment is **one Okta app** that does both jobs:

- **OpenID Connect** signs people in to the console, the CLI and protected apps.
- **SCIM** on the same app creates, updates and deactivates their app2it accounts, and pushes groups
  that become teams.

Assigning a person or group to that one app is then the only step to give someone access, and
removing the assignment takes it away. Set up the app on this page, then turn on provisioning in
[SCIM provisioning](scim.md#2-connect-okta).

**Testing status:** a real Okta org has been tested with two apps, one for sign-in and a separate one
for SCIM. The one-app setup uses the same app2it endpoints, and its live test is scheduled. Until it's
recorded under [Limits](scim.md#limits), the two-app setup remains the fallback if your org can't add
SCIM to an OIDC app.

Other OpenID Connect providers work for sign-in. SCIM is tested with Okta.

## Set up Okta

1. In the Okta Admin Console: **Applications → Create App Integration → OIDC - OpenID Connect → Web
   Application**. Create it here, in the Okta Integration Wizard, not in the Classic experience: only
   an app made in the wizard can also handle [SCIM provisioning](scim.md#2-connect-okta).
2. **Grant type:** Authorization Code. **Sign-in redirect URI:** `https://api.<domain>/auth/callback`.
   No sign-out redirect is needed.
3. On the **General** tab, edit **App Settings** and set **Provisioning** to **SCIM**. You'll finish
   the SCIM settings after app2it is installed. If the option doesn't appear, Okta support may need
   to enable it for your org; use the two-app setup in [SCIM provisioning](scim.md#2-connect-okta)
   meanwhile.
4. Assign the people, or groups, who may use app2it.
5. Note the **client ID** and **client secret**. The issuer is your Okta org URL, for example
   `https://example.okta.com`. The org authorization server is enough; a custom authorization server
   works too.

For Keycloak, create a confidential OpenID Connect client with the standard flow, the same redirect
URI and PKCE method S256. The issuer is `https://<keycloak>/realms/<realm>`.

## Turn it on

**At install:** pass the three options to the installer, and single sign-on is on from the start,
with the sign-in deploy check in `block`:

```bash
scripts/install.sh prod --admin-email ops@example.com \
  --oidc-issuer https://example.okta.com --oidc-client-id <client id> \
  --oidc-client-secret-file <file holding the client secret>
```

**On an existing installation,** use `scripts/configure.sh` from the repository checkout you installed
from. It writes the settings and restarts the control plane so it reads them. Put the client secret in
a private file first, which keeps it out of your shell history and the process list:

```bash
secret_file=$(mktemp)
printf '%s' "<client secret>" > "$secret_file"
APP2IT_ENV=prod scripts/configure.sh --oidc-issuer https://example.okta.com \
  --oidc-client-id <client id> --oidc-client-secret-file "$secret_file"
rm "$secret_file"
```

The restart reruns the release the host already has, using the digests in `infra/aws/prod.tfvars`, and
stops without changing anything if the host runs a different release.

Then [check it](#check-it). Once sign-in works, you can make the sign-in check block deploys of apps
without sign-in:

```bash
APP2IT_ENV=prod scripts/configure.sh --check-signin block
```

Later runs keep these settings. `--disable-sso` removes them, together with `--check-signin report` if
that check is blocking, because the control plane can't start with it blocking and no single sign-on.

## Sessions

- **Browser sessions** expire after one hour without activity, and always after 24 hours. Set these
  with `--sso-browser-idle-timeout` and `--sso-browser-max-lifetime` on `scripts/configure.sh`; omitted
  options keep the existing settings. The idle timeout must be at least one second and no longer than the
  maximum, and the maximum can't exceed 168 hours.
- **What counts as activity:** pointer, key and scroll activity on a visible console page can renew
  the idle deadline, at most once a minute. API reads and log streams never do.
- **Signing out** revokes the browser session and leaves CLI tokens unchanged.
- **The cookie** is `app2it_browser_session`: host-only, HttpOnly, SameSite=Lax, and Secure on HTTPS.

## The web console

The console is served at `/console/` on the same address, and follows each person's role:

- Builders deploy, promote and roll back.
- Maintainers change project settings.
- Organization owners manage teams, grants and service accounts.
- Platform administrators list users and projects, transfer ownership, and read the audit log, the
  build queue, failed deployments, and which optional features are configured.

Secret values stay hidden unless an audited reveal returns them, and a token secret is shown once.
Project and build limits are on each organization's page and on the admin **Quota ceilings** page.
When single sign-on isn't configured, the console tells the operator to use the CLI, and offers no
password or token form. Setup and recovery always work through the CLI. See
[Using the web console](../users/console.md).

The load balancer forwards `/auth/*` and `/console/*` to the control plane. Installations created
before the console existed need one Terraform apply to add those rules.

## Check it

```bash
app2it login <your platform domain>
app2it admin audit        # user.signin and device.approve events
```

## Limits

- **Tested providers:** sign-in has been accepted against a real Okta organization. Automated tests
  run it against Keycloak. Other OIDC providers aren't tested live.
- **SAML isn't supported.** Sign-in is OpenID Connect only.
- Sign-in records, such as sessions, device codes and sign-ins in progress, expire but aren't yet
  cleaned up from the database.
