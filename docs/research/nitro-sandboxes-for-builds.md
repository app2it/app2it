# Nitro Sandboxes and Lambda MicroVMs for builds

Researched November 15, 2026, from AWS documentation only. **Nothing here has been measured or run.**
No AWS resources were created. This is input for a later decision, not an approved change to how builds run.

## Question

Builds run in containers on the control-plane host by default, with disposable EC2 instances as an
opt-in. AWS announced Nitro Sandboxes on November 9, 2026. Would they be a better build
isolation boundary than either? And would Lambda MicroVMs, which AWS lists as the managed
alternative, be better still?

## Summary

- **Nitro Sandboxes are the Firecracker option considered for build VMs, without the KVM host.** Each workload is a
  Firecracker microVM that the Nitro hypervisor runs as a first-level guest on an ordinary EC2
  instance, with no bare metal and no nested virtualization. Firecracker was deferred mainly because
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

| | Containers on the host (default) | Disposable EC2 (opt-in) | Nitro Sandboxes on the host |
|---|---|---|---|
| Boundary | Shared kernel, container runtime | AWS VM per build | Firecracker microVM per build, Nitro-run |
| Extra instance cost | None | An instance per build, 60-second minimum | None documented; the host may need to be larger |
| Start per build | Container start | EC2 launch and boot (unmeasured) | MicroVM boot (unmeasured, expected to be far shorter) |
| Egress control | Host network rules | Separate subnet, security group and filtering proxy | Parent nftables, plus the build proxy |
| Metadata and credentials | Host IMDS reachable unless blocked | No instance profile; IMDS disabled before tenant input | Must reject IMDS on the parent; the control-plane host *has* a role |
| Operational work | Exists | Build AMI, proxy AMI, reaper | Guest kernel and initrd with Node, Firecracker, TAP and nftables setup, slot and pool sizing |
| Code | Exists | Exists (`pkg/buildvm`) | New executor; the EC2 builds' transfer, bounds and archive code carries over, with vsock or TAP in place of SSH |

### Risks and costs

- **The host holds credentials.** The control-plane instance has a role, and a sandbox can reach it
  through IMDS unless the parent blocks it. One missing nftables rule exposes the control plane's AWS
  credentials to tenant build code. The rules must be applied before any sandbox starts and on every
  boot, with a test that fails if they're absent. This is the main reason a spike comes before any
  design.
- **Egress:** NAT reaches the VPC, the metadata database and the control plane's own ports unless the
  parent denies them. Route sandbox traffic only to the build proxy, as the EC2 builds already do.
- **Memory:** the pool is carved out at boot. On an `m7g.large` (8 GiB), a 4 GiB pool for one build
  leaves the control plane about the same headroom as today's container builds, but it's reserved
  all the time. More than one build at a time needs a larger host, such as `m7g.xlarge` (about $60
  more a month at list price, unverified).
- **Replacing the host:** enclave support is set at launch, so turning it on replaces the control-plane
  instance, with downtime. This is a Terraform change needing approval.
- **Maturity:** announced six days before this note, with no stated GA status or start-time figures.

## Lambda MicroVMs

**December 27, 2026:** CodeBuild can now run builds on Lambda MicroVMs. See
[AWS features from late 2026](aws-features-december-2026.md#codebuild-on-lambda-microvms).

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

## Proposed spike

**Status:** planned November 15, 2026, and deferred to another day by the user. It can run before or
after launch, since it doesn't affect the open-source or launch decision. **It needs the user's
approval before any AWS resource is created.**

**Scope:** a temporary instance in the dev account, separate from the control-plane host, so dev's
control plane and apps aren't touched. No product code changes. `build-agent` is run by hand inside
the sandbox. Wiring sandboxes into the real build executor is a design question for after the spike.

**Time:** about 3–4 hours if the AWS docs hold, and up to a day if the guest image or the Firecracker
`enclave` config needs debugging. That's the likeliest snag, since the feature was six days old when
this was planned.

**Cost:** one `m7g.large` for the duration, about $0.08 an hour at list price, so well under $1.

**Resources to approve,** all tagged `app2it:purpose=nitro-spike` so cleanup can be checked:
- one EC2 instance;
- an IAM role and instance profile with Session Manager access only;
- a security group with no inbound rules.

### Steps

1. **Launch (about 15 minutes).** A temporary `m7g.large` with `--enclave-options Enabled=true`,
   running AL2023 with `kernel6.18` (`6.18.51-120.162.amzn2023` or later). Reach it through Session
   Manager, with no SSH and no public IP. The instance role is also the credential the metadata test
   must keep away from the sandbox.
2. **Host setup (about 30 minutes).** Set `nitro_enclaves.mempool` (for example `4G@0`) and reboot;
   check `dmesg | grep "nitro_enclaves: CMA pool"`. Install Firecracker 1.18.0 or later. Create the TAP
   device, IP forwarding and nftables rules, including the reject to `169.254.169.254`, from a script
   that can be rerun after a reboot.
3. **Guest image (1–2 hours, the riskiest step).** An EFI-stub kernel plus an initrd built with dracut,
   containing Node 24, `build-agent` and a sample app's source with its lockfile. An init script runs
   the build and powers off.
4. **Measure (about 45 minutes).**
   - Several builds in sandboxes, timing sandbox start to agent-ready and the full build (p50 and p95),
     against the same build in a container on the same instance.
   - From inside a sandbox, probe IMDS (`169.254.169.254`), a VPC address, the metadata database
     address and the parent's ports, and confirm public registry access works. Reboot the parent
     and repeat, to prove the rules come back.
   - Two builds at once, to check memory pool and slot behaviour.
5. **Teardown and write-up (about 30 minutes).** Terminate the instance, delete the role, instance
   profile and security group, and confirm no tagged instance or EBS volume is left. Record the
   results in this note.

### Left out of the first spike

- **A comparison with an EC2 build.** That needs the build AMI and the filtering proxy, which dev
  doesn't run. Use EC2 launch-to-ready figures as a rough stand-in.
- **Egress through the build proxy.** The spike checks what the sandbox can reach directly; a
  design would route sandbox traffic only to the proxy.

### Further exploration

- Read the Lambda MicroVMs networking, limits and pricing pages, and the ECS guide, before deciding
  whether Lambda MicroVMs deserve their own spike.
- If the spike passes, write a design: a sandbox executor behind the existing `Executor` boundary,
  how the parent's rules are enforced and tested on every boot, memory pool sizing on the
  control-plane host, and replacing that host with enclaves enabled. Each needs the user's approval.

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
