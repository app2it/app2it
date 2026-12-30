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
  [SCIM provisioning](scim.md). The first sign-in finds the account by the provider's user ID, then
  links that ID to it; later sign-ins use the ID, so a changed email address keeps working. The ID is
  known when Okta provisioned the account over SCIM (Okta sends its user ID as `externalId`) or when an
  admin linked it with `app2it admin link-sso`. Otherwise the first sign-in matches a **verified** email
  address. Disabled and deleted users are refused.
- **Okta and unverified email:** Okta reports `email_verified: false` for users an admin created with a
  password, until they verify their address. Those users can't match by email. Provision them over SCIM,
  or link them: `app2it admin link-sso <email> --subject <Okta user ID>` (the ID starting with `00u`,
  in the address of the user's page in the Okta admin console).
- Personal API tokens (`app2it tokens create`) keep working for CI.

## Recommended setup: one Okta app for sign-in and provisioning

The preferred deployment is **one Okta app** that does both jobs:

- **OpenID Connect** signs people in to the console, the CLI and protected apps.
- **SCIM** on the same app creates, updates and deactivates their app2it accounts, and pushes groups
  that become teams.

Assigning a person or group to that one app is then the only step to give someone access, and
removing the assignment takes it away. Set up the app on this page, then turn on provisioning in
[SCIM provisioning](scim.md#2-connect-okta).

**Testing status:** both setups have passed live tests against a real Okta org: two apps in October,
and one app (built in the OIN Wizard, below) on November 22. Keep the two-app setup as the fallback
if your org can't add SCIM to an OIDC app.

Other OpenID Connect providers work for sign-in. SCIM is tested with Okta.

## Set up Okta

**Recommended: the Okta Integration Wizard.** Only an OIDC app made in this wizard can also carry
SCIM. An OIDC app made in the Classic experience can't, and can't be converted, so recreate it.

1. In the Okta Admin Console: **Applications → Create App Integration**, then choose **Okta
   Integration Wizard** (not Classic).
2. Select the **OIDC** sign-in and **SCIM 2.0** provisioning capabilities.
3. **SSO settings:** app type **Web Application**, redirect URI `https://api.<domain>/auth/callback`.
   No post-logout URI is needed.
4. **Provisioning settings:** base URL `https://api.<domain>/scim/v2`; manage **Users** and
   **Groups**; user operations Create, Read, Update, Deactivate and Support PATCH for User; group
   operations Create, Read, Update and Delete. The rest is in [SCIM provisioning](scim.md#2-connect-okta).
5. Deploy the integration, then add an **app instance** of it when prompted (or from **Browse App
   Catalog → Private apps**). People are assigned to the instance.
6. Assign the people, or groups, who may use app2it, to the instance. **Each person also needs an app2it account before
   their first sign-in,** from [SCIM provisioning](scim.md) or `app2it admin create-user --email <email>`. Without one
   they see "No access".
7. Note the instance's **client ID** and **client secret**.

**If your org has no Integration Wizard** (some developer and integrator orgs don't), the **OIN
Wizard** does the same job: **Applications → Your OIN Integrations → Build new OIN integration**,
with **OIDC** and **SCIM 2.0**. Enter the same redirect URI and SCIM base URL, and set the sign-in
initiate URL to `https://api.<domain>/auth/login`. Under the SCIM settings, declare the provisioning
features (create users, update user attributes, deactivate users, and group push). The app instance
only offers what the integration declares. Then test the integration and use its **test instance**;
you don't need to submit it to the Okta Integration Network. This is the setup tested on November 22.

**Sign-in only (Classic):** **Applications → Create App Integration → OIDC - OpenID Connect → Web
Application**, grant type Authorization Code, the same redirect URI, then steps 6 and 7. Use this for
the two-app fallback, or if you don't want provisioning. The issuer is your Okta org URL, for example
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

**Apps created before this stay public.** New ones start private to their owner. Turn sign-in on for each older app
with `app2it protect on --project <slug>`; the console's app inventory lists those still live without it.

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
- **The cookie** is `__Host-app2it_browser_session`: host-only, HttpOnly, SameSite=Lax and Secure. Apps on the
  same domain can't set or replace it. (On a local HTTP address it has no `__Host-` prefix.)
- **A sign-in finishes only in the browser that started it,** within 10 minutes.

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

The load balancer, or CloudFront in a small installation, forwards `/auth/*` and `/console/*` to the control plane. Installations created
before the console existed need one Terraform apply to add those rules.

## Check it

```bash
app2it login <your platform domain>
app2it admin audit        # user.signin, user.signin.refused and device.approve events
```

## Limits

- **Tested providers:** sign-in has been accepted against a real Okta organization. Automated tests
  run it against Keycloak. Other OIDC providers aren't tested live.
- **SAML isn't supported.** Sign-in is OpenID Connect only.
- Sign-in records, such as sessions, device codes and sign-ins in progress, expire but aren't yet
  cleaned up from the database.
