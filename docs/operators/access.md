---
title: Organizations, teams and access
description: Organizations, teams, project roles and tokens for CI.
sidebar:
  order: 6
---

Who can do what with a project.

## How access works

- Every project belongs to an **organization**. Everyone starts in
  `default`, and new users (admin-created or provisioned) join it, so anyone
  can create projects there.
- A project's **owner** (its creator, or whoever it was transferred to) can
  do everything with it, including granting access.
- **Organization owners** own every project in their organization and manage
  its members and teams. Platform admins can do everything everywhere.
  Both need a grant to open someone else's private app.
- **Teams** get a role on projects of their organization:

| Role | Can |
|---|---|
| viewer | see the project, deployments, logs, environment keys and database info; `git clone` |
| builder (formerly developer; the old name still works in commands) | everything a viewer can, plus `git push`, deploy and roll back, set and unset environment variables |
| maintainer | everything a builder can, plus change settings (auto-deploy), create or destroy the database, read its connection URL |

Being in the same organization grants nothing by itself. Without a role, a
project does not exist for you (404). With too low a role, app2it says which
role is needed (403).

## Setting it up

```bash
# Platform admin: create an organization and its first owner.
app2it org create payments --name "Payments"
app2it org add payments lead@example.com --owner

# Organization owner: members and teams.
app2it org add payments dev@example.com
app2it team create payments checkout
app2it team add payments checkout dev@example.com
app2it org show payments

# Project owner: create the project in the organization, then grant teams.
app2it init --org payments
app2it access grant checkout builder
app2it access                    # who has access
app2it access revoke checkout

# Anyone: what can I reach?
app2it projects
app2it orgs
```

## Tokens for CI

Pipelines should not use a person's token. Two options:

- **Scoped personal tokens:** `app2it tokens create ci --project pay-api
  --role builder --expires 720h`. The token can only reach those projects,
  at most with that role, and expires.
- **Service accounts:** non-human members of one organization, created by its
  owners. They never sign in with single sign-on and provisioning ignores
  them; they get roles through teams like people do.

```bash
app2it sa create payments ci
app2it team add payments deployers ci.payments@service.invalid
app2it access grant deployers builder --project pay-api
app2it sa token payments ci --project pay-api --role builder --expires 2160h
app2it sa list payments
app2it sa delete payments ci          # its tokens stop working
```

A token's scope only ever narrows: a service account can do no more than its
teams allow, and a scoped token no more than its scope allows. Scoped tokens
cannot create tokens, change who has access, change app sign-in, or reach
organization and admin endpoints. Without `--role`, a scoped token has your own
role in its projects: an owner's token can also delete or export them. Always
set `--role` for CI.

## How long tokens last

| Token | Without `--expires` |
|---|---|
| Scoped tokens and service accounts | 90 days |
| A person's unscoped token, with single sign-on | 90 days |
| A person's unscoped token, without single sign-on | Never expires, because it's how they sign in |
| `app2it login` through single sign-on | 12 hours |

People can ask for up to 366 days, or `never`. To set a maximum, which also rules out `never`:

```bash
APP2IT_ENV=prod scripts/configure.sh --token-max-lifetime 720h   # from 24h to 8784h; none removes it
```

- **It applies to new tokens.** Tokens that already exist keep the date they have, so review them:

  ```bash
  app2it admin tokens --attention        # never expire, or not used for 90 days
  app2it admin tokens revoke <id>
  ```

- **Without single sign-on, the maximum doesn't cover a person's unscoped token.** If the last administrator's token
  expired, nobody could issue a new one.
- **With single sign-on, keep one administrator token that still works if your identity provider doesn't.** The installer
  creates the first administrator's token without an expiry when no maximum is set. Store it like a root password.

## Teams from your identity provider

With [SCIM provisioning](scim.md), link a team to a
group your identity provider pushes. The team's members then follow the
group: adding someone to the group in Okta gives them the team's access,
and removing them takes it away. A linked team's members cannot be edited
in app2it.

In the console, open **Organizations → your organization → Teams**, then
**Link identity provider group** on the team. Select a pushed group and confirm.
Organization owners and platform admins can link and unlink teams. A group can
be linked to only one team. Unlinking restores the team's earlier manual
membership; project grants remain in place. The confirmation explains the access
change before it is applied.

```bash
app2it team link payments checkout "Checkout Engineers"   # the group's name in Okta
app2it team unlink payments checkout
```

Removing someone from an organization also removes them from its teams.
Every change above is in the audit log (`app2it admin audit`).
