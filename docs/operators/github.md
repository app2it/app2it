---
title: GitHub integration
description: Set up the GitHub App so projects can deploy from GitHub.
sidebar:
  order: 8
---

Projects can deploy from a GitHub repository instead of `git push app2it`
. app2it uses one **GitHub App** per installation:

- A push to the connected repository's default branch deploys it (or queues it
  for `app2it promote` with verify-first); other branches get private previews,
  and deleting a branch removes its preview.
- app2it posts a commit status per deploy (`app2it`, `app2it/next`,
  `app2it/preview`) and keeps one comment on each open pull request naming the
  preview host. The comment never contains a signed link.
- app2it fetches the pushed commit into its own repository with a short-lived
  installation token, then builds it as usual. While a project is connected,
  `git push app2it` is refused.
- Pull requests from forks get no preview: their pushes do not reach the
  connected repository.

GitHub Enterprise Server works the same way with `--github-api-url` and
`--github-web-url`.

## Register the App

In GitHub: **Settings → Developer settings → GitHub Apps → New GitHub App**
(under your organization's settings for an organization-owned App).

| Field | Value |
|---|---|
| Homepage URL | `https://api.<domain>` |
| Webhook URL | `https://api.<domain>/webhooks/github` |
| Webhook secret | 32+ random characters, e.g. `openssl rand -hex 32`; keep it in a file |
| Repository permissions | **Contents: Read**, **Metadata: Read**, **Commit statuses: Read and write**, **Pull requests: Read and write** |
| Subscribe to events | **Push**, **Pull request** |
| Where can it be installed | Only on this account |

After creating it:

1. Note the **App ID** at the top of the **General** tab. app2it needs the App
   ID, not the Client ID.
2. Scroll to **Private keys** and click **Generate a private key**. GitHub
   creates the key; the browser downloads `<app-name>.<date>.private-key.pem`
   (there is no command for this step). Move it somewhere private and
   `chmod 600` it.
3. Create the webhook secret yourself, e.g.
   `openssl rand -hex 32 > webhook-secret.txt`, and paste the same value into
   the App's **Webhook secret** field.
4. **Install App → your account → Only select repositories**, and pick the
   repositories app2it should deploy. Connecting a project to a repository the
   App is not installed on fails with "not installed".

## Configure app2it

On the host-config machine, with the files from above:

```bash
. scripts/tf-env.sh      # with APP2IT_ENV=<env>; provides tf_out
tf_out control_plane_env | go run ./cmd/host-config \
  --secret-id "$(tf_out control_plane_config_secret_arn)" \
  --public-url "$(tf_out control_plane_public_url)" \
  --log-ingest-secret "$(tf_out log_ingest_secret_arn)" \
  --admin-email <bootstrap admin email> \
  --github-app-id 123456 \
  --github-app-key-file ./app2it.private-key.pem \
  --github-webhook-secret-file ./webhook-secret.txt
# Reinstall the running release so the daemons read the new settings:
scripts/upgrade-control-plane.sh <release sha256> <installer sha256>
```

- Always pass `--log-ingest-secret`, or log forwarding loses its token.
- `--admin-email` is required until the bootstrap admin is retired
  (`--retire-bootstrap-admin`); pass the email already configured. Without it
  host-config stops with "a bootstrap admin email is required".
- The release digests are the ones in `<env>.tfvars`
  (`control_plane_release_digest`, `control_plane_installer_digest`).
- The control-plane journal confirms the result:
  `GitHub App <id> enabled (https://github.com)`.

Later runs keep the GitHub settings unless you pass new ones or
`--disable-github`. The key is stored base64-encoded in the host configuration
secret, next to the other control-plane credentials, and is never sent to the
git server or to apps. Delete the local `.pem` and secret files afterwards.

The load balancer, or CloudFront in a small installation, forwards only `POST /webhooks/github` for this; deliveries
without a valid `X-Hub-Signature-256` are refused.

## Connect a project

A maintainer of the project runs:

```bash
app2it github connect acme/shop
app2it github                  # show the connection
app2it github disconnect       # back to git push app2it
```

Connecting checks that the App is installed on the repository, and that the
repository's `app2it.toml` names the project on its default branch
([the lines to add](../users/github.md)). The App sees every repository it is
installed on, so this is what shows that the person may use this one. It is
recorded as `github.connect` in the audit log.

**Review older connections.** Before v0.3.0, connecting checked only that the
App was installed. Those connections keep working. List them with
`app2it admin apps --attention`, or in the console's app inventory: "GitHub
repository … hasn't named this project". For each one, ask a maintainer to add
the lines and connect again, or disconnect it. Pushes delivered by GitHub appear in the
audit log as `git.push` with source `github` and actor `github:<login>`.

## Checking the App without app2it

`pkg/github` can be exercised directly: `github.NewApp(id, key, "")` then
`Installation(ctx, "owner/repo")` and `Token(ctx, id)` confirm the key, the App
ID and the installation before any app2it configuration changes. Your personal
`gh` token cannot list an App's installations (GitHub requires an App
token for that).

## Troubleshooting

- **Recent Deliveries** on the App's settings page shows each webhook and
  app2it's response (202 when accepted).
- The control-plane journal logs each delivery's outcome:
  `[github] delivery <id>: <project> <branch>: ...`.
- `401 invalid signature`: the webhook secret on GitHub and in app2it differ.
- `not installed` when connecting: install the App on that repository.
- `has to name this project first`: add the lines in the message to the file it
  names, on the repository's default branch.
