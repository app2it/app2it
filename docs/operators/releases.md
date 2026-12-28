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
| `control-plane-linux-arm64.tar.gz` | The control plane, git server, secrets scanner and build agent for the host |
| `build-agent-linux-arm64` | Unprivileged agent to bake into the disposable build AMI |
| `build-proxy-linux-arm64` | Filtering CONNECT proxy for its separate private AMI |
| `log-forwarder.zip` | The CloudWatch log forwarder (Lambda) |
| `install-control-plane.sh` | The host installer that `scripts/install.sh` and upgrades run |
| `sbom.cdx.json` | CycloneDX software bill of materials: every Go module in the build |
| `SHA256SUMS` | SHA-256 of every file above |
| `SHA256SUMS.sigstore.json` | Keyless cosign signature of `SHA256SUMS` |

The release's notes on GitHub are the version's section of `CHANGELOG.md`.

Every binary reports its version: `app2it version`, and the daemons log it on
start (`build-agent --version` and `build-proxy --version` also work). There
is no telemetry. Connections go to your control plane, AWS and configured
build registries.

## Signing

Releases are signed with [Sigstore](https://www.sigstore.dev/) keyless signing.
The signature names the GitHub Actions workflow and version tag that built the
release, and is recorded in Sigstore's public log, so there is no signing key to
store, rotate or lose. `scripts/verify-release.sh <dir> --official vX.Y.Z` accepts
only a release built by `.github/workflows/release.yml` in `app2it/app2it` for
that tag.

If you build and sign your own releases, set `COSIGN_KEY` when running
`scripts/release.sh`, and verify them with `--key <your cosign.pub>`.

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
   signature, and creates a **draft** GitHub
   release. A version with a suffix (`v1.2.0-rc.1`) is marked as a
   prerelease, and uses the notes for `v1.2.0` unless it has its own section. Review the draft and publish it.
5. Run the `update` workflow in `app2it/homebrew-tap`, or wait for its daily run.
   It checks the signature and points the Homebrew formula at the new version.

To build a release locally (for example to test the process), run
`scripts/release.sh vX.Y.Z`. It refuses uncommitted changes unless you pass
`--allow-dirty`, and signs only when `COSIGN_KEY` or `COSIGN_KEYLESS=1` is set.

## Verifying and installing a release

From a checkout of the same version, with [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) 2.6 or later:

```bash
git checkout vX.Y.Z
gh release download vX.Y.Z --repo app2it/app2it --dir app2it-vX.Y.Z      # or download the files by hand
scripts/verify-release.sh app2it-vX.Y.Z --official vX.Y.Z
```

Install the platform from it, instead of building from the checkout:

```bash
APP2IT_RELEASE_DIR=app2it-vX.Y.Z APP2IT_RELEASE_VERSION=vX.Y.Z \
  scripts/install.sh prod --admin-email platform-team@example.com
```

Upgrade a running installation the same way:

```bash
APP2IT_ENV=prod APP2IT_RELEASE_DIR=app2it-vX.Y.Z APP2IT_RELEASE_VERSION=vX.Y.Z \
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
