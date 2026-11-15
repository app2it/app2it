# Nitro Sandboxes and Lambda MicroVMs for builds

Researched November 15, 2026, from AWS documentation only. **Nothing here has been measured or run.**
No AWS resources were created. This is input for a later decision, not an approved change to D41.

## Question

Builds run in containers on the control-plane host by default, with disposable EC2 instances as an
opt-in (D41, D42). AWS announced Nitro Sandboxes on November 9, 2026. Would they be a better build
isolation boundary than either? And would Lambda MicroVMs, which AWS lists as the managed
alternative, be better still?

## Summary

- **Nitro Sandboxes are the Firecracker option from D41 without the KVM host.** Each workload is a
  Firecracker microVM that the Nitro hypervisor runs as a first-level guest on an ordinary EC2
  instance, with no bare metal and no nested virtualization. D41 deferred Firecracker mainly because
  of the host it needed: KVM, a jailer and host hardening.
- **The most promising use is replacing the default container builds on the control-plane host,**
  rather than the opt-in EC2 builds. Builds would get VM isolation, the same model Lambda uses for
  running apps, on the existing host, at no extra charge, and without an EC2 launch per build.
- **Lambda MicroVMs are managed, but they don't fit as documented.** They're shaped as long-running
  HTTPS services built from a Dockerfile and restored from a snapshot, not as short build jobs, and
  their limits, architecture support and egress controls aren't documented on the overview page.
- **Recommendation:** not a launch blocker. The Known limits page already states that builds differ
  from running apps. After launch, run a spike on a test instance (below) before any design.

## Nitro Sandboxes

### What AWS documents

- **Model:** "runs a workload in its own lightweight virtual machine, called a *Nitro Sandbox*",
  alongside a parent instance that contributes vCPUs and memory. On EKS, the shim "launches the pod's
  Nitro Sandbox, which is a lightweight virtual machine (a Firecracker microVM)", and "each sandbox
  runs as a first-level guest with direct hardware-assisted virtualization, not through emulation or
  nested virtualization."
- **Modes,** fixed at launch: confidential (the default, where the parent can't read sandbox memory and
  attestation is available) and direct (where the parent is trusted). The control plane is already
  trusted with build inputs, so direct mode would do. Note that "the parent instance can read every
  block device that it presents to a Nitro Sandbox", including encrypted EBS.
- **Where:** EKS (Kubernetes 1.36 or later, per pod through `runtimeClassName`), ECS (per task; that
  guide wasn't read) and EC2 with your own orchestrator and Firecracker. Fargate isn't mentioned.
- **Cost:** "at no additional charge." Sandboxes use the parent's vCPUs and memory.
- **Availability:** "most Nitro-based EC2 instances, in all commercial regions." Intel, AMD and
  Graviton. Flex instances are excluded, and GovCloud and China aren't stated. **M7g:** all sizes
  except `m7g.medium` and `m7g.metal`, so our default `m7g.large` qualifies.
- **Status:** the announcement says "available today" but doesn't say generally available or preview.
- **Limits:** up to 5 sandboxes per vCPU and 896 per parent. At least 256 MiB each, from a memory pool
  reserved at boot. Size is fixed once running. No snapshot, pause or live migration. Stopping the
  parent stops every sandbox. Not allowed alongside nested virtualization.
- **Use cases AWS names** include "build jobs" and running "LLM-generated code."

### Running it on EC2 (from the Firecracker guide)

- **Parent:** launched with `--enclave-options Enabled=true`, a launch-time setting. AL2023 with
  `kernel6.18` (`6.18.51-120.162.amzn2023` or later). Firecracker 1.18.0 or later. Access to
  `/dev/nitro_enclaves`.
- **Memory pool:** required. Set with a kernel argument such as `nitro_enclaves.mempool=8G@0`, then
  reboot. Running sandboxes use slots: 4 by default, raised in steps of 8, each step costing 128 MiB
  of the pool until reboot.
- **Guest image:** an EFI-stub kernel plus an initrd built with dracut. "The image has no root drive."
  Disks can be attached as raw images, instance store or EBS.
- **Launch:** `firecracker --no-api --config-file sandbox.json`, with an `enclave` key in the config.
  The sandbox stops when its init exits, so one build per sandbox falls out naturally.
- **Networking is the parent's job:** a TAP device, IP forwarding and nftables NAT (`masquerade`).
  The guide blocks IMDS with an nftables reject to `169.254.169.254`, and warns that without it "the
  Nitro Sandbox can read the instance metadata and the IAM role credentials." These rules "do not
  persist after a reboot." No egress filtering beyond NAT is described.
- **Not stated:** boot time, and whether a jailer is needed.

## How it would fit app2it

Builds today are Node steps (`npm install`, then the build) run by `build-agent`. They don't build
container images, so the open question of image builds inside a sandbox doesn't arise.

| | Containers on the host (default) | Disposable EC2 (D41, opt-in) | Nitro Sandboxes on the host |
|---|---|---|---|
| Boundary | Shared kernel, container runtime | AWS VM per build | Firecracker microVM per build, Nitro-run |
| Extra instance cost | None | An instance per build, 60-second minimum | None documented; the host may need to be larger |
| Start per build | Container start | EC2 launch and boot (unmeasured) | MicroVM boot (unmeasured, expected to be far shorter) |
| Egress control | Host network rules | Separate subnet, security group and filtering proxy (D42) | Parent nftables, plus the D42 proxy |
| Metadata and credentials | Host IMDS reachable unless blocked | No instance profile; IMDS disabled before tenant input | Must reject IMDS on the parent; the control-plane host *has* a role |
| Operational work | Exists | Build AMI, proxy AMI, reaper | Guest kernel and initrd with Node, Firecracker, TAP and nftables setup, slot and pool sizing |
| Code | Exists | Exists (`pkg/buildvm`) | New executor; the D41 transfer, bounds and archive code carries over, with vsock or TAP in place of SSH |

### Risks and costs

- **The host holds credentials.** The control-plane instance has a role, and a sandbox can reach it
  through IMDS unless the parent blocks it. One missing nftables rule exposes the control plane's AWS
  credentials to tenant build code. The rules must be applied before any sandbox starts and on every
  boot, with a test that fails if they're absent. This is the main reason a spike comes before any
  design.
- **Egress:** NAT reaches the VPC, the metadata database and the control plane's own ports unless the
  parent denies them. Route sandbox traffic only to the D42 proxy, as the EC2 builds already do.
- **Memory:** the pool is carved out at boot. On an `m7g.large` (8 GiB), a 4 GiB pool for one build
  leaves the control plane about the same headroom as today's container builds, but it's reserved
  all the time. More than one build at a time needs a larger host, such as `m7g.xlarge` (about $60
  more a month at list price, unverified).
- **Replacing the host:** enclave support is set at launch, so turning it on replaces the control-plane
  instance, with downtime. This is a Terraform change needing approval.
- **Maturity:** announced six days before this note, with no stated GA status or start-time figures.

## Lambda MicroVMs

- **What AWS documents:** "serverless compute environments that provide VM-level isolation with full
  operating system capabilities", on Firecracker. Use cases include "multi-tenant CI/CD" and AI code
  execution.
- **Shape:** "You package your application code and a `Dockerfile` into a zip archive and upload it to
  Amazon S3." Lambda builds an image, "starts your application, and captures a snapshot", and
  `run-microvm` launches from it. Clients connect over a dedicated HTTPS endpoint. MicroVMs can be
  suspended and resumed.
- **Pricing:** a baseline rate while running, plus active use above it. Figures weren't read.
- **Not stated on the overview:** memory, vCPU, disk and duration limits; arm64 support; regions;
  GA status; and egress controls beyond "access the public internet or your VPC."

**Fit:** a build would mean a generic builder image, started per build, that receives source and
returns an artifact. That could work, and it removes the host, the network setup and the credentials
risk. But the service is designed around long-lived HTTPS endpoints and snapshots, and without
documented limits or egress controls it can't be compared yet. Read its networking, limits and
pricing pages before the spike.

## Proposed spike (needs the user's approval; uses AWS)

On a temporary `m7g.large` with enclaves enabled, not the control-plane host:

1. Build an AL2023 guest image with Node 24 and `build-agent`, and run one real app build in a sandbox.
2. Measure sandbox start to agent-ready, and the full build, against the same build in a container
   and in a D41 EC2 instance (p50 and p95 over several runs).
3. Confirm the sandbox can't reach IMDS, the VPC or the parent's ports, and that egress works only
   through the build proxy. Repeat after a parent reboot.
4. Confirm memory pool and slot behaviour with two concurrent builds.
5. Tear down, and record the results here.

Cost is a few hours of one `m7g.large`, well under $1 at list price.

## Sources

Read November 15, 2026:

- [Announcement](https://aws.amazon.com/about-aws/whats-new/2026/11/nitro-sandboxes-eks-ecs-ec2/),
  posted November 9, 2026.
- [EC2 User Guide: Nitro Sandboxes](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/amazon-ec2-nitro-sandboxes.html),
  including the supported instance table.
- [EC2 User Guide: running Nitro Sandboxes with Firecracker](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/nitro-sandboxes-run-firecracker.md).
- [EKS User Guide: sandboxing](https://docs.aws.amazon.com/eks/latest/userguide/sandboxing.html).
- [Lambda Developer Guide: Lambda MicroVMs](https://docs.aws.amazon.com/lambda/latest/dg/lambda-microvms-guide.html).

Not read: the ECS guide, the Firecracker attestation page, and the Lambda MicroVMs networking,
limits, pricing and security pages.

**Verification status:** documentation only. Start times, isolation, egress, memory behaviour and cost
are unverified.
