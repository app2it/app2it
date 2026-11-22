---
title: SCIM provisioning
description: Let your identity provider create, update and deactivate app2it accounts, and push groups that become teams.
sidebar:
  order: 4
---

With SCIM 2.0, your identity provider creates, updates and deactivates app2it accounts itself, so
access follows its assignments. Someone who leaves loses access when your provider deactivates them,
and pushed groups can become app2it teams.

**Set up [single sign-on](sso.md) first.** SCIM creates the accounts, and single sign-on is how people
then sign in to them.

## 1. Create the provisioning token

On the console's **Identity & provisioning** page, under Administration, or with
`app2it admin scim-token --expires <days>`:

- **Lifetime:** 30, 90 (the default), 180 or 365 days, or never. An expired token stops working, and
  the page warns 14 days ahead.
- **Rotating** issues a new token, and earlier tokens keep working for 24 hours, so provisioning
  continues while you update your provider.
- **Revoking** stops every token at once, which turns provisioning off.
- The token is shown once. The page lists each token's prefix, creator, expiry and last use.

## 2. Connect Okta

**Recommended: one app.** Use the app from [Single sign-on](sso.md#set-up-okta), created in the
**Okta Integration Wizard** with both OIDC and SCIM 2.0. An OIDC app made in the Classic experience
can't carry SCIM. If the wizard or its SCIM capability doesn't appear, your subscription may not
include it. See Okta's
[Integration Wizard guide](https://help.okta.com/oie/en-us/content/topics/apps/oiw/oiw-overview.htm).

**Fallback: two apps.** If your org can't add SCIM to the OIDC app, add the catalog app
**SCIM 2.0 Test App (OAuth Bearer Token)** as a second app, named for example "app2it provisioning",
and hide it from users. This is the setup tested so far against a real Okta org (see
[Limits](#limits)).

Then, on the app instance's **Provisioning** tab (for two apps, the provisioning app's tab, under
**Configure API Integration**), enter:

- **Base URL:** the URL shown on the page, `https://api.<domain>/scim/v2`. An app built in the OIN
  Wizard takes it from the wizard and asks only for the token.
- **Token:** the SCIM token. The Header Auth variant also works, because app2it accepts the token with
  or without `Bearer`.

Choose **Test API Credentials**, then save.

## 3. Choose what Okta may do

Under **To App**, choose **Edit**, then enable **Create Users**, **Update User Attributes** and
**Deactivate Users**. With an app built in the OIN Wizard, these options appear only if the
integration declares those provisioning features; if **To App** shows only attribute mappings, add
them in the wizard and update the test instance. Group Push is a separate **Push Groups** tab.

In the attribute mappings, Okta may apply some attributes (such as the given name) on **Create**
only. Set them to **Create and update** if name changes in Okta should reach app2it.

## 4. Assign people

Assign people and groups to provision them:

- **One app (recommended):** assign them to the app, once. That both provisions them and lets them
  sign in. For example, assign an `app2it-access` group.
- **Two apps:** assign them to the provisioning app, so they're provisioned, and to the single sign-on
  app, so they can sign in. For example, assign an `app2it-access` group to both.

Wait for their accounts to be provisioned.

## 5. Push groups for teams

Use separate groups for **Push Groups**, such as `app2it-builders` and `app2it-viewers`. Add the
provisioned people to these groups, then push them from the app that has provisioning. Don't also
assign these groups to that app, because Okta
[doesn't support one group for both app assignment and Group Push](https://help.okta.com/en-us/Content/topics/users-groups-profiles/app-assignments-group-push.htm).

Then link the pushed groups to app2it teams, and grant project roles, as described in
[Organizations, teams and access](access.md#teams-from-your-identity-provider).

## What app2it does with each request

| From the provider | In app2it |
|---|---|
| Create user | Creates the account, never an admin and with no tokens. An account that already exists with that email, created by an admin, is **adopted** and keeps its projects |
| Update user | Updates the email address and name. The provider's `userName` and IDs are kept alongside. Okta's user ID (`externalId`) lets that person's first sign-in match without a verified email |
| Deactivate (`active: false`) | **Disables** the account: API and Git access stop. Reactivating enables it again |
| Delete (other providers; Okta never deletes) | **Soft-deletes** the account, with the reason "deprovisioned by SCIM" |
| Groups | Stored with their members. They grant access once linked to a team |

Every change is in the audit log, with the actor `scim`.

## Check it

- In Okta, **Test API Credentials** succeeds.
- `app2it admin users` lists the provisioned people.
- `app2it admin audit` shows their creation, with the actor `scim`.
- Removing someone from the assignment in Okta disables their app2it account.

## Limits

- **Tested providers:** SCIM has been accepted against a real Okta organization with both setups:
  two apps (October) and one app built in the OIN Wizard (November 22: user creation by assignment,
  adoption of existing accounts, sign-in, Group Push to a team, a project grant through it, membership
  removal, deactivation and reactivation, and token rotation). Automated tests replay Okta's requests.
- **Groups grant nothing until linked** to a team.
- **Removing app access can take up to 15 minutes** for protected apps after an account is disabled.
  See [sign-in and access](../security/sign-in.md#how-fast-access-ends).
