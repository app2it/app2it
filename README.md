# app2it

**The production home for AI-built internal tools.** People are building apps with AI. app2it takes
those apps from a laptop to a production address inside your own AWS account, behind the sign-in you
already use, where IT can see and govern them. There are no per-user fees.

- **Website:** https://www.app2it.com
- **Documentation:** https://www.app2it.com/docs/
- **Source:** https://github.com/app2it/app2it
- **License:** [Apache-2.0](LICENSE)
- **Security reports:** security@app2it.com (see [SECURITY.md](SECURITY.md)). Please don't open a public issue.

## What it does

- **Deploy from Git.** `git push app2it main`, or deploy from a GitHub repository. Each app gets
  `https://<project>.<your domain>`.
- **Runs in your AWS account.** Apps run on AWS Lambda Web Functions, with an optional Postgres
  database per project on Aurora Serverless v2. You install app2it with Terraform; nothing is hosted
  by us.
- **Behind your sign-in.** Single sign-on with OpenID Connect (Okta and others) and SCIM provisioning.
  Apps can require app2it sign-in and see who the user is and their role.
- **Governed.** Organizations, teams and project roles; deploy checks for secrets, sign-in and
  ownership; quotas; an audit log; and an inventory of every app.
- **Observable.** Live build and app logs, platform health and usage.

## Documentation

| For | Start here |
|---|---|
| Evaluating app2it | [Evaluate](https://www.app2it.com/docs/evaluate/what-it-is/): what it is, costs, how it compares |
| People deploying apps (builders) | [Users](https://www.app2it.com/docs/users/): first deploy, databases, environment, sign-in |
| Installing and running it | [Administrators](https://www.app2it.com/docs/administrators/): install, SSO, SCIM, access, upgrades |
| Security reviewers | [Security](https://www.app2it.com/security/): isolation, sign-in, permissions, audit, ISO 27001 mapping |

The same guides are in this repository under [`docs/`](docs/), and the site is built from them.

## Status

app2it runs on a reference installation and a demo installation, both in AWS. It hasn't had a
versioned public release yet: [CHANGELOG.md](CHANGELOG.md) and the
[releases page](https://github.com/app2it/app2it/releases) will show the first one. Expect changes
before 1.0.

## Repository layout

| Path | Contents |
|---|---|
| `cmd/app2it` | The CLI |
| `cmd/control-plane`, `cmd/git-server` | The API, console and Git server that run on the control-plane host |
| `pkg/` | The platform: API, store, builder, deployer, router, database provisioner, SSO and SCIM |
| `web/` | The web console |
| `sdk/node` | The Node SDK for app2it sign-in in hosted apps |
| `infra/` | Terraform for the installation and the installer's AWS permissions |
| `scripts/` | Install, upgrade, release and test scripts |
| `docs/` | The guides, plus research and design notes |

Design decisions, with their reasons, are in [`DECISIONS.md`](DECISIONS.md). Code comments refer to
them by number, for example D17.

## Working on app2it

Setup, the container runtime (Apple `container` on macOS, Docker or Podman elsewhere), running the
services locally and the test suite are in [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md). Before
sending a change, run:

```bash
make test
make build
```

To contribute, see [CONTRIBUTING.md](CONTRIBUTING.md).
