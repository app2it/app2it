# Configuration

Project settings travel with the project, not with a single deploy. Changing them does not affect the app that is already live. Run `appit deploy` after a change. Most commands accept `--project <slug>`. From a checkout whose `appit` remote points at the project, you can leave it off. `APPIT_PROJECT` is the other way to choose a project.

## Environment variables

```bash
appit env set API_BASE=https://example.com
appit env set --secret STRIPE_KEY          # prompts, so the value stays out of shell history
appit env list                              # secret values are hidden
appit env unset API_BASE
```

`list` is also `ls`. `unset` is also `rm`.

A secret is write-only. After `set --secret`, the platform will show the name and never the value. The running function still receives it.

Names are letters, digits, and underscores, and cannot start with a digit. Limits are 128 characters for a name, 32 KiB for a value, 200 variables, and 64 KiB across all values. A batch is checked as a whole. One bad entry writes nothing.

`PORT` is reserved. The platform sets it to `3000`. Names that start with `AWS_` are reserved for Lambda. `NODE_ENV` is set to `production` for you. Set it yourself only when you want a different value. That value replaces the default.

On the hosted platform, a managed database also sets `NODE_EXTRA_CA_CERTS` and `PGSSLROOTCERT`. Leave them unset unless you are supplying your own trust bundle. See [Databases](databases.md).

## When a push deploys

Auto-deploy is on by default. A push to `main` builds and releases.

```bash
appit auto-deploy          # print the current setting
appit auto-deploy off      # pushes store commits; nothing goes live
appit auto-deploy on
```

With auto-deploy off, the push reply tells you to run `appit deploy <sha>`. `appit deploy` always deploys the commit you name, including when auto-deploy is off. Use that after `appit env set`, after `appit db create`, and to roll back.

Pushing a branch other than `main` never auto-deploys. `appit deploy <branch>` releases a branch you have already pushed.

If several pushes queue up, the platform builds the newest push and marks the older queued pushes `SKIPPED`. A deploy you started with `appit deploy` is not skipped that way.

## Tokens

The token from `appit login` is the one git uses. Create a separate token for CI or a second computer, and revoke it when that use is over.

```bash
appit tokens list
appit tokens create ci
appit tokens revoke <id>
```

In CI, export the token instead of writing the credentials file:

```bash
export APPIT_API_URL=https://api.apps.example.com
export APPIT_TOKEN=appit_...
appit deploy --wait
```

Git still needs the credential helper, or a username (any value) and the token as the password, on that machine.
