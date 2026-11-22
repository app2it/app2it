# Disposable build VMs (V2 E5 design spike)

October 15, 2026. **EC2 selected by the user (D41).**
The initial executor is implemented; AWS acceptance remains outstanding. See
[the operator guide](../operators/builds.md) for the implemented transport and
current limits. The lifecycle below records the original design targets.

**November 15, 2026:** AWS Nitro Sandboxes run Firecracker microVMs on ordinary EC2 instances without
a KVM host, which removes this spike's main objection to Firecracker. See
[the research note](../research/nitro-sandboxes-for-builds.md). Not yet a decision.

## Recommendation

Use one disposable Linux arm64 EC2 instance per build, initially On-Demand.
Keep the control plane responsible for authorization, deployment state,
secret resolution and release. Do not give the build VM an instance profile.
Firecracker remains an option if measured startup latency and utilization
justify operating a dedicated virtualization fleet.

This is an engineering recommendation from the current architecture and
the sources below, not a measured performance or cost result. No AWS
resources were created for this spike.

| Concern | Disposable EC2 | Firecracker fleet |
|---|---|---|
| Isolation boundary | AWS-managed VM per build | KVM microVM per build; operator maintains the host boundary |
| Operations | AMI, launch template, network, launcher and orphan reaper | Those concerns plus kernels/root filesystems, KVM hosts, jailer, TAP networking, scheduling and host patching |
| Startup | EC2 provisioning and guest startup; must benchmark end to end | Potentially lower microVM startup; published minimal-guest figures are not npm build readiness measurements |
| Capacity | EC2 quotas and regional availability; no idle build host required | Pre-provisioned host capacity and placement; idle hosts still cost money |
| Billing | Instance lifetime plus EBS/network; supported Linux On-Demand instances have a 60-second minimum | Host lifetime plus storage/network, amortized across builds |
| Fit for app2it | Native AWS orchestration; control plane can lose its container socket | Additional privileged host service and failure domain |

Firecracker requires Linux KVM; production guidance requires jailer or
comparably restrictive constraints. Bare-metal EC2 hosts are a conservative
hosting option, not a claim that Firecracker universally requires bare metal.
Do not assume nested virtualization support for an arbitrary EC2 family.

## Current code boundary

`pkg/builder/pool.go` fetches/extracts source, detects a plan, resolves project
env, calls `Executor.Run`, checks the entry, adds the trusted manifest and CA,
and uploads the zip. `Executor` currently accepts a local directory and
returns by mutating it. A remote implementation must transfer the finished
workspace back or introduce a separate remote-build boundary; merely adding
`RunInstances` around the existing container executor is insufficient.

The initial implementation preserves `Executor`: a remote
executor transfers the source and environment, executes the existing steps,
returns a bounded workspace archive, and extracts it through the bounded `buildvm.ReadArchive`.
The pool still creates the authoritative manifest, injects the database CA,
uploads the final artifact and deploys it. This transfers node_modules twice
but limits changes to the release path. Measure that cost before redesigning
artifact ownership. The local workspace watchdog alone cannot enforce guest
disk limits: use a bounded guest volume and bounded transfer/extraction too.

## Proposed trust boundary and lifecycle

1. Claim the deployment with the existing atomic store operation. Allocate a
   unique attempt ID, deadline and deployment/project/installation tags before
   launch. Persist enough identity for cleanup and restart recovery.
2. Launch only an operator-approved, pinned arm64 AMI and IAM-constrained launch parameters in
   dedicated build subnets, with encrypted EBS, delete-on-termination, no
   public IP and no instance profile. Disable IMDS after trusted bootstrap.
   Use a stable EC2 client token per attempt so retrying an ambiguous launch cannot duplicate it.
3. Bake the agent into the AMI. Disabling IMDS at launch would remove the
   ordinary cloud-init user-data retrieval path, so the implemented bootstrap
   uses the two-stage metadata configuration described below. The implemented
   transport uses per-attempt SSH client and host keys, with a
   forced agent command and host-key pinning. User data contains only those
   disposable keys; trusted bootstrap uses IMDSv2 without an instance role.
   The controller disables metadata and confirms the applied state before
   transferring any tenant material. No project secrets enter user data.
4. Run build scripts without guest root privileges. The guest must receive
   only this job's inputs. Never send the internal API token, Aurora admin
   secret, KMS permissions, release credentials or managed DATABASE_URL.
   Environment variables explicitly supplied by the project retain today's
   build semantics. No shared writable cache across projects.
5. Stream bounded logs over the authenticated connection. Accept output only
   for that attempt; cap archive bytes, expanded bytes, file count and log
   volume. Reject traversal, unsupported file types and escaping links using
   the existing safe archive primitives, extended where necessary. Treat all
   guest output and exit reports as untrusted.
6. Terminate on success, failure, cancellation and timeout using a cleanup
   context independent of the cancelled build context. A separate periodic
   reaper terminates expired, installation-tagged instances even after the
   launching controller dies. Cleanup must remain retryable after a failed
   termination request. Never reuse a guest for another build.

A compromised build may steal its own job inputs and forge its own output;
that is within the tenant's authority. It must not reach another job or AWS
credentials. No general-purpose privileged guest API may be exposed to build
scripts. Guest-level firewall rules alone are insufficient if guest root is
compromised: enforce egress outside the VM. Security groups are allow-only,
so unrestricted HTTPS egress does not establish a private-address deny list.
Use a separately enforced egress proxy/firewall, block direct routes to
control-plane, database, peered and endpoint networks, and cover IPv6 or
disable it. Permit the controller-initiated job channel separately. Validate
DNS rebinding, redirects and proxy CONNECT targets. Registry HTTPS remains
an exfiltration path for secrets intentionally supplied to that build.

## Implementation and acceptance gates

- Transport bootstrap is implemented as above. Review the launch
  IAM policy. Restrict AMI, subnet, security group and instance type;
  require installation tags; deny instance profiles. Scope termination by
  installation tags, never by tenant-supplied IDs alone.
- Implement a fake-backed EC2 lifecycle client and remote executor; cover
  ambiguous launch retries, wrong-attempt output, transfer bounds, deadline,
  controller restart, failed termination and successful orphan cleanup.
- Add Terraform for build networking, pinned launch inputs and least-privilege
  controller permissions. Keep the container executor available locally;
  never silently fall back to host builds if EC2 is unavailable.
- Before E4 HA, make attempts recoverable and fence stale workers. Existing
  database queue claims prevent concurrent claims, but do not fence a worker
  whose timeout/reaper has already invalidated its attempt. Global build
  quotas must be database-backed rather than per-process concurrency.
- With permission for a real-AWS test, verify no instance credentials, no
  cross-job access, denied metadata/VPC/IPv6 egress, allowed registry traffic,
  live logs, cancellation, restart cleanup and an actual deployed bundle.
  Verify both EC2 instances and EBS volumes are gone after each case.
- Measure launch-to-agent-ready, source transfer, install/build, output
  transfer and termination separately (p50/p95), along with billed instance
  seconds, storage and network cost. Compare with current container builds
  using the same lockfile and app. No latency SLO or price is asserted here.

## Sources and verification status

Primary documentation reviewed October 15, 2026; documentation evidence only:

- [AWS IMDS configuration](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/configuring-instance-metadata-options.html): metadata can be disabled; software depending on it then fails.
- [EC2 RunInstances](https://docs.aws.amazon.com/cli/latest/reference/ec2/run-instances.html): launch metadata options, client token and launch parameters.
- [EC2 On-Demand pricing](https://aws.amazon.com/ec2/pricing/on-demand/): billing granularity; no regional price estimate used.
- [Firecracker getting started](https://github.com/firecracker-microvm/firecracker/blob/main/docs/getting-started.md): KVM, guest kernel and filesystem requirements.
- [Firecracker production hosts](https://github.com/firecracker-microvm/firecracker/blob/main/docs/prod-host-setup.md): host hardening, jailer and resource isolation.

Unverified: provisioning latency, availability in each supported app2it region,
AMI bootstrap on AWS, network enforcement, IAM policy, cost and AWS failure drills.
These are implementation/acceptance gates, not completed controls.
