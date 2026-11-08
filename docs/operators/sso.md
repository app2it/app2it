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

## Set up Okta

1. In the Okta Admin Console: **Applications → Create App Integration → OIDC - OpenID Connect → Web
   Application**. Creating it here, in the Okta Integration Wizard, also lets the same app handle
   [SCIM provisioning](scim.md#2-connect-okta).
2. **Grant type:** Authorization Code. **Sign-in redirect URI:** `https://api.<domain>/auth/callback`.
   No sign-out redirect is needed.
3. Assign the people, or groups, who may use app2it.
4. Note the **client ID** and **client secret**. The issuer is your Okta org URL, for example
   `https://example.okta.com`. The org authorization server is enough; a custom authorization server
   works too.

For Keycloak, create a confidential OpenID Connect client with the standard flow, the same redirect
URI and PKCE method S256. The issuer is `https://<keycloak>/realms/<realm>`.

## Turn it on

There's no single command or console page for this yet, so it takes three steps from a machine with
the repository checkout and Terraform access you used to install. The single sign-on settings live in
the control plane's host configuration in Secrets Manager, and the control plane reads them when it
starts.

**1. Put the client secret in a private file.** A file keeps the secret out of your shell history and
the process list:

```bash
secret_file=$(mktemp)
printf '%s' "<client secret>" > "$secret_file"
```

**2. Rewrite the host configuration with the single sign-on settings.** `host-config` keeps every
other setting and generated credential as it is:

```bash
scripts/tf.sh prod output -raw control_plane_env |
  go run ./cmd/host-config --secret-id "$(scripts/tf.sh prod output -raw control_plane_config_secret_arn)" \
    --public-url "$(scripts/tf.sh prod output -raw control_plane_public_url)" \
    --log-ingest-secret "$(scripts/tf.sh prod output -raw log_ingest_secret_arn)" \
    --oidc-issuer https://example.okta.com --oidc-client-id <client id> \
    --oidc-client-secret-file "$secret_file"
rm "$secret_file"
```

**3. Restart the control plane so it reads them.** There's no restart command yet, so rerun the
upgrade with the release you already have installed. The digests are in `infra/aws/prod.tfvars`:

```bash
APP2IT_ENV=prod scripts/upgrade-control-plane.sh <release sha256> <installer sha256>
```

Then [check it](#check-it). Once sign-in works, consider moving the sign-in check to `block`; see
[Deploy checks](deploy-checks.md#modes).

Later `host-config` runs keep the settings; `--disable-sso` removes them.

## Sessions

- **Browser sessions** expire after one hour without activity, and always after 24 hours. Set these
  with `--sso-browser-idle-timeout` and `--sso-browser-max-lifetime` on `host-config`; omitted flags
  keep the existing settings. The idle timeout must be at least one second and no longer than the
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
app2it login --sso --api-url https://api.<domain>
app2it admin audit        # user.signin and device.approve events
```

## Limits

- **Tested providers:** sign-in has been accepted against a real Okta organization. Automated tests
  run it against Keycloak. Other OIDC providers aren't tested live.
- **SAML isn't supported.** Sign-in is OpenID Connect only.
- Sign-in records, such as sessions, device codes and sign-ins in progress, expire but aren't yet
  cleaned up from the database.
