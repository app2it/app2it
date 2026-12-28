---
title: Disposable EC2 builds
description: Run each build on a disposable EC2 instance behind a filtering proxy.
sidebar:
  order: 9
---

`BUILD_EXECUTOR=ec2` launches a new arm64 EC2 instance for each
build and terminates it afterwards. The controller still detects the build
plan, provisions opt-in databases, validates the returned workspace, packages
the release and deploys it. Build startup and both workspace transfers count
against `BUILD_TIMEOUT` (default 15 minutes, maximum one hour).

For a VM per build with no image or proxy to run, but open internet access, see
[CodeBuild builds](builds-codebuild.md).

**Status:** off by default. To use it on a new installation, set `enable_codebuild_builds = false` first. It passed one test on real AWS in October 2026, on a
temporary installation with private images and the filtering proxy; see
[Tested on AWS](#tested-on-aws). Startup latency and cost come from that one run.

## Prepare a private build AMI

Use a disposable, trusted Amazon Linux 2023 arm64 image-builder instance.
Creating this instance and its image is an operator action with AWS costs.
The image must have one root disk named `/dev/xvda`, cloud-init, OpenSSH,
Node 24, npm and corepack on `/usr/local/bin:/usr/bin:/bin`. Install and pin
these from trusted, verified sources before preparing the image. Match the
Amazon Linux runtime used by Lambda for native dependencies.

Projects can choose Node 26. To build them, also install it in
`/opt/app2it/node26`, so that `/opt/app2it/node26/bin/node` exists. Without it,
those projects' builds stop with a message saying the image has no Node 26; other
projects aren't affected. An image needs the `build-agent` from the same release
or later. This part hasn't been tested on AWS.

1. Obtain `build-agent-linux-arm64` from a signed app2it release. Verify the
   release signature and its SHA256SUMS using the release guide; a checksum
   supplied alongside an untrusted binary alone is insufficient.
2. Copy the verified binary and `scripts/prepare-build-ami.sh` to the trusted
   image-builder. Run as root:

   ```sh
   scripts/prepare-build-ami.sh /path/to/build-agent-linux-arm64 <verified-sha256>
   ```

3. Review the image: the `app2it-build` account has no sudo access, extra
   groups, AWS credentials or other projects' data; the agent is root-owned;
   Node/npm/corepack resolve from the fixed PATH. No service should expose
   another management interface. Remove image-builder credentials and keys,
   shell history and temporary files before stopping it and making a private
   AMI. Root-volume data is copied into every build: never bake job secrets.
4. Record the AMI ID, agent release/checksum and runtime versions. Rebuild
   for OS/runtime fixes and each incompatible agent protocol change. Keep the
   previous verified image for rollback. Do not share these images publicly.

The preparation script is local to the image-builder; it does not create an
instance or AMI. The existing control-plane host installer still installs
Docker for compatibility with container builds; removing that host dependency
is future work.

## Use the app2it filtering proxy

`build-proxy` is a separate, unprivileged CONNECT service. It accepts exact
hostnames on port 443, resolves IPv4 once per connection, rejects the whole
answer if any address is private/special-use or belongs to a denied CIDR,
and dials only those checked addresses. Direct HTTP forwarding, IP-literal
CONNECT targets, alternate ports and wildcards are refused. The default
Terraform allow-list is `registry.npmjs.org`, `registry.yarnpkg.com` and
`repo.yarnpkg.com`; add native-package download hosts explicitly as needed.
The installation VPC is always denied, and `build_proxy_deny_cidrs` adds
peered or other internal ranges, even if they use public address space.

Limits per proxy process: 128 concurrent connection attempts/tunnels,
10-second DNS/dial deadline, 60-second idle timeout, 15-minute total tunnel
lifetime and 1 GiB per direction per tunnel. Shutdown closes pending work and
hijacked tunnels. No request headers, authorization or tunnel contents are
logged. The managed unit also caps memory, tasks and file descriptors.

To prepare its private image, use a **separate** trusted AL2023 arm64
image-builder with cloud-init/systemd and an 8 GiB root disk. Verify the
release signature/checksums, then run as root:

```sh
scripts/prepare-build-proxy-ami.sh /path/to/build-proxy-linux-arm64 <verified-sha256>
```

Review and remove all image-builder credentials, keys, history and temporary
files, stop it, and create a private AMI with only its root disk. This image
does not need Node or the tenant build agent. Its SSH/SSM services are disabled
at boot. Enable the optional proxy host in the installation tfvars:

```hcl
enable_managed_build_proxy = true
build_proxy_ami_id         = "ami-0123456789abcdef1" # your verified proxy image
build_proxy_allowed_hosts = [
  "registry.npmjs.org", "registry.yarnpkg.com", "repo.yarnpkg.com"
]
build_proxy_deny_cidrs = [] # add peers and any other internal networks
```

This creates one private `t4g.small` proxy host on a separate NAT-routed
subnet, an encrypted delete-on-termination root disk and security rules:
inbound only from the build security group, outbound IPv4 TCP 443. It has
**no instance profile**. Trusted cloud-init reads the non-secret proxy policy
from metadata using IMDSv2; the proxy never runs tenant code. Policy/AMI
changes replace the host. Drain builds for a maintenance window, then
regenerate host-config and restart the controller to pick up the new proxy
address. A single proxy is not highly available; there's no redundant proxy
yet. The feature is off by default.

The proxy filters the CONNECT authority and destination IP; it does not
decrypt or validate the contents of TLS tunnels. It cannot enforce HTTP Host
or SNI on shared public hosting/CDN addresses. Use a separately reviewed
application-aware gateway if that is required. Redirects that open another
CONNECT tunnel are checked as new destinations. Allowed registries can
receive secrets deliberately supplied to a tenant's build, as with any build
executor.

## Or provide an existing filtering proxy

Run an operator-managed HTTP CONNECT proxy on a private IPv4 address inside
the app2it VPC, with outbound access to package registries. Permit connections
from the build subnet to its configured port. Do not run it on the control
plane, database host, or on a build VM.

Enforce destination rules at the proxy: allow only approved registry domains
and HTTPS ports; reject loopback, link-local/metadata, VPC, private, multicast,
reserved and IPv6 destinations after DNS resolution. Validate CONNECT targets,
redirects and DNS rebinding. Log destination/volume without authorization
headers. Authenticate/restrict access by the build subnet. Test those rules
before allowing builds. Package registries may require multiple download
hosts; pin an installation-specific allow-list and test npm, pnpm and yarn.

Terraform gives builds no direct Internet route and only one security-group
egress destination: that proxy IP and port. There are no IPv6 egress rules.
A build changing proxy environment variables therefore cannot open direct
connections. AWS-provided DNS remains accessible: security groups do not block
that resolver. Use Route 53 Resolver DNS Firewall if DNS exfiltration is in
scope. Egress allowed to a registry can carry the current project's build
secrets; supplying a secret to a build necessarily trusts its build scripts.

## Configure the installation

In the private environment tfvars (never commit installation values):

```hcl
enable_ec2_builds    = true
build_ami_id         = "ami-0123456789abcdef0" # your verified arm64 image
build_instance_type  = "m7g.large"
build_disk_gib       = 24
build_proxy_ipv4     = "10.42.1.10"            # external proxy only; omit for managed proxy
build_proxy_port     = 3128
```

Review `scripts/tf.sh <env> plan`, then apply through your normal change
approval. Regenerate host-config from `control_plane_env` and upgrade the
control plane as described in the install/upgrade guides. Do not hand-edit
Secrets Manager JSON. Tenant build instances launch only when builds run.
Enabling the managed proxy does create its persistent service instance during
Terraform apply.

Terraform selects a dedicated subnet with local VPC routes only, a dedicated
build security group, and controller IAM permissions constrained to the AMI,
instance type, subnet, security group, encrypted bounded volumes and tagged
build resources. It grants no build instance role and denies passing a role
to EC2. Existing Lambda role permissions are separate.

For a manually managed controller, configure:

| Variable | Meaning |
|---|---|
| `BUILD_EXECUTOR=ec2` | Select the remote executor; never falls back to local builds |
| `BUILD_EC2_INSTALLATION` | Unique installation/environment name; scopes reaping and tags |
| `BUILD_EC2_AMI` | Pinned prepared image |
| `BUILD_EC2_INSTANCE_TYPE` | arm64 instance type; default `m7g.large` |
| `BUILD_EC2_SUBNET_ID`, `BUILD_EC2_SECURITY_GROUP_ID` | Dedicated, restricted build network |
| `BUILD_EC2_DISK_GIB` | Encrypted root disk, 16–100 GiB; default 24 |
| `BUILD_EC2_PROXY_URL` | `http://<private-ipv4>:<port>`, without credentials |
| `BUILD_MAX_WORKSPACE` | Positive transfer/workspace cap, at most 10 GiB, below disk size |
| `BUILD_TIMEOUT` | Whole build including VM startup and transfers, at most 1h |

VM CPU and memory are bounded by the selected instance type; `BUILD_CPUS`
and `BUILD_MEMORY` apply to the container executor. Set the memory limit
with the `build_memory` Terraform variable (default `4G`); on a smaller host
such as `t4g.medium`, use `2G`. The guest volume bounds
actual disk growth; archive limits bound imported/exported file content and
file count. Shared `BUILD_CACHE_DIR` is refused. `BUILD_CONCURRENCY` is the
controller's worker count. Within it, quotas limit builds per organization
(default 5) and per project (default 2). Production and each preview branch
are separate build lanes, and releases run one at a time per project. Set the limits with `app2it admin quota` and `app2it org quota`.

## Credentials, failure and recovery

The controller generates separate SSH client and host keys for every build.
Only those disposable transport keys appear in EC2 user data. They must be
treated as sensitive, even though they confer no AWS or cross-build access.
Bootstrap requires IMDSv2 to configure SSH. The VM has no instance profile,
so metadata never provides instance credentials. Readiness precedes tenant
code; the controller disables metadata and waits for EC2 to report the
change applied before sending source or environment variables.

SSH pins the generated host key; the guest key only permits the fixed
build-agent command, with forwarding disabled. Build env is sent inside the
encrypted stream, never via shell arguments or EC2 user data. The managed
DATABASE_URL and all platform credentials remain on the controller.

The VM returns an untrusted archive. App2it rejects unsafe paths, escaping
links, unsupported files, excessive file counts/content and failed SSH exit
status before publishing output. Live remote logs are capped at 1 MiB.
Project code can deliberately print its own secrets, just as with container
builds; app2it does not promise to redact arbitrary build output.

Normal completion, error and cancellation terminate the instance using an
independent cleanup context. A cleanup error fails the build rather than
reporting success. A startup/every-minute reaper uses installation, purpose
and expiry tags, including after an ambiguous launch response. Reaping is
idempotent; failed calls retry on the next pass. EBS is encrypted and configured
for deletion on termination. An accepted termination request is asynchronous;
verify actual termination and volume removal on your installation.

If every controller is down, its reaper is also down: orphan cleanup resumes
when a controller starts. Operators must monitor aged `app2it:purpose=build`
instances and run an independent account cleanup policy if they require a
hard lifetime bound during a complete platform outage. Guest shutdown requests
terminate the VM. No VM is reused for another job.

## Tested on AWS

**Tested October 18, 2026,** on a temporary installation with private
images built by the preparation scripts, the managed proxy and per-project
roles, under the restricted installer and real controller credentials:

- A real app built on a disposable VM (37–56 s including launch; 91 npm
  packages through the proxy), deployed and responded through its app URL.
- Inside the build: metadata returned 403 for token, data and credentials;
  no AWS variables or credential files; user `app2it-build` without groups.
- No direct Internet, IPv6, controller API/Git, Aurora, Secrets Manager
  endpoint or proxy SSH; the proxy allowed only the registry and refused
  other hosts, private IPs, metadata (CONNECT and plain HTTP).
- Timeout (15 min), disk exhaustion (transfer limit refused the workspace)
  and a controller restart mid-build each failed the deployment and left no
  running instance or EBS volume.
- The controller role allowed the approved launch and denied another AMI,
  instance profile, subnet, public IP, type, IMDSv1, oversized or unencrypted
  disk, terminating or modifying the proxy, an unbounded project role and the
  log-ingest secret.
- A project role wrote its own logs and was denied other apps' and audit
  logs, S3 and assuming the controller role; Secrets Manager was unreachable
  from apps. Platform log delivery used the project role.

Not exercised: launch ambiguity (unit-tested via client token and reaper)
and concurrent guest-to-guest reachability (concurrency was one). Observed
limit: build guests resolve public DNS through the VPC resolver, so DNS can
carry data out; restrict with Route 53 Resolver DNS Firewall if required.
Approximate cost: a build-minute of m7g.large is about $0.0014 plus disk.

High availability and global quotas aren't available yet. Do not enable multiple
controllers on the assumption that existing queue row locks fence an expired
worker's completion.

## Local infrastructure checks

`terraform test` uses an in-memory state and mocked providers for the
network-isolation tests. It does not exercise AWS IAM or networking:

```sh
scripts/tf.sh dev test -filter=tests/build-proxy.tftest.hcl
```

The Go suite includes real local CONNECT/TLS tunnels, DNS pinning, mixed and
special-use address rejection, byte/concurrency/idle/lifetime limits and
shutdown. The security design sources are the
[IANA IPv4 special-purpose registry](https://www.iana.org/assignments/iana-ipv4-special-registry)
and [Go HTTP hijacking/shutdown contract](https://pkg.go.dev/net/http#Hijacker).
