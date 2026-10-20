# Web console

The console is at `https://api.<platform domain>/console/`, on the same origin as the API. Sign in with your organization’s single sign-on. The page has no password form and nowhere to paste an API token. If single sign-on is not configured, it tells you to use the CLI.

The CLI is still how you set up the platform, recover access, push Git, and delete a project (`appit projects delete <slug> --confirm <slug>`). Creating a project in the console does not upload source. Push that project the same way as in [Getting started](getting-started.md).

## What you can do

The page shows an action only when this installation can perform it and your role allows it.

- **Viewer.** Read the project, deployments, the build log, the first page of runtime logs, and environment names. Secret values are shown as Hidden.
- **Developer.** Also deploy a commit or branch, deploy a release that receives no traffic and then promote it, and roll back. Rolling back pauses automatic deploys. Each of those asks you to confirm the project, and the button stays disabled until the server answers.
- **Maintainer.** Also pause automatic deploys and turn on verify-before-switch. When this installation provisions databases, a maintainer can reveal the connection URL. That reveal is audited. When a GitHub App is configured, a maintainer can manage that connection.
- **Owner.** Also grant a team a role on the project.
- **Organization owner.** Manage that organization’s teams, members, project grants, and service accounts. A membership your identity provider manages through SCIM is listed and cannot be edited here.
- **Platform administrator.** List users and every project, transfer a project to another active user, read the audit log, see builds that are still waiting and deployments that failed, and see which optional features this installation has configured.

A new personal token or service-account token is shown once. Reloading the page, and any later list, does not include the secret.

## Features an installation may not have

If this installation does not provision databases, connect GitHub, mint private preview links, or run jobs, those actions are not on the page. The page says the feature is unavailable. It does not offer a control that would fail because the feature was never configured.

The console does not offer quota controls. Project-count and concurrent-build limits are not advertised as enforced until their numeric defaults and inheritance are recorded.
