---
title: Administrators
description: Guides for the platform team that installs and runs app2it.
sidebar:
  order: 0
---

These guides are for the platform team that installs and runs app2it in its AWS account.

| Task | Guide |
|---|---|
| Install it in your account | [Installing app2it](install.md) |
| Decide what the installer and controller may do | [AWS permissions](aws-permissions.md) |
| Connect single sign-on | [Single sign-on](sso.md) |
| Provision accounts and teams from your identity provider | [SCIM provisioning](scim.md) |
| Manage accounts, and read the audit log | [Managing users](users.md) |
| Set up organizations, teams and CI tokens | [Organizations, teams and access](access.md) |
| Choose the deploy checks | [Deploy checks](deploy-checks.md) |
| Allow Python apps | [Preview runtimes](preview-runtimes.md) |
| Connect GitHub | [GitHub integration](github.md) |
| Run each build in its own VM, with nothing to manage | [CodeBuild builds](builds-codebuild.md) |
| Run builds on disposable EC2 instances | [Disposable EC2 builds](builds.md) |
| Watch platform health | [Platform health](health.md) |
| See every app, its owner, sign-in and checks | [App inventory](app-inventory.md) |
| Turn an app off without deleting it | [Turn an app off](app-inventory.md#turn-an-app-off) |
| See usage and cost | [Usage analytics](usage-analytics.md) |
| Verify, apply and roll back releases | [Releases](releases.md) |
| See deleted projects, and remove their backups | [Deleted projects](deleted-projects.md) |
| Choose encryption keys, and manage preview links | [Security settings](security.md) |

For people who deploy apps, see [the user guides](../users/README.md). For how it all fits together, see [Architecture](../evaluate/architecture.md).
