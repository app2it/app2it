---
title: Isolation
description: How apps are kept apart at runtime, how builds differ, and where apps share resources.
sidebar:
  order: 2
---

Apps run on AWS Lambda Web Functions, and builds run somewhere else, with different isolation. Most AI-built code risk sits in those two places.

## Running apps

[AWS documents](https://aws.amazon.com/lambda/faqs/) that every Lambda execution environment runs inside a dedicated Firecracker microVM, and that environments share no kernel or memory. That isolation comes from AWS, not from app2it. Concurrent requests to one app share that app's environment.

app2it adds these separations on top:

| Layer | Separation |
|---|---|
| Function | One Web Function per project |
| Database | One database and role per project, with a connection limit, on a shared Aurora cluster or Postgres instance. Tenant TLS is verified |
| Cookies | Each app's sign-in cookie is bound to its host, so it doesn't open another app |
| Credentials | The edge removes app2it's cookies before a request reaches an app, and strips forged identity headers |
| Token | The identity token an app receives is scoped to that project |
| Network | Direct requests to a function's origin that aren't signed are refused |

## Single pages

A [page](../users/pages.md) is one HTML file in a private S3 bucket. Nothing runs on a server.

- **Each page has its own address,** so browsers keep its data and sign-in apart from every other page and app. A page's scripts can't read the sign-in cookie.
- **CloudFront checks sign-in before it reads the file,** in the same way as for an app. The bucket lets only this installation's app distribution read, and only each page's live file, so earlier versions can't be reached from the internet.
- **A visitor can't choose which file is read.** The edge function builds the path from the route store, and removes the query string and cookies.
- **Treat a page as untrusted code.** Its scripts run in the visitor's browser and can load scripts or send data to any site, as an app's can.
- **Views aren't recorded one by one.** The audit log has sign-ins, access changes, and who published each version.

## The runtime role

**Each app runs with its own AWS role,** which can only write that app's logs. The control plane creates it under a permissions boundary that it can't change, and removes it when the project is deleted. This has been tested on AWS: an app that tried to write to another app's logs was refused.

An administrator whose AWS account doesn't allow the control plane to create roles can turn this off. Then all apps share one role, and one app could write to another app's log group.

## Builds

Builds run untrusted code, so they have their own rules. Their isolation depends on which executor you choose.

| Aspect | CodeBuild (new installations) | Containers (installations from v0.1.0) | Disposable EC2 (optional) |
|---|---|---|---|
| Where | A new CodeBuild MicroVM per build, outside your VPC | Docker on the control-plane host | A new EC2 instance per build, terminated afterward |
| Privileges | Unprivileged user in a private network inside the VM. The VM has a role that can only write build logs, and build steps are blocked from reaching it | Unprivileged user, all capabilities dropped, no new privileges, CPU, memory and process limits | No instance profile or platform AWS credentials |
| Network | Credentials, metadata and private addresses are blocked. Public addresses are open | Firewall blocks instance metadata, the VPC and host ports. Public addresses are open | Only through a filtering proxy that allows named registries |
| Shared with other builds | Nothing | The host's kernel | Nothing |

**Containers share the host's kernel with the control plane.** If your installation uses them and that isn't acceptable, turn on [CodeBuild](../operators/builds-codebuild.md) or [disposable EC2](../operators/builds.md) builds.

**CodeBuild builds are new.** Our acceptance test in December 2026 ran a build that tried to escape: it couldn't reach the VM's credentials, its metadata, other processes or private addresses. Nobody outside the project has reviewed this. If a build broke out of its unprivileged user, it would still be inside a VM used once, whose role can only write build logs. AWS's own credentials for the VM would also be in reach.

**Disposable EC2 builds** passed an acceptance test, which found metadata blocked, no credentials or direct egress, and no route to the controller, Aurora or Secrets Manager. A timeout, full disk and controller restart each failed cleanly and left nothing running. Build guests can still resolve public DNS, so add DNS Firewall if you need that closed.

Builds don't receive `DATABASE_URL`, and with every executor they can't reach the database. They do receive settings you deliberately supply to a build.

## The control-plane host

- It sits in a private subnet with no public IP, and access goes through Session Manager.
- IMDSv2 is required, with a hop limit of 1.
- The Git server runs as a separate unprivileged user.
- The load balancer allows only a list of paths, and answers 404 for internal ones. A small installation has none: CloudFront applies the same list and reaches the server over a private connection.
- Configuration files are readable only by root, and releases are verified by checksum.
