---
title: Web console
description: Manage projects, deploys, access and administration in the browser.
sidebar:
  order: 9
---

The console is at `https://api.<platform domain>/console/`, on the same origin as the API. Sign in with your organization’s single sign-on. The page has no password form and nowhere to paste an API token. If single sign-on is not configured, it tells you to use the CLI.

The CLI is still how you set up the platform, recover access, push Git, and delete a project (`app2it projects delete <slug> --confirm <slug>`). Creating a project in the console does not upload source. Push that project the same way as in [Getting started](getting-started.md).

## Finding your way

- **Sidebar:** shows the current organization, your workspace pages (Projects, Organizations, Account) and, for platform administrators, the administration pages.
- **Project sections:** inside a project, the sidebar and the tabs under its name lead to its sections: Overview, Deployments, Logs, Previews, Environment, Database, Jobs, Access and Settings. Each section has its own address, so you can bookmark or share it.
- **Project header:** shows whether the project is live and whether its app is **Protected** by app2it sign-in or **Public**. It links to the live app and, for builders, to the Deployments tab to deploy.
- **Access tab:** **Console access** gives teams a role for managing the project. **App sign-in** controls who may use the deployed app: protect it, make it public (after a confirmation), and grant teams or users. Owners change both; other members see whether the app is protected. See [App2it sign-in](app-sign-in.md).
- **Out of service:** maintainers can start and end maintenance, and disable or enable the app, on the Settings tab, or on Access for a page. While an app is out of service, every section says so, with the reason. See [Maintenance and turning an app off](out-of-service.md).
- **Projects page:** shows each project's protection badge, latest deployment and status, how many projects you own against your allowance, and how many builds are running in the organization.
- **Pages:** choose **New page** to publish one HTML file. A page has three sections: Overview, where you publish a new version; Versions, which lists every attempt and restores an earlier one; and Access. See [Single pages](pages.md).
- **Jobs tab:** lists each scheduled job with its schedule, next run, time limit and last result, and the 25 most recent runs with their duration and why a run failed. Choose a job to see only its runs. Builders can run a job now. The page refreshes itself, more often while a job is running. See [Scheduled jobs](jobs.md). Below them are the project's tasks and the runs that people started, with who started each one and the app's answer as it arrives. Builders can start a task on the live app and cancel a run. See [One-off runs](one-off-runs.md).
- **Deploy checks:** a deployment's page lists each check's result: passed, failed (reported only), blocked or not run, with the file, line and rule of each finding, or the package, version, advisory and fixed version. It never shows the matched text. When checks stopped a deployment, platform administrators can override them for that deployment with a reason. See [Deploy checks](../operators/deploy-checks.md).
- **Package problems:** Overview shows a notice if the daily check found a serious problem in the live app's packages, with the version to update to. **Packages** under Production says when they were last checked. See [If your live app has a vulnerable package](README.md#if-your-live-app-has-a-vulnerable-package).
- **Recent activity:** a project's Overview lists its last 10 recorded actions, newest first: deployments, promotions and rollbacks, pushes, settings and environment changes, access grants, preview links, job runs and database credential reveals. Each entry shows who acted and when. Anyone who can view the project sees it. Environment values, client addresses and preview hosts are never shown.

## What you can do

The page shows an action only when this installation can perform it and your role allows it.

- **Viewer.** Read the project, deployments, the build log, the first page of runtime logs, and environment names. Secret values are shown as Hidden.
- **Builder.** Also deploy a commit or branch, deploy a release that receives no traffic and then promote it, and roll back. Rolling back pauses automatic deploys. Each of those asks you to confirm the project, and the button stays disabled until the server answers.
- **Maintainer.** Also pause automatic deploys and turn on verify-before-switch. When this installation provisions databases, a maintainer can reveal the connection URL. That reveal is audited. When a GitHub App is configured, a maintainer can manage that connection.
- **Owner.** Also grant a team a role on the project.
- **Organization owner.** Manage that organization’s teams, members, project grants, and service accounts. A membership your identity provider manages through SCIM is listed and cannot be edited here.
- **Platform administrator.** List users and every project, transfer a project to another active user, read the audit log, see builds that are still waiting and deployments that failed, and see which optional features this installation has configured.

A new personal token or service-account token is shown once. Reloading the page, and any later list, does not include the secret.

## Teams and identity provider groups

Open **Organizations**, select the organization, and find **Teams**. Organization
owners and platform administrators can create a team, then choose **Link identity
provider group**. Select a group already pushed through SCIM and confirm **Link
group**. If the list is empty, push a group from your identity provider first.

A linked team shows its group name and **Managed by your identity provider**.
Group membership controls the team's project access; manual member editing is
unavailable. Project grants are managed on the project's **Access** tab.

**Unlink group** restores the team's manually maintained membership from before
linking. Group members may lose access and earlier manual members may regain it;
review the confirmation before proceeding. The team's project grants stay in place.

## Features an installation may not have

If this installation does not provision databases, connect GitHub, mint private preview links, or run jobs, those actions are not on the page. The page says the feature is unavailable. It does not offer a control that would fail because the feature was never configured.

## Usage and limits

Organization owners and platform administrators see a **Usage & limits** summary on the organization page. Choose **View limits** to open the full page. To change a limit, choose **Edit** on its row; to give one member their own project limit, choose **Edit** on that member's row, and **Use per-member limit** removes it again. Five limits apply:

| Limit | Default | Counts |
|---|---|---|
| Projects in the organization | 100 (can be unlimited) | Projects in the organization that aren't deleted |
| Projects each member may own | 10 | Projects a member owns in this organization. Projects shared with them don't count. |
| Pages each member may own | 100 | Single pages, published with `app2it publish`. They don't count as projects. |
| Builds running at once | 5 (can be unlimited) | Builds and releases running in the organization |
| Builds at once per project | 2 | Builds running in one project |

- **Who sets limits:** a platform administrator sets the installation defaults (**Quota ceilings** in the admin navigation) and each organization's ceilings. Owners set lower limits within those ceilings, and can give one member their own project limit, up to the per-member ceiling. Leave a field blank to use the ceiling. Every change is recorded in the audit log.
- **When a limit is reached:** creating a project, or transferring one to an owner who is already at their limit, is refused with a message that names the limit.
- **Builds:** a build that would exceed a build limit waits in the queue, and the deployment says it is waiting for build capacity. Each project builds production and each preview branch separately, so a preview can build while production does. Releases still go out one at a time per project.
- **Lowering a limit** keeps existing projects and running builds; it only holds back new ones.

The CLI equivalents are `app2it org quota <org>` and `app2it admin quota`.
