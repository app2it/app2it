---
title: CodeBuild builds
description: Run each build in its own CodeBuild MicroVM, with no build servers to manage.
sidebar:
  order: 8
---

With `enable_codebuild_builds`, each build gets its own small VM on AWS CodeBuild, and four can run at once.
There's no build image, proxy or cleanup for you to run. Without it, builds run in containers on the
control-plane host, one at a time, and share its kernel, CPU and memory.

**New installations use CodeBuild,** because the example settings turn it on. **Existing installations keep
the builds they have** when they upgrade, until you [turn it on](#turn-it-on).

**Status:** new. It passed its acceptance tests on one existing installation in December 2026, including
attempts to escape the sandbox, timeouts and a control-plane crash mid-build. A new installation with it on
from the start was also tested on AWS. See the
[design and results](https://github.com/app2it/app2it/blob/main/docs/design/codebuild-builds.md#acceptance-results).

## Which executor to choose

| Aspect | CodeBuild (new installations) | Containers | [Disposable EC2](builds.md) |
|---|---|---|---|
| Isolation | Own VM per build | Shares the control-plane host's kernel | Own VM per build |
| Your private network | Outside your VPC | Blocked by the host's firewall | Proxy only |
| Public internet | **Open** | **Open** | Approved registries only |
| Builds at once | Four | One | One |
| Upkeep | None | None; uses the host's CPU and memory | Build image and proxy instance |
| Cost | About $0.0025 to $0.01 a minute | Included in the host | About $0.0014 a minute, plus the proxy |

**Build code can reach any public address,** with CodeBuild and with containers. If builds must only reach
registries you approve, use disposable EC2 builds.

## Turn it on

These steps are for an existing installation. You need a release that contains the build agent, which means one later than v0.1.0. CodeBuild
offers MicroVMs in every Region app2it supports.

1. **If you use the restricted installer role,** add its new permissions first. As the security admin, add
   this line to `infra/aws/<env>.installer.json`:

   ```json
   "codebuild_builds": true,
   ```

   Then regenerate the policies and boundaries, and review and apply the bootstrap:

   ```sh
   make installer-policies ENV=<env>
   scripts/tf.sh <env>-bootstrap plan -out=bootstrap.tfplan
   scripts/tf.sh <env>-bootstrap apply bootstrap.tfplan
   ```

   This also updates the platform permissions boundary, if app2it's generated one is in use. If your security
   team maintains its own boundary, it must allow what `RunCodeBuildBuilds` and `AssumeBuildTransferRole`
   allow in the generated `platform-boundary.json`. Without that, builds fail with an access error.
   [AWS permissions](aws-permissions.md#codebuild-components) lists what's added.

2. Upgrade to the new release and check that a deploy works. See [Releases](releases.md).

3. In `infra/aws/<env>.tfvars`, set:

   ```hcl
   enable_codebuild_builds = true
   # codebuild_compute_type = "BUILD_MICROVM_BASE_4GB" # if builds run out of memory
   ```

   It can't be combined with `enable_ec2_builds`. Plan, review and apply with `scripts/tf.sh <env>`.

4. Run `APP2IT_ENV=<env> scripts/configure.sh`. It writes the new settings to the host and restarts the control plane.
   Deploy an app, and check that its build finishes.

## Turn it off

To use containers from the start of a new installation, set `enable_codebuild_builds = false` in
`infra/aws/<env>.tfvars` before you install. With the restricted installer, also set `"codebuild_builds": false`
in `infra/aws/<env>.installer.json`.

On a running installation, set `enable_codebuild_builds = false`, then apply and run
`APP2IT_ENV=<env> scripts/configure.sh` straight away. Builds fail between the two steps, because the project is gone and the host still expects it.
Live apps aren't affected.

Turning it off deletes the bucket, so turning it on again creates a new one. Run `scripts/configure.sh` after
each change.

## What gets created

| Resource | Name | Notes |
|---|---|---|
| CodeBuild project | `<name>-builds` | Created through the CloudFormation stack `<name>-codebuild` |
| Transfer bucket | `<name>-builds-…` | Holds a build's source, settings and result while it runs. Private, encrypted, unversioned. Anything left over expires after a day |
| Log group | `/<name>/builds` | Raw build output, kept one day, encrypted with your data key. The deployment's own log is the lasting copy |
| Service role | `<name>-build-service` | What CodeBuild gives the VM. It can only write to that log group |
| Transfer role | `<name>-build-transfer` | Assumed by the control plane for each build, limited to that build's files |

`<name>` is your prefix and environment, such as `app2it-prod`.

## How a build is isolated

Build steps run as an unprivileged user in a private network inside the VM. They can't reach the VM's AWS
credentials, its metadata, private addresses or the signed links used to move files. The build agent checks
this before each build and stops the build if it isn't true. The project uses CodeBuild's privileged mode,
which the agent needs to create that private network; the build steps don't get those privileges.

The VM isn't in your VPC, so it has no route to the database, the control plane or your internal network.
Settings you give to builds are sent to the VM, as with every executor, and build code can read them.

## Limits

- **Time:** `BUILD_TIMEOUT` defaults to 15 minutes and can be at most 50.
- **Size:** a VM starts with 1 vCPU and 2 GiB of memory, and can grow to 4 vCPUs and 8 GiB, with a 32 GB disk.
  `codebuild_compute_type` starts it at 4 or 8 GiB instead.
- **Builds at once:** four. [Organization and project quotas](access.md) apply within that. If your AWS
  account's CodeBuild limit is lower, extra builds wait and say so in their log.
- **Disk on the host:** results are unpacked and packaged on the control-plane host, up to 10 GiB for
  each build, so four very large builds at once can use a lot of its 100 GiB disk.
- **Not supported:** a shared build cache, custom build images, and Docker inside a build.

app2it never falls back to building on the host. If CodeBuild is unavailable, the deployment fails with a
message, and the running version of the app stays up.

## Cost

List price in us-east-1 is about **$0.0025 a minute** at the smallest size, and up to about $0.01 a minute
if the VM runs at its peak size throughout. AWS bills at least one minute per build. Fifty two-minute builds
a day would cost about $0.25 to $1 a day. Nothing is charged while no builds run, apart from any files and
logs from the last day.

## If something goes wrong

| What you see | Likely cause |
|---|---|
| The control plane won't start: `build agent: … no such file` | The running release has no build agent. Install a newer release, or turn CodeBuild off |
| The host installer says `This release has no build agent` | You're installing or rolling back to v0.1.0 or earlier. Turn CodeBuild off first |
| `assume transfer role` or `start build VM` with an access error | The permissions boundary lacks the CodeBuild additions. See step 1 |
| `upload build` fails right after an apply | The host has old settings. Run `scripts/configure.sh` |
| `waiting: AWS's limit on simultaneous builds is reached` | Your account's CodeBuild quota. The build starts when another ends, or you can request an increase from AWS |
| The build is killed or runs out of memory | Set a larger `codebuild_compute_type` and apply |
