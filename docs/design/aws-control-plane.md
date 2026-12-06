# AWS control-plane hosting

Status: deployed October 14, 2026 (user-approved apply) at https://api.apps.example.com,
instance i-0123456789abcdef0. Verified: external route allowlist, build-container
isolation on the real host, hosted push → build → deploy → database → runtime
history, and repository backup to S3. Live log streaming awaits the forwarder.

Run the control-plane and Git daemons on one private Linux arm64 EC2 host in the
existing Aurora VPC. The build worker runs Docker containers on that host, matching
Lambda's arm64 runtime. This fits the current worker architecture; a managed task
platform without a container daemon would require replacing the executor first.

Use an internet-facing Application Load Balancer in two public AZ subnets, with
TLS for api.apps.example.com. The host has no public IP or inbound SSH; Systems Manager
provides administration. ALB security-group rules alone allow ports4000/8080.
Aurora remains private under its existing control-plane security-group rule.

Expose /api/* and /healthz to the control-plane target, /git/* to the Git target,
and only POST /internal/logs for the dedicated authenticated log receiver. Other
/internal/* endpoints must be denied by the public listener. Internal daemon calls
use loopback and the private internal token. The ALB idle timeout must exceed the
SSE heartbeat interval. The explicit api hostname overrides the app wildcard.

The initial host is a single instance; it does not provide control-plane HA.
Use encrypted gp3 storage, persistent Git repositories and systemd supervision.
Keep deployment binaries versioned in S3 with checksums. Runtime configuration
and bootstrap credentials belong in Secrets Manager, fetched by the instance role
at startup; neither cloud-init nor a public output should contain token values.

Require IMDSv2 with hop limit1, and explicitly block build-container metadata
access in the Docker forwarding chain. Limit build memory/CPU and prevent elevated
container privileges. Verify credential isolation on the real host before allowing
multi-tenant production builds. This is a verification requirement, not yet done.

Hosting requires new recurring EC2, EBS, ALB and public IPv4 charges in addition
to the already provisioned Aurora/NAT/endpoint costs. Produce a concrete Terraform
plan and estimate before applying. The domain is now ACTIVE and public DNS responds; ACM wildcard issuance succeeded.

Repository backup/restore is implemented (`infra/aws/backups.tf`).
Remaining preparation: release upload,
deployment plan, forwarder integration, and end-to-end verification. Metadata
credentials and configuration generation are done:

```sh
scripts/tf.sh dev output -raw control_plane_env |
  go run ./cmd/host-config --secret-id "$(scripts/tf.sh dev output -raw control_plane_config_secret_arn)" \
    --public-url "$(scripts/tf.sh dev output -raw control_plane_public_url)" \
    --admin-email ops@example.com [--log-ingest-secret <forwarder ingest secret ARN>]
```

Once the API answers, `host-config --secret-id … --public-url … --retire-bootstrap-admin
--admin-token-file <file>` gives the first admin a token of their own and
retires the bootstrap token. `scripts/install.sh` runs all of this; see
[`docs/operators/install.md`](../operators/install.md).

The installer's control-plane unit runs `control-plane init-metadata` as
ExecStartPre, which gives the metadata database (`<prefix>_control_plane`, prefix `app2it` unless `database_name_prefix` says otherwise) to the `<prefix>_metadata` role.

Verified AWS references:
- ALB requires public subnets across at least two AZs:
  https://docs.aws.amazon.com/elasticloadbalancing/latest/application/application-load-balancers.html
- EC2 metadata options and container hop-limit behavior:
  https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/configuring-instance-metadata-options.html

Prepared resources: hosting.tf supplies the private EC2/SSM compute, and
hosting-edge.tf supplies a second public AZ subnet, TLS certificate/DNS, ALB
with120second idle timeout, default404 and API/Git/POST-ingest route allowlists.
All remain disabled. Bootstrap, secrets, recovery, cost review, deployed services
and real-host credential-isolation verification are still required.

Incremental cost estimate is in [aws-hosting-costs.md](aws-hosting-costs.md).
The draft now selects non-burstable m7g.large rather than t4g.large.
Installer draft is scripts/install-control-plane.sh; it has passed shell syntax
validation but has not been run on Amazon Linux. Dedicated config-secret access
is prepared in Terraform, with no secret values in userdata or public outputs.

## Releases and deployment runbook

Releases are content-addressed in the bundle bucket:
`releases/control-plane/<sha256>.tar.gz` and `releases/installer/<sha256>.sh`.
`scripts/upload-control-plane-release.sh` builds, uploads (skipping existing
keys) and prints both digests. Terraform renders the first-boot script from
them (`templates/control-plane-bootstrap.sh.tftpl`). That script verifies both
digests, waits up to 60 minutes for the configuration secret and runs the
installer. The instance ignores later user-data and AMI changes, so a new
release never replaces the host or its repository disk.

First deployment (each apply needs explicit approval):

1. `scripts/upload-control-plane-release.sh`; set `enable_control_plane_host = true`
   and both digests in `infra/aws/<env>.tfvars`; `scripts/tf.sh <env> plan`; review;
   `scripts/tf.sh <env> apply` (no saved plans: the wrapper passes variables).
2. Write the configuration with `cmd/host-config` (see above). The waiting
   bootstrap then installs and starts the daemons. `init-metadata` gives
   `<prefix>_control_plane` to `<prefix>_metadata` and migrates it.
3. Verify from outside: `https://api.<domain>/healthz` → 200; `/internal/deploy`
   and other `/internal/*` paths → 404 from the ALB; `GET /internal/logs` → 404.
4. Verify on the host (SSM session): both units are active; `journalctl -t app2it-bootstrap`;
   a build container cannot reach 169.254.169.254, the VPC or host ports;
   Git push, deploy and `app2it logs` work; and after a push the repository
   appears under `s3://<repo backup bucket>/repos/`.

Upgrading a running host (both scripts act on `APP2IT_ENV`, default `dev`, and
stop unless your credentials are for that environment's account):
`scripts/upload-control-plane-release.sh`, then
`scripts/upgrade-control-plane.sh <release sha256> <installer sha256>`, which
runs the bootstrap's verified download-and-install steps through SSM
`AWS-RunShellScript`. Record the installed digests in `infra/aws/<env>.tfvars`.
Rotate generated credentials with `host-config --rotate`, then upgrade or
restart the daemons. The installer is idempotent; it restarts both daemons, and
the git server flushes pending backups on stop.

### OS patching

The installer enables `app2it-os-patch.timer`. Every Sunday at 10:00 UTC (plus
up to 30 minutes of random delay) it runs `dnf -y --releasever=latest upgrade`
and reboots only when `dnf needs-restarting -r` reports that the kernel or a
core library changed. The API, Git pushes, deployments and sign-in to protected
apps are unavailable for one to three minutes during a reboot; deployed apps
keep serving from Lambda and CloudFront. A build or deployment running at that
moment fails and must be retried. Hosts installed before the timer existed get the timer on
their next `upgrade-control-plane.sh`.

- Check it: `systemctl list-timers app2it-os-patch.timer` and
  `journalctl -u app2it-os-patch`.
- Patch now: `systemctl start app2it-os-patch.service`.
- Pending security updates: `dnf --releasever=latest updateinfo list --security`.

## Development pause and restart

On October 13, 2026, the user authorized stopping only Aurora for an approximately
24-hour break. The stop request was accepted; shutdown is asynchronous. Keep the
NAT gateway, public IP, Secrets Manager endpoint, VPC, routing, certificates, S3,
IAM and Terraform state in place. The hosting server, ALB and log forwarder remain
undeployed. Do not destroy the stack or disable databases for this pause.

Check the current database status:

```sh
aws rds describe-db-clusters --db-cluster-identifier app2it-dev-aurora --region us-east-1 --query 'DBClusters[0].Status' --output text
```

If `stopping`, wait for `stopped`. If `stopped`, restart:

```sh
aws rds start-db-cluster --db-cluster-identifier app2it-dev-aurora --region us-east-1 --query 'DBCluster.Status' --output text
aws rds wait db-cluster-available --db-cluster-identifier app2it-dev-aurora --region us-east-1
```

If `starting`, use the availability waiter. If `available`, no start is needed.
Wait for availability before running database tests or starting daemons. A waiter
timeout does not necessarily mean startup failed: recheck status and wait again.
Stop/start preserves databases and configuration; no Terraform apply is required.
Regenerate any saved Terraform plans before future infrastructure changes.

Stopped Aurora incurs storage and backup charges, but no DB instance-hour charges.
AWS automatically restarts it after seven days; this is a short pause, not a
permanent cost suspension. NAT and endpoint hourly charges continue throughout.
See [AWS Aurora stop/start documentation](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/aurora-cluster-stop-start.html).
