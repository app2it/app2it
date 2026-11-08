# CLI distribution and connecting to an instance

Status: **notes, recorded November 7, 2026.** The user asked for the gaps and the work to be written
down. This isn't approved for implementation yet. The work is assigned to the launch spec's phase 1
and its code release (D97).

app2it ships one generic CLI, and each organization runs its own instance. Two problems follow:
people need an easy, trustworthy way to install the CLI, and the CLI needs to know which instance to
talk to.

## How releases work today

`.github/workflows/release.yml` runs when a `v*` tag is pushed. It:

1. Builds the console and runs `go vet` and `go build`.
2. Runs `scripts/release.sh`, which builds the CLI for `darwin-arm64`, `darwin-amd64`, `linux-arm64`
   and `linux-amd64`, plus the control plane, build agent, proxy, log forwarder and host installer.
3. Writes `SHA256SUMS` and a CycloneDX SBOM, and signs the checksums with a cosign key.
4. Verifies the signature against `release/cosign.pub`.
5. Creates a **draft** GitHub release for a person to review and publish.

`scripts/release.sh` refuses a version with no `CHANGELOG.md` section, and refuses uncommitted changes
unless given `--allow-dirty`.

**It has never run.** The repository has no tags or releases. A local test on November 7 stopped at
the changelog check, so the build itself hasn't been tested since the rename.

## How the CLI is installed today

`docs/users/getting-started.md` describes four manual steps: download the binary for your platform,
verify the signature with cosign, check `SHA256SUMS`, and copy the binary onto `PATH`. There's no
install script or package manager.

## How the CLI finds its instance today

| Source, in order of precedence | Use |
|---|---|
| `--api-url` on a command | One command |
| `APP2IT_API_URL` and `APP2IT_TOKEN` | CI and agents |
| `credentials.json`, written by `app2it login --api-url <url>` | Everyday use, on macOS under `~/Library/Application Support/app2it/` and on Linux under `~/.config/app2it/` |
| `http://localhost:4000` | The fallback when nothing is set |

Inside a project, the `app2it` Git remote supplies only the project's slug, not the instance.

## Gaps

**Done November 7, 2026, on private `main`:** G7, G8 and G11. `app2it login <domain>` discovers and confirms the instance through the public `/auth/browser/config` address and uses single sign-on when the instance has it; commands with no instance configured say how to log in; and the console has a **Connect the CLI** page. Not yet released to dev.

**Done November 7, 2026, on private `main`:** G13. Tokens go to the macOS Keychain or the Linux Secret Service, with `credentials.json` as the fallback and `APP2IT_TOKEN_STORE=file` to force it; file logins move to the store on the next command; and `app2it logout` revokes and removes the token. A real Keychain round trip passed on macOS; the Secret Service path is untested on a real Linux desktop. Also done: G10, commands inside a project use the instance in its Git remote, with each instance's token kept in the store, and the Git credential helper only answers with a token for the host Git asks about; and G12, the SDK sets `req.app2itUser` and keeps `req.appitUser`.

| # | Gap | Effect |
|---|---|---|
| G1 | The release workflow has never run, and the build is untested since the rename | The first public release could fail |
| G2 | Releases are drafts in the private repository | Nobody outside can download the CLI |
| G3 | Signing uses a private cosign key with no public log | Fine while private; keyless Sigstore signing is better once public |
| G4 | No install script | Four manual steps, including installing cosign |
| G5 | No Homebrew tap | macOS users can't run `brew install` |
| G6 | No Windows build | Windows builders can't use the CLI, except through WSL |
| G7 | The fallback address is `http://localhost:4000` | A new user who skips `--api-url` gets a confusing connection error |
| G8 | Login needs the full `https://api.<domain>` address | People are more likely to know `apps.example.com` |
| G9 | One instance at a time | Switching between instances means logging in again |
| G10 | The instance isn't taken from the project's Git remote | With two instances, a command can go to the wrong one |
| G11 | No page in the console showing how to connect the CLI | Platform teams have to explain the address and commands themselves |
| G12 | The SDK still sets `req.appitUser`, a rename leftover | The public SDK carries the old name |
| G13 | The CLI stores its token as plain text in `credentials.json` (mode `0600`), not in the system's credential store | File permissions stop other users, but not other programs running as the same user, or backups and synced folders that copy the config folder. Security reviewers may ask |

## What to build

### Releases (code release)

1. **A test release,** as the public repository is created. Add a changelog section, push `v0.1.0-rc.1`, and
   check every file: the CLI runs on each platform, and checksums and signature verify. (G1)
2. **Public releases.** Run the workflow in `app2it/app2it`, and publish rather than draft once a
   person has reviewed the draft. (G2)
3. **Keyless signing.** Switch to Sigstore with `COSIGN_KEYLESS=1`. `scripts/verify-release.sh
   --keyless` already supports it. Update the guide's verification step. (G3)
4. **A Windows build, optional.** Add `windows-amd64` and `windows-arm64` once the CLI is tested on
   Windows. (G6)

### Install script (code release)

`curl -fsSL https://app2it.com/install.sh | sh`, served from the site repository:

1. Detect macOS or Linux, and arm64 or amd64. Refuse anything else, with a message.
2. Find the latest release of `app2it/app2it`, or use `APP2IT_VERSION` to pin one.
3. Download that binary and `SHA256SUMS`, and **refuse to install on a checksum mismatch.**
4. If `cosign` is installed, verify the signature too, and say whether it did.
5. Install to `/usr/local/bin` if writable, otherwise `~/.local/bin`, and print where.
6. Run `app2it version`.

It's POSIX `sh` with no dependencies beyond `curl` or `wget`, `uname` and a checksum tool. It needs
tests on macOS and Linux, including a tampered binary. The guide keeps the manual steps for people
who don't pipe scripts into `sh`. (G4)

### Homebrew tap (code release)

`brew install app2it/tap/app2it`:

1. Create the public repository `app2it/homebrew-tap`, with `Formula/app2it.rb`. It points at the
   release binaries, one URL and SHA-256 per platform, and its test runs `app2it version`.
2. After each published release, the release workflow regenerates the formula and pushes it.
3. That push needs a credential, because the default workflow token can't write to another
   repository. **Default:** a fine-grained token scoped to `app2it/homebrew-tap` only, stored as a
   secret in `app2it/app2it`. A GitHub App avoids tying it to a person's account.
4. Create the tap at the code release, not before, so it never points at nothing.

Homebrew's main catalog, `brew install app2it`, needs the project to be better known first. (G5)

### Connecting to an instance (phase 1, before the code release)

These matter most for the agent path, where the launch spec expects login to be the hard part.

1. **Log in by platform domain.** `app2it login apps.example.com` works out the API address, confirms
   it's an app2it install by checking its discovery or health address, and saves it. A full URL still
   works. (G8)
2. **No localhost fallback.** With no address configured, the CLI says: "Run `app2it login <your
   platform domain>`. Your platform team can tell you the domain." Development keeps
   `APP2IT_API_URL=http://localhost:4000`. (G7)
3. **A "Connect the CLI" page in the console.** It shows that instance's exact install and login
   commands, with a copy button, and how to give an agent a token. (G11)
4. **An install script served by each instance,** at `https://api.<domain>/cli/install.sh`. It
   installs the public release, exactly like the generic script, then saves that instance's address.
   (G8, G11)
5. **Instance from the project.** Inside a project, use the instance in the `app2it` Git remote, and
   say so if it differs from the logged-in one. (G10)
6. **Named profiles, optional.** `app2it login apps.example.com --name work`, then `app2it use work`
   or `--profile work`. The existing single-instance `credentials.json` keeps working as the default
   profile. (G9)

### Token storage (phase 1 or the code release)

1. **Use the system credential store when there is one:** the macOS Keychain, the Linux Secret Service, and
   Windows Credential Manager if Windows builds come. `credentials.json` keeps the instance address and
   records which store holds the token.
2. **Fall back to the file** where no store is available, such as servers, containers and CI, and say so
   once at login. `APP2IT_TOKEN` keeps working and is never saved.
3. **Move existing logins** to the store on the next successful command, and remove the token from the
   file.
4. **`app2it logout`,** which deletes the saved token from wherever it is and, for SSO tokens, revokes it.
   Check first whether a logout command exists.
5. **Say how tokens are stored** in the security guide's sign-in page and the getting-started guide. (G13)

### Rename leftover (rename step 3b)

Have the SDK set `req.app2itUser`, keeping `req.appitUser` as an alias, and update the app sign-in
guide. (G12)

## Order

**Timing, decided November 7, 2026:** the first CLI release happens only when the public
`app2it/app2it` repository is created. The public release, the install script and the Homebrew tap
go out together then, not before. No test or private release is scheduled ahead of it.

1. Phase 1: connecting to an instance, items 1–3, then 5. These change the CLI and console, with
   tests and a user guide update. Items 1–3 are done. Token storage (G13) fits here too.
2. Rename step 3b: the SDK name.
3. Code release: the test release, then public releases with keyless signing, the install script,
   the Homebrew tap, the per-instance install script, and profiles if wanted.
4. Update `docs/users/getting-started.md` with each change, so the guide matches what ships.

Each step needs the user's approval before implementation, as usual.
