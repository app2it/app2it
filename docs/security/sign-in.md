---
title: Sign-in and access
description: How single sign-on, SCIM, roles, tokens and app sign-in work, and how quickly access is removed.
sidebar:
  order: 4
---

You connect your identity provider once. It then covers the console, the CLI and every protected app, with no new identity provider app for each tool.

## Signing in to the platform

- **Protocol:** OpenID Connect, with PKCE and a nonce.
- **Providers:** live-tested with Okta. Other standards-compliant OIDC providers work by configuration, and our automated tests use Keycloak. We haven't tested Entra or others live.
- **Passwords and MFA:** these stay with your provider. app2it never sees a password, and MFA is enforced by your provider.
- **Who can sign in:** only people with an app2it account, created by SCIM or an admin. The first sign-in matches the provider's user ID when SCIM or an admin recorded it, otherwise a verified email address; later ones use the provider's user ID. Disabled and deleted users are refused.
- **The CLI:** `app2it login --sso` shows a link and a code to approve in a browser. That token expires after 12 hours.

## SCIM provisioning

The recommended setup with Okta is one OIDC app with SCIM turned on, so a single assignment both creates the account and allows sign-in. A setup with a separate provisioning app is the tested fallback. See [Single sign-on](/docs/administrators/sso/#recommended-setup-one-okta-app-for-sign-in-and-provisioning).

With SCIM 2.0, your provider creates, updates and deactivates accounts, and teams can follow pushed groups. Admins manage its token in the console: it can expire, rotate with a 24-hour overlap, and be revoked. Setup is in the [administrator guide](/docs/administrators/scim/).

**What's been tested:** user creation, sign-in, group push, project grants, membership removal, and deactivation and reactivation have been accepted against a real Okta organization, as reported by the person running the test. Our automated suite replays Okta's requests.

## Roles

| Role | Can |
|---|---|
| Viewer | See the project, deployments, logs, setting names and database info; clone with Git |
| Builder | The above, plus push, deploy, roll back and set settings |
| Maintainer | The above, plus change project settings, create or destroy the database and read its URL |
| Project owner | Everything on the project, including granting access |
| Organization owner | Own every project in the organization, and manage its members and teams |
| Platform admin | Everything, as a separate flag. Admins can't disable or delete themselves |

These roles manage projects. To open someone else's private app, platform admins and organization owners need a grant for
it like anyone else. They can give themselves one, and the audit log records it.

Being in the same organization grants nothing by itself. Without a role, a project answers 404, as if it doesn't exist.

## Tokens

API tokens carry 260 bits of randomness, and only their SHA-256 hashes are stored. They can be scoped. New ones last 90 days by default, and administrators can set a maximum, list everyone's tokens and revoke any of them. Without single sign-on, a person's own sign-in token doesn't expire unless they ask. Tokens created before v0.3.0 keep the expiry they had, which may be none. Service accounts cover automation.

On a person's machine, the CLI keeps its token in the system's credential store: the macOS Keychain, or the Linux Secret Service where it's available. The token goes to the store on stdin, so it never appears in the process list. Where there's no store, such as on servers, the token is in `credentials.json`, readable only by that user account (mode `0600`). `app2it logout` revokes the token and removes it. Agents and CI pass the token in an environment variable instead, and nothing is saved.

## Signing in to apps

App sign-in is separate from project roles. It controls who can *use* a deployed app.

- **Off by default,** until a project owner turns it on. The [sign-in check](/docs/security/checks/) can require it.
- **Enforced at the edge.** A CloudFront function checks a sealed cookie bound to that host, so a request without valid sign-in doesn't reach the app.
- **Identity reaches the app as a signed token.** It's ES256, scoped to the project, lives at most 15 minutes, and carries the person and their role. Apps must verify it, and an SDK is provided for Node.
- **Whole app only.** There are no per-path rules or public paths.
- **Share links are refused** on protected apps.

## How fast access ends

| Action | Takes effect |
|---|---|
| Disabling or deleting a user | At once for the console, API and CLI |
| Removing a grant, disabling a user, or an expired session, for a protected app | Within 15 minutes |
| Turning sign-in on for an app that was public | About a minute |
| Signing out of app2it | Every app within 15 minutes |
| Deactivating in your provider, with SCIM | When your provider sends the change, then as above |

That 15-minute window applies because the edge can't check with the control plane on every request. Plan around it for urgent removals.
