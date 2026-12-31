# Preflight check and agent skill

**Status:** built for v0.5.0 (December 31, 2026). The maintainer asked for the rest of v0.5.0 to be finished and hasn't reviewed
this design separately.

An app that app2it can't run used to say so only after a push. `app2it check` says it before, and a skill tells AI coding agents to
run it.

## Decisions

| Question | Decision | Why |
|---|---|---|
| Whose rules does the check use? | The builder's own (`builder.Detect`), compiled into the CLI | A second list of rules would drift. It adds about 0.5 MB to the CLI |
| Does it run anything? | No. It reads files as data | People run it on code they haven't read |
| What does it look at? | The files at the top of the Git repository, or the project's root directory, wherever you run it | That is what a push builds |
| Files that aren't committed | It reads the working copy, and warns when changes or a deciding file aren't in Git | People run it before they commit |
| Does it need sign-in? | No. With a sign-in and a project, it also checks sign-in protection and `[build] secrets`. If the server doesn't answer, it says that only the files were checked | It should work before `init`, and offline |
| Exit status | Non-zero for a problem, zero with only warnings | An agent can act on it, and a guess never blocks anyone |
| `app2it init` | Shows the same findings and still creates the project | The folder may be nearly empty at that point |
| Where does the skill go? | `app2it skill install` writes one file to `.claude/skills/app2it/` and `.agents/skills/app2it/` | Those are the folders that [Claude Code](https://code.claude.com/docs/en/skills) and [Codex](https://learn.chatgpt.com/docs/build-skills) read (checked December 31, 2026). It comes with the CLI, so it matches the CLI's commands and needs no marketplace |
| The text in the agent guide | Removed. The skill is the only copy | Two copies would drift |

## What is a problem, and what is a warning

A problem always stops the deploy: an unsupported project or start command, an error in `app2it.toml`, a missing entry file when there is
no build step, a missing lockfile with pnpm or Yarn 2 and later, or a variable from `[build] secrets` that isn't set.

A warning may be fine: no lockfile with npm, uv or Yarn 1, no mention of `process.env.PORT`, a `listen` call on localhost, a package
that serves WebSockets (`ws` is also a client), a Python app (the administrator decides), uncommitted changes, and a public app.

## Limits

It can't tell whether the build passes, the app starts, or `/` answers. It doesn't scan for secrets or vulnerable packages. The deploy
does those.

## Tests

Automated tests cover each problem and warning, a monorepo, files that aren't in Git, a server that refuses or is away, and that the
skill names only commands that exist. The skill hasn't been tried with a live agent yet. The [test in the agent
guide](../users/agents.md#how-we-tested-this) was with earlier instructions.
