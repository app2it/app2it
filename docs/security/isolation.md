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
| Database | One database and role per project, with a connection limit, on a shared Aurora cluster. Tenant TLS is verified |
| Cookies | Each app's sign-in cookie is bound to its host, so it doesn't open another app |
| Credentials | The edge removes app2it's cookies before a request reaches an app, and strips forged identity headers |
| Token | The identity token an app receives is scoped to that project |
| Network | Direct requests to a function's origin that aren't signed are refused |

## The runtime role

By default, all functions in an install share one execution role, so one app could write to another app's log group.

**Per-project runtime roles close that gap** and limit each app to its own logs. They're opt-in, and they apply when a project is next deployed. They've been tested on temporary AWS installs. Our own development install doesn't use them.

## Builds

Builds run untrusted code, so they have their own rules. Their isolation depends on which executor you choose.

| Aspect | Containers (default) | Disposable EC2 (optional) |
|---|---|---|
| Where | Docker on the control-plane host | A new EC2 instance per build, terminated afterward |
| Privileges | Unprivileged user, all capabilities dropped, no new privileges, CPU, memory and process limits | No instance profile or platform AWS credentials |
| Network | Firewall blocks instance metadata, the VPC and host ports | Only through a filtering proxy that allows named registries |
| Shared with other builds | The host's kernel | Nothing |

**Containers share the host's kernel with the control plane.** If that isn't acceptable, turn on disposable EC2 builds. Our acceptance test of them found metadata blocked, no credentials or direct egress, and no route to the controller, Aurora or Secrets Manager. A timeout, full disk and controller restart each failed cleanly and left nothing running. Build guests can still resolve public DNS, so add DNS Firewall if you need that closed.

Builds don't receive `DATABASE_URL`, and the build container can't reach the database. They do receive settings you deliberately supply to a build.

## The control-plane host

- It sits in a private subnet with no public IP, and access goes through Session Manager.
- IMDSv2 is required, with a hop limit of 1.
- The Git server runs as a separate unprivileged user.
- The load balancer allows only a list of paths, and answers 404 for internal ones.
- Configuration files are readable only by root, and releases are verified by checksum.
