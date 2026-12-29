---
title: Architecture
description: What runs where in your AWS account, the boundaries between the parts, how a deploy flows through them, and what depends on the control-plane host.
tableOfContents: false
sidebar:
  order: 2
---

Everything runs in one AWS account you own. There's no service run by anyone else behind it, and no telemetry. app2it ties together AWS services you may already use, CloudFront, Lambda Web Functions, Aurora, S3 and KMS, so builders get one command and IT gets one place to look.

[![Architecture diagram. Outside your AWS account: builders and agents, your identity provider, people using apps, and package registries. Inside it: a global edge with CloudFront and Route 53, and a Region holding a VPC, with the load balancer and NAT gateway in public subnets and the control-plane host, Aurora, a network connector and a Secrets Manager endpoint in private subnets. Lambda Web Functions, S3, Secrets Manager with KMS, and CloudWatch Logs run beside the VPC.](images/architecture.svg)](images/architecture.svg)

Select the diagram to open it full size.

## The numbered paths

| # | From | To | What travels, and how it's protected |
|---|---|---|---|
| 1 | People using apps | CloudFront | Every app request, over HTTPS at `<project>.<your domain>` |
| 2 | CloudFront | Lambda Web Functions | Requests signed by CloudFront, which is the only caller each function accepts |
| 3 | Builders and agents | Load balancer | `git push`, the CLI and the console, over HTTPS with a token or a sign-in session |
| 4 | CloudFront | Load balancer | App sign-in steps, which the control plane handles |
| 5 | Your identity provider | Load balancer | SCIM provisioning. Browser sign-in goes to the provider and back |
| 6 | Load balancer | Control plane | Only allow-listed paths. Internal paths answer 404 |
| 7 | Control plane | AWS services | Deploys, bundles, settings, keys and logs, through AWS APIs |
| 8 | Lambda Web Functions | Aurora | App queries, through a network connector into the private subnets, over TLS |
| 9 | NAT gateway | The internet | Outbound only: package registries for builds, GitHub, public vulnerability data, and calls to your identity provider |

## Boundaries

| Boundary | What it separates |
|---|---|
| Your AWS account | Everything app2it runs. Nothing goes to a vendor |
| Public subnets | Only the load balancer and the NAT gateway. Nothing in them runs app2it code |
| Private subnets | The control-plane host and Aurora, with no public IP addresses |
| Security groups | The load balancer reaches only the host's API and Git ports. Only the host and apps reach the database |
| The edge | CloudFront answers for every app address, so a function can't be called directly |
| Each project | Its own function, endpoints, database, database role, and runtime role |

## The AWS services, and what each is for

| Service | Role in app2it |
|---|---|
| CloudFront | One wildcard distribution for every app address. A small edge function looks the project up in a KeyValueStore, checks sign-in for protected apps, and forwards a signed request to the project's function |
| Route 53 and ACM | DNS for `*.<your domain>` and `api.<your domain>`, and their certificates |
| Application Load Balancer and AWS WAF | The way in to the API, Git and console, with rate limits and an IP reputation list |
| AWS WAF for apps | A rate limit, an IP reputation list and rules against known exploits, in front of every app. Can be turned off |
| EC2 | One control-plane host, managed through Session Manager |
| Lambda Web Functions | Each app's runtime, with a live endpoint, a private next endpoint and one endpoint per preview |
| Aurora Serverless v2 PostgreSQL | Platform data, and one database per project that wants one |
| S3 | Versioned build bundles and repository backups |
| Secrets Manager and KMS | Host settings, generated credentials and customer-managed encryption keys |
| CloudWatch Logs | App and build logs, and the exported audit log |
| A forwarder Lambda | Sends app logs back to the control plane, for the live log stream |

## Inside the control-plane host

| Part | Does |
|---|---|
| API, console and CLI endpoints | Everything builders and admins do, with a bearer token or a sign-in session |
| Sign-in, access rules and audit | Single sign-on, SCIM, roles, app grants, and the append-only audit log |
| Git server | Receives pushes over HTTPS, as a separate unprivileged user, and backs repositories up to S3 |
| Deploy checks and builds | Runs the four checks, then builds in a CodeBuild MicroVM. Builds can use a restricted container on the host or a disposable EC2 instance instead |
| Jobs, health and logs | Calls apps on their schedules, checks the platform's own health, and streams logs to the CLI and console |

## What happens on a deploy

[![Sequence diagram of a deploy, across the builder or agent, the Git server, the control plane, a build VM, S3, Lambda Web Functions, CloudFront and people using the app. The steps are described in the list below.](images/deploy-sequence.svg)](images/deploy-sequence.svg)

Select the diagram to open it full size.

1. **Push.** A builder or agent runs `git push app2it main` over HTTPS with their token. `app2it deploy` and a push to a connected GitHub repository work too.
2. **Queue.** The Git server tells the control plane about the new commit, and a deployment is queued.
3. **Check.** The control plane runs the [deploy checks](/docs/security/checks/) before any of the app's code. In block mode, a failure stops here.
4. **Build.** An isolated VM or container installs dependencies and runs the app's build. It has no capabilities, its network is restricted, and it can't reach the database.
5. **Package.** The control plane checks what came back and packages a bundle.
6. **Upload.** The bundle goes to S3.
7. **Create.** Lambda gets a new revision, with the project's settings and database URL, behind the private next endpoint.
8. **Warm.** One request is sent to the next host. Its cold-start time is recorded, and a release that fails to start never reaches anyone.
9. **Switch.** The live endpoint moves to the new revision. The previous revision stays, so a rollback needs no rebuild.
10. **Route.** On a project's first deploy, the control plane adds its address to CloudFront's routes.
11. **Serve.** People's requests now reach the new release.
12. **Watch.** The builder sees all of this as a live log stream, ending with the address and timing.

## What happens on a request

1. A visitor opens `https://<project>.<your domain>`, and CloudFront runs the edge function.
2. The function looks the project up. An unknown address gets a 404.
3. For a protected app, it checks the visitor's sign-in cookie, which is sealed and bound to that one host. Without a valid cookie, the visitor goes to sign in through your identity provider and comes back.
4. The function removes app2it's cookies and any forged identity headers, and forwards a signed request.
5. The app receives the request, with a signed identity token for protected apps. The token lasts at most 15 minutes and renews silently.

## What depends on the host

By design, live apps are served by Lambda and CloudFront, not the control-plane host. These all depend on the host:

- Sign-in, and renewing a sign-in that's expiring
- Deploys, builds, previews and rollback
- The console, API and CLI
- Scheduled jobs, which pause while it's down
- The live log stream

**We haven't tested a host outage,** so treat this as the design, not a measured result. There's one host per install, with no high availability yet. Point your monitoring at its `/readyz` address, because app2it doesn't send alerts itself.

## Single-tenant by design

Each install serves one organization. Inside it, organizations, teams and project roles separate who can manage what. For how apps and builds are kept apart, see [isolation](/docs/security/isolation/).
