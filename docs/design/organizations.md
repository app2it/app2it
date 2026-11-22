# Organizations, teams and roles (V2 E2)

Status: **decided by recommendation** (October 15, 2026; DECISIONS.md D36).
The user asked for the roadmap to continue without stopping for approval;
these choices can be revised before V2 is merged.

## Model

```
installation
 ├─ platform admins (users.is_admin)          everything, everywhere
 └─ organizations                             e.g. "default", "payments"
     ├─ members: owner | member               owners manage the organization
     ├─ teams                                 e.g. "checkout"
     │   ├─ members (or a linked SCIM group: membership managed by the IdP)
     │   └─ grants: project → maintainer | developer | viewer
     └─ projects                              each belongs to one organization
```

- **Organizations** are business units inside one installation. Every
  project belongs to exactly one. A migration creates `default`, puts every
  existing user in it and moves every existing project into it. New users
  (admin-created or provisioned) join `default` as members, so today's
  behavior, where anyone may create a project, is kept.
- **Org roles:** `owner` manages the organization's members, teams and
  grants and has the owner role on all its projects; `member` may create
  projects in it and sees only what teams grant.
- **Teams** belong to one organization and are named by slug within it. A
  team may be **linked to a SCIM group**: its members are then exactly the
  group's, managed by the identity provider, and cannot be edited in appit.
- **Grants** give a team a role on a project of the same organization.
- The project's **owner** (its creator, or whoever it was transferred to)
  keeps the owner role, so single-owner projects keep working.

## Project roles

| Action | viewer | developer | maintainer | owner |
|---|---|---|---|---|
| See the project, deployments, logs, env keys, database info | ✓ | ✓ | ✓ | ✓ |
| `git clone` / fetch | ✓ | ✓ | ✓ | ✓ |
| `git push`, deploy, rollback, set or unset env variables | | ✓ | ✓ | ✓ |
| Auto-deploy setting, create or destroy the database, read its URL | | | ✓ | ✓ |
| Grant or revoke team access to the project | | | | ✓ |

A user's role on a project is the highest of: platform admin (owner), org
owner (owner), project owner (owner), and the grants of every team they are
in. No role means the project does not exist for them (404, as today).

## API and CLI

All changes are audited (in the same transaction as the change, D31).

| What | API | CLI |
|---|---|---|
| Organizations (admins create) | `GET/POST /api/orgs`, `GET /api/orgs/{org}` | `app2it orgs`, `app2it org create/show` |
| Org members (org owners) | `PUT/DELETE /api/orgs/{org}/members/{user}` | `app2it org add-member/remove-member` |
| Teams (org owners) | `GET/POST /api/orgs/{org}/teams`, `DELETE …/teams/{team}` | `app2it teams [--org]`, `app2it team create/delete` |
| Team members | `PUT/DELETE …/teams/{team}/members/{user}` | `app2it team add/remove` |
| Link a team to a SCIM group | `PUT/DELETE …/teams/{team}/scim-group` | `app2it team link/unlink` |
| Project access (project owners) | `GET /api/projects/{slug}/access`, `PUT/DELETE …/access/{team}` | `app2it access`, `app2it access grant/revoke` |
| Create a project in an organization | `POST /api/projects` with `org` | `app2it init --org` |

## Not in this step

Per-organization quotas (E5) and UIs (E6). Scoped tokens and service
accounts followed in D37.
