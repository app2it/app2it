# Build and verify release artifacts

Run `scripts/release.sh` to build the CLI for darwin-arm64, darwin-amd64,
linux-amd64 and linux-arm64. Artifacts and SHA256SUMS are in `dist/cli/`.
All targets use CGO_ENABLED=0; Linux executables are statically linked.

Verify the downloaded artifact against SHA256SUMS before installing it. On
macOS use `shasum -a 256`; on Linux use `sha256sum`. Install the matching binary
as `appit` on your PATH, make it executable, and run `appit version`.
`appit --help` lists the commands; `appit <command> --help` documents each one.
In a terminal, `appit deploy` shows live progress until the app is live; in
scripts it returns once queued unless you pass `--wait` (D24).
Builds are local artifacts, not a published GitHub release.

`scripts/build-control-plane.sh` builds Linux arm64 control-plane and git-server
executables, a SHA256SUMS manifest, and a tar.gz bundle with its own checksum.
`scripts/build-log-forwarder.sh` builds the classic Lambda bootstrap zip with
its executable file mode preserved. These outputs are deployment inputs; they
do not provision hosts, install services or create credentials.
`scripts/upload-control-plane-release.sh` uploads the daemon bundle and the
installer to the private bundle bucket under content-addressed keys and prints
the digests Terraform needs. See the runbook in
[aws-control-plane.md](design/aws-control-plane.md#releases-and-deployment-runbook).

The active hosting design and remaining deployment gates are in
[aws-control-plane.md](design/aws-control-plane.md).
