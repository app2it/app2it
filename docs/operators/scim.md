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

There are two ways, and both use the same settings.

**One app (not yet tested with app2it).** Okta's documentation says SCIM can be added to an OIDC app
integration created in the Okta Integration Wizard, but not one created in the Classic experience. On
the single sign-on app's **General** tab, edit **App Settings** and set **Provisioning** to **SCIM**.
If the option doesn't appear, Okta support may need to enable it for your org. See
[Okta's guide](https://help.okta.com/en-us/content/topics/apps/apps_app_integration_wizard_scim.htm).
We plan to test this and make it the recommended setup, because one app is simpler.

**Two apps (tested).** This is the setup we've verified against a real Okta org. Add the catalog app
**SCIM 2.0 Test App (OAuth Bearer Token)**, named for example "app2it provisioning", and hide it from
users.

Then, on the app's **Provisioning** tab, choose **Configure API Integration** and enter:

- **Base URL:** the URL shown on the page, `https://api.<domain>/scim/v2`.
- **Token:** the SCIM token. The Header Auth variant also works, because app2it accepts the token with
  or without `Bearer`.

Choose **Test API Credentials**, then save.

## 3. Choose what Okta may do

Under **To App**, enable **Create Users**, **Update User Attributes** and **Deactivate Users**.

## 4. Assign people

Assign people and groups to provision them:

- **One app:** assign them to the single sign-on app, once.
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
| Update user | Updates the email address and name. The provider's `userName` and IDs are kept alongside |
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

- **Tested providers:** SCIM has been accepted against a real Okta organization with the two-app
  setup. The one-app setup isn't tested yet. Automated tests replay Okta's requests.
- **Groups grant nothing until linked** to a team.
- **Removing app access can take up to 15 minutes** for protected apps after an account is disabled.
  See [sign-in and access](../security/sign-in.md#how-fast-access-ends).
