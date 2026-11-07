# Organizations, teams and access

Who can do what with a project. Design: [organizations.md](../design/organizations.md),
DECISIONS.md D36.

## How access works

- Every project belongs to an **organization**. Everyone starts in
  `default`, and new users (admin-created or provisioned) join it, so anyone
  can create projects there.
- A project's **owner** (its creator, or whoever it was transferred to) can
  do everything with it, including granting access.
- **Organization owners** own every project in their organization and manage
  its members and teams. Platform admins can do everything everywhere.
- **Teams** get a role on projects of their organization:

| Role | Can |
|---|---|
| viewer | see the project, deployments, logs, environment keys and database info; `git clone` |
| builder (formerly developer; the old name still works in commands) | everything a viewer can, plus `git push`, deploy and roll back, set and unset environment variables |
| maintainer | everything a builder can, plus change settings (auto-deploy), create or destroy the database, read its connection URL |

Being in the same organization grants nothing by itself. Without a role, a
project does not exist for you (404). With too low a role, appit says which
role is needed (403).

## Setting it up

```bash
# Platform admin: create an organization and its first owner.
appit org create payments --name "Payments"
appit org add payments lead@example.com --owner

# Organization owner: members and teams.
appit org add payments dev@example.com
appit team create payments checkout
appit team add payments checkout dev@example.com
appit org show payments

# Project owner: create the project in the organization, then grant teams.
appit init --org payments
appit access grant checkout builder
appit access                    # who has access
appit access revoke checkout

# Anyone: what can I reach?
appit projects
appit orgs
```

## Tokens for CI

Pipelines should not use a person's token. Two options (DECISIONS.md D37):

- **Scoped personal tokens:** `appit tokens create ci --project pay-api
  --role builder --expires 720h`. The token can only reach those projects,
  at most with that role, and expires.
- **Service accounts:** non-human members of one organization, created by its
  owners. They never sign in with single sign-on and provisioning ignores
  them; they get roles through teams like people do.

```bash
appit sa create payments ci
appit team add payments deployers ci.payments@service.invalid
appit access grant deployers builder --project pay-api
appit sa token payments ci --project pay-api --role builder --expires 2160h
appit sa list payments
appit sa delete payments ci          # its tokens stop working
```

A token's scope only ever narrows: a service account can do no more than its
teams allow, and a scoped token no more than its scope allows. Scoped tokens
cannot create tokens, change access, or reach organization and admin
endpoints.

## Teams from your identity provider

With [SCIM provisioning](sso.md#provisioning-with-scim), link a team to a
group your identity provider pushes. The team's members then follow the
group: adding someone to the group in Okta gives them the team's access,
and removing them takes it away. A linked team's members cannot be edited
in appit.

In the console, open **Organizations → your organization → Teams**, then
**Link identity provider group** on the team. Select a pushed group and confirm.
Organization owners and platform admins can link and unlink teams. A group can
be linked to only one team. Unlinking restores the team's earlier manual
membership; project grants remain in place. The confirmation explains the access
change before it is applied.

```bash
appit team link payments checkout "Checkout Engineers"   # the group's name in Okta
appit team unlink payments checkout
```

Removing someone from an organization also removes them from its teams.
Every change above is in the audit log (`appit admin audit`).
