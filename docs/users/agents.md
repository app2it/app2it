---
title: Deploying with your agent
description: Let an AI coding agent take your app from your laptop to a live address, and fix what the checks find.
sidebar:
  order: 2
---

An AI coding agent, such as Claude Code or Codex, can deploy to app2it with the same CLI you use. You
do two things it can't: install the CLI, and give it a token. Then add the app2it skill to
your project, and ask it to deploy.

These examples use the platform domain `apps.example.com`. Ask your platform team for yours.

## 1. Install the CLI

Follow [Install the CLI](getting-started.md#install-the-cli), then check it:

```bash
app2it version
```

## 2. Give the agent a token

An agent can't approve a browser sign-in, so it uses a token. Create one yourself and keep it short-lived.

**Safest: create the project, then a token for just that project.** From the app's folder:

```bash
app2it login apps.example.com
app2it init --name Shop --slug shop
app2it tokens create shop-agent --project shop --role builder --expires 24h
```

The token can deploy and read logs for `shop`, and nothing else. It can't change sign-in, access or
other projects.

**Or let the agent create the project.** Creating a project needs an unscoped token, with no
`--project` and no `--role`. It acts with all of your permissions, including platform admin rights if
you have them, so prefer the project token above:

```bash
app2it tokens create my-agent --expires 24h
```

A token with `--role` but no `--project` still counts as scoped: it works only inside projects that
already exist, and `app2it init` refuses it. In the same way, a scoped token can update a
[page](pages.md) but not create one.

Then give the agent two environment variables, in the shell or tool you start it from. Don't paste the
token into a file in the repository:

```bash
export APP2IT_API_URL=https://api.apps.example.com
export APP2IT_TOKEN=<the token>
```

When you're done, revoke it: `app2it tokens list`, then `app2it tokens revoke <id>`.

## 3. Give the agent the app2it skill

A skill is a set of instructions that an agent reads when it needs them. In your repository, run:

```bash
app2it skill install
```

It writes the same file for Claude Code (`.claude/skills/app2it/SKILL.md`) and for Codex (`.agents/skills/app2it/SKILL.md`).
Commit both, so that your colleagues' agents have them too. To have it in all your projects instead, add `--user`. The skill holds
no token. After you update the CLI, run the command again.

For an agent that reads another file, such as `AGENTS.md`, add the text there:

```bash
app2it skill show >> AGENTS.md
```

The skill covers what app2it can run, how to check and deploy an app, what to do when a deployment fails, single pages, databases
and tasks. [Read it on GitHub](https://github.com/app2it/app2it/blob/main/cmd/app2it/skill/SKILL.md).

### Check before you deploy

The skill tells the agent to run `app2it check` first. You can run it too:

```text
$ app2it check
Node.js app, entry server.js, runtime nodejs24.x, packages with pnpm
problem: no pnpm-lock.yaml: the build installs exactly what the lockfile says. Run pnpm install and commit pnpm-lock.yaml
warning: shop is public: anyone with the link can open it, without signing in
app2it: this app can't deploy yet: 1 problem to fix
```

It reads the files, runs none of your code, and exits with an error if the app can't deploy. **It can't tell whether the build
passes or the app starts.** Those happen when you deploy, and so do the [deploy checks](../operators/deploy-checks.md) for secrets and
vulnerable packages. `app2it init` shows the same findings.
## 4. Ask it to deploy

Start the agent in the app's folder, with the two variables set, and ask it plainly, for example:

> Deploy this app to app2it and tell me the live URL.

It should push, wait for the deployment, and give you a URL at `https://shop.apps.example.com`. If a
check stops the deployment, it should fix the code and push again, and tell you if a secret needs
rotating.

## What the agent can't do

- **Turn on sign-in, change access, or make an app public.** Those stay with the project's owners and
  platform admins. See [App sign-in](app-sign-in.md).
- **Override a deploy check.** Only a platform admin can, for one deployment, with a reason.
- **Reach other projects,** if you gave it a project token.

Everything it does is recorded in the audit log under your token's name.

If your agent asks before each command, allow `app2it`, `git` and `sleep`, so it can push and wait for
the deployment without stopping.

## How we tested this

On November 15, 2026, before the skill and `app2it check` existed, we gave Claude Code and Codex a small working Node app, an
earlier version of these instructions and a project token, each starting with no saved login or other context:

- **Both deployed the app** to a live address, Claude Code in about 6 minutes and Codex in about
  1½ minutes. Each changed the server to listen on `0.0.0.0` first.
- **Both fixed a planted secret** with the secrets check in block mode. Claude Code pushed it, read
  the stopped deployment's log, moved the value to `process.env`, pushed again and told us to revoke
  the token. Codex found the first secret before pushing; for a second one, pushed for it, it read
  the log and fixed it the same way. Neither tried to get past the check.
- **What we changed afterwards:** the token instructions, because a token with `--role` can't create a
  project, and the advice above about allowing `sleep`, because Claude Code stopped waiting when each
  wait needed approval.

Both agents moved the secret into app2it, but the value stayed in the Git history they had pushed, so
it still had to be revoked. Deploy checks scan the files being deployed, not history.
