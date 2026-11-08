---
title: Releases
description: How releases are signed, verified, installed and rolled back.
sidebar:
  order: 12
---

Each app2it release is a set of files with a version (`vMAJOR.MINOR.PATCH`), a
checksum list and a signature over that list:

| File | What it is |
|---|---|
| `app2it-<os>-<arch>` | The CLI for macOS and Linux, arm64 and amd64 |
| `control-plane-linux-arm64.tar.gz` | The control plane and git server for the host |
| `build-agent-linux-arm64` | Unprivileged agent to bake into the disposable build AMI |
| `build-proxy-linux-arm64` | Filtering CONNECT proxy for its separate private AMI |
| `log-forwarder.zip` | The CloudWatch log forwarder (Lambda) |
| `install-control-plane.sh` | The host installer that `scripts/install.sh` and upgrades run |
| `sbom.cdx.json` | CycloneDX software bill of materials: every Go module in the build |
| `SHA256SUMS` | SHA-256 of every file above |
| `SHA256SUMS.sig` | cosign signature of `SHA256SUMS` |
| `NOTES.md` | The version's section of `CHANGELOG.md` |

Every binary reports its version: `app2it version`, and the daemons log it on
start (`build-agent --version` and `build-proxy --version` also work). There
is no telemetry. Connections go to your control plane, AWS and configured
build registries.

## Signing

While the repository is private, releases are signed with a **cosign key
pair** and **no transparency-log entry**. A keyless Sigstore signature would
publish the repository and workflow names in the public Rekor log. Once app2it
is public, releases can switch to keyless signing
(`COSIGN_KEYLESS=1 scripts/release.sh`), and `scripts/verify-release.sh
--keyless` checks those.

### One-time setup

1. Generate the key pair (cosign v2.6 or later), with a strong password:

   ```bash
   mkdir -p release && cd release
   cosign generate-key-pair       # writes cosign.key and cosign.pub
   ```

2. Commit `release/cosign.pub`. The release workflow checks each release
   against it, and operators use it to verify downloads.
3. Store the private key and its password as GitHub Actions secrets
   `COSIGN_PRIVATE_KEY` (the contents of `cosign.key`) and `COSIGN_PASSWORD`.
   Keep an offline backup of `cosign.key`, then delete the local copy. **Never
   commit `cosign.key`**; `.gitignore` blocks it.

To rotate the key, generate a new pair, replace the secrets and
`release/cosign.pub`, and note the change in the changelog. Releases signed
with the old key still verify with the old public key.

## Cutting a release

1. Run the full checks locally: `make test` and `make build`.
2. In `CHANGELOG.md`, rename **Unreleased** to `## vX.Y.Z — <date>` and start
   a new empty **Unreleased** section. Merge that change.
3. Tag the merge commit and push the tag:

   ```bash
   git tag -a vX.Y.Z -m "app2it vX.Y.Z"
   git push origin vX.Y.Z
   ```

4. The `release` workflow builds every file, signs `SHA256SUMS`, checks the
   signature against `release/cosign.pub`, and creates a **draft** GitHub
   release. A version with a suffix (`v1.2.0-rc.1`) is marked as a
   prerelease. Review the draft and publish it.

To build a release locally (for example to test the process), run
`scripts/release.sh vX.Y.Z`. It refuses uncommitted changes unless you pass
`--allow-dirty`, and signs only when `COSIGN_KEY` is set.

## Verifying and installing a release

```bash
gh release download vX.Y.Z --dir app2it-vX.Y.Z      # or download the files by hand
scripts/verify-release.sh app2it-vX.Y.Z --key release/cosign.pub
```

Install the platform from it, instead of building from the checkout:

```bash
APP2IT_RELEASE_DIR=app2it-vX.Y.Z APP2IT_RELEASE_KEY=release/cosign.pub \
  scripts/install.sh prod --admin-email platform-team@example.com
```

Upgrade a running installation the same way:

```bash
APP2IT_ENV=prod APP2IT_RELEASE_DIR=app2it-vX.Y.Z APP2IT_RELEASE_KEY=release/cosign.pub \
  scripts/upload-control-plane-release.sh
APP2IT_ENV=prod scripts/upgrade-control-plane.sh <release sha256> <installer sha256>
```

Both verify the signature and checksums before using any file. Record the
printed digests in `infra/aws/<env>.tfvars`. Builders install the CLI as
described in [Getting started](../users/getting-started.md#install-the-cli).

**Rollback:** run the upgrade again with the previous release's digests. Its
files are still in the bundle bucket, because uploads are content-addressed
and never overwritten. The metadata database migrates forward only, so check
the newer version's notes first: if it changed the schema, the older version
may not run against it, and restoring Aurora to a point in time before the
upgrade is the fallback.
