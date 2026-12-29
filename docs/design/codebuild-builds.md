# Builds on CodeBuild MicroVMs

**Status:** design approved December 27, 2026, and built. It's on in new
installations; the [administrator guide](../operators/builds-codebuild.md) covers existing ones. The transfer and isolation
parts were tried on AWS; see [Trial results](#trial-results). The finished feature passed the
[acceptance tests](#acceptance-results) on the demo installation the same day.

## Goal

Give each build its own VM with nothing for the operator to run: no build image, proxy instance or
cleanup loop. Containers on the control-plane host, the only choice in v0.1.0 besides EC2 builds, share that host's kernel, CPU and
memory with tenant builds.

| | Containers | CodeBuild | Disposable EC2 |
|---|---|---|---|
| Isolation | Shares the control-plane host's kernel | Own VM per build | Own VM per build |
| Private network | Blocked by host firewall | Outside the VPC | Proxy only |
| Public internet | Open | Open | Approved registries only |
| Upkeep | Uses the host's CPU and memory | None | Build image and proxy instance |

**Not goals:** filtering outbound traffic (use EC2 builds), custom images, Docker for tenant builds, build
caching, and Python apps, which come next and use the same executor.

## Rollout

1. **Opt-in.** `enable_codebuild_builds` in Terraform, off by default. It can't be combined with
   `enable_ec2_builds`. Existing installations update the installer's permissions first.
2. **Demo.** Pass the acceptance tests below.
3. **Default for new installations.** `infra/aws/example.tfvars` and the example installer config turn it on.
   The Terraform default stays off, so existing installations never change by upgrading. A new
   installation applies its base stack before the host exists, so the CodeBuild resources wait for the host.

A CodeBuild failure fails the deployment with a clear message. app2it never falls back to the host.

## One build

1. The controller assumes a **transfer role** with a session policy limited to this build's keys, for one
   hour, and signs the addresses with it. Addresses signed by the host's own role stop working when that
   role's credentials rotate, which could be mid-build.
2. It uploads the job, which is the existing `buildvm.Job` header and source archive, to
   `jobs/<deployment>/<random>/in`. Project settings travel only here, encrypted with the
   [apps key](app-secrets.md).
3. It calls `StartBuild` with an idempotency token, the image for the app's runtime, a time limit and the
   signed addresses of the agent and job as environment variables. They aren't in the build specification, which build code
   can read and CodeBuild prints to the log.
4. As root, the VM downloads `app2it-build-agent`, checks its SHA-256, and starts it in **sandbox mode**.
5. The agent creates the build's private network (below), then runs the build steps in it as an
   unprivileged user, with the existing job format and limits.
6. Outside that network, root compresses the result and uploads it with a signed POST that S3 rejects
   above the size limit. That form travels in the job's first line, which only root reads.
7. The controller downloads the result and reads it with `ReadArchive`, which bounds size and file count
   and rejects unsafe paths and links. It then replaces the workspace, as for EC2 builds.
8. The controller deletes the job as soon as the agent has all of it, which its start marker says, and
   every object on every outcome.

**Logs.** The controller polls the build's CloudWatch log stream about once a second. It forwards only
lines between the agent's start and end markers, up to 1 MiB. The markers contain a random value for each
build. The log group keeps one day.

## Isolation

Two sets of AWS credentials are reachable inside the VM: the project's service role, on a local port, and
`CoFaBuildMicroVmGuestRole`, which appears to be AWS's own, through the metadata service. The design
assumes both are worth protecting.

- **Service role:** may only write to the build log group.
- **Private network:** the agent creates a network namespace joined to the VM by a virtual link. Firewall
  rules on that link allow DNS to the VM's resolver, and drop everything else addressed to the VM,
  link-local addresses (`169.254.0.0/16`) and private ranges. Public addresses are allowed. No IPv6.
- **Unprivileged build:** its own user, no capabilities, `no_new_privs`, and an environment holding only
  the build's own settings. The job file and signed addresses are readable only by root.
- **Fail closed:** before running a step, the agent checks from inside the sandbox that both credential
  addresses are unreachable and that the registry is reachable. Otherwise the build stops.

Creating the network needs CodeBuild's **privileged mode**. Without it, root in the VM can't change
network settings. Privileged mode also starts Docker, whose socket the build user can't open. A build that
gained root would reach both credentials, and would still be inside a VM used for one build.

The agent sets up the link with netlink calls from Go. The image has no `ip` command, and installing it
took 36 to 48 seconds. The image has `iptables` in privileged mode. Per-user firewall rules, the simpler
approach, don't work: the VM's kernel lacks that module.

## AWS resources

All in `infra/aws/codebuild.tf`, created only when enabled:

- **Project:** in a small CloudFormation stack, because the Terraform provider rejects this environment type
  (checked through 6.75.0). `ARM_LAMBDA_MICROVM`, no source or artifacts, privileged mode, `BUILD_MICROVM_BASE_2GB`
  (1 vCPU and 2 GiB, growing to 4 vCPUs and 8 GiB, 32 GB disk). `codebuild_compute_type` allows the 4 GB
  and 8 GB sizes.
- **Transfer bucket:** private, encrypted, **unversioned**, everything expires after one day. The release
  bucket is versioned and keeps deleted objects for 30 days, which is wrong for project settings.
- **Roles:** service role (logs) and transfer role (this bucket, assumable only by the control-plane host).
- **Controller permissions:** `StartBuild`, `StopBuild`, `BatchGetBuilds` and `BatchGetProjects` (for the
  health page) on this project, reading this log group, and assuming the transfer role. No `iam:PassRole` for CodeBuild, so it can't start a build
  with another role.
- **Installer grant:** the matching additions to the installer policies and permissions boundary, generated
  only when the installer config sets `codebuild_builds`. They include deletion, so the feature can be turned
  off again.

The agent binary ships in the control-plane release. The controller uploads it to the transfer bucket
under its SHA-256 before the first build, and again every 12 hours, well before it expires.

## Failure handling

| Case | Result |
|---|---|
| Build step fails | The agent reports the step; the deployment fails with its log, as today |
| Deploy cancelled or timed out | `StopBuild`, then clean up |
| Controller crashes or restarts | The deployment is failed by the existing stale-build check. CodeBuild's limit, the time left plus a minute (minimum 5), ends the VM. Bucket expiry removes the files |
| AWS concurrency limit reached | Wait and retry until the deployment's own deadline, with a line in the log |
| `StartBuild` times out | Retry with the same idempotency token |
| Upload missing, too large or malformed | The deployment fails and nothing is published |

`BUILD_TIMEOUT` may be at most 50 minutes with this executor, so signed addresses outlive the build.

## Code

- `pkg/codebuild`: the `builder.Executor`, with small interfaces for CodeBuild, logs and transfer so tests
  use fakes.
- `pkg/buildvm`: sandbox mode for the agent (Linux only). The job format and archive code don't change.
- `internal/config`, `cmd/control-plane`: `BUILD_EXECUTOR=codebuild` and its settings.

- `infra/aws/codebuild.tf`, `scripts/installer-codebuild-policy.py`: the AWS resources and the permissions to
  create them.

A hosted control plane runs four of these builds at once, against one for containers, which share the host.

## Acceptance tests

**Automated:** executor with fakes (success, step failure, cancel, concurrency limit, lost `StartBuild`
response, oversized and malicious archives, cleanup on every path, log markers forged by a build). Sandbox
tests in a Linux container. Terraform and installer-policy tests.

**On the demo:** npm, pnpm and Yarn apps on Node 24 and 26; cancellation; a timeout; a control-plane
restart mid-build; four builds together; an app that tries to reach both credentials, the VM, private
addresses and the job file; an empty bucket and no running builds after each case.

## Trial results

**Verified in AWS, December 27, 2026,** us-east-1, on the Node 24 and Node 26 images, in temporary projects
that have been deleted. The sandbox was built with shell commands; the real build agent ran inside it.

| Check | Result |
|---|---|
| From the sandbox: both credential addresses, including the IPv4-mapped form, and the VM's own address | Unreachable |
| From the sandbox: joining the VM's network, reading other processes' environments, Docker's socket | Refused |
| From the sandbox: npm registry, public HTTP and a server on the build's own `localhost` | Work |
| pnpm (install, build, prune), Yarn 1 and Yarn 4 installs | Pass on both images; 4 to 6 s and 1.3 to 1.4 s |
| Signed upload within and above the size limit | Accepted (204); rejected (`EntityTooLarge`) |
| Signed addresses in the CodeBuild log when passed as variables | Not present |
| `StopBuild` | Build ended in about 2 seconds |
| Blocking without privileged mode, and with per-user firewall rules | Doesn't work |

The Go version of the sandbox passes `TestSandbox`, which runs it in a Linux container and tries to reach
the VM's addresses, a stand-in credential server, the job file, other processes and the VM's network.

## Acceptance results

**December 27, 2026,** on the demo installation: us-east-1, the 2 GB size, a `t4g.medium` host, created by
the restricted installer role.

| Case | Result |
|---|---|
| npm and Yarn 1 on Node 24; pnpm and Yarn 4 on Node 26, all at once | All live. 13 to 16 s each in CodeBuild |
| An app with a native module (`sharp`) | Live |
| A fifth build at the same time | Waited for a worker, then ran |
| A build probing its sandbox: credentials (also as IPv4-mapped), metadata, the VM over IPv4 and IPv6, private ranges, Docker, other processes, the agent's file | All unreachable or refused. The registry and public addresses work |
| A build printing the agent's success marker | Treated as output |
| Failing step | Deployment fails with the step and exit status |
| Result over the size limit | Refused in the VM before upload |
| Timeout (set to 90 s) | Deployment fails, VM stopped |
| Control plane restarted mid-build | Deployment fails, VM stopped within seconds, files deleted |
| Control plane killed mid-build | The VM ended at the build's own time limit. New builds worked at once. The deployment was marked failed by the stale-build check: 17 minutes with this test's 90 s limit, about 30 with the defaults |
| Live log | 2 to 4 s behind |
| Turned off, then on again | 19 s and 79 s, by the restricted installer |

After every case except the kill, no VM was running and the bucket held only the agent. After the kill, that
build's job file stayed for the bucket's expiry to remove.

**Found and fixed:** CodeBuild refused the new service role for some seconds after it was created, so the
first apply failed and a second one worked. Terraform now waits 30 seconds.

**New installation,** the same day: `scripts/install.sh` with the example settings, as an administrator, took
15 minutes, and a second plan showed no changes. A pnpm app and an app with a database built on CodeBuild
and went live.

**Not tested:** a new installation by the restricted installer role with CodeBuild on, AWS's limit on
simultaneous builds, the larger sizes, other Regions, and what privileged mode adds to start time or cost.

Speed and reach before the sandbox are in
[AWS features, December 2026](../research/aws-features-december-2026.md#codebuild-on-lambda-microvms).
