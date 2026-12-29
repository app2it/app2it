# Security review — December 28, 2026

Scope: what was added since the [October 14 review](security-review.md): browser sessions and the
console, app sign-in, organizations, scoped tokens and service accounts, SCIM, the GitHub App, previews,
CodeBuild builds, deploy checks, scheduled jobs, database exports, project deletion, and the Terraform and
installer behind them.

Method: reading the code by attack surface, then a failing test for each suspected problem before
changing anything. `govulncheck` and `npm audit` (console and Node SDK) found no known vulnerabilities.
Nothing was tested against an installation, and this is a review by the project itself, not an
independent one.

A problem is listed here only once it has a fix, or when it is a known limit that needs none at once.

## Fixed

| # | Severity | Finding | Fix |
|---|---|---|---|
| D1 | Medium | **An app could set the console's session cookie.** Apps and the console share a parent domain, and the cookie had an ordinary name. An app could lock a visitor out of the console, or sign a signed-out visitor in to the attacker's account. It couldn't read anyone's session. | The cookies are named `__Host-…`, which browsers accept only from the console's own host. `TestConsoleIgnoresCookiesFromApps`. |
| D2 | Medium | **A sign-in could finish in another browser.** The `state` value was checked, but not that this browser had started the sign-in, so a link could sign someone in to another person's account. | `state` is tied to a secret cookie in the browser. `TestSignInBelongsToItsBrowser`. |
| D3 | Medium | **Scoped tokens could change app sign-in.** The guides say they can't. A project owner's token without a role limit could turn sign-in off or grant access to the app. | Refused. `TestScopedTokenCannotChangeAppSignIn`. |
| D4 | Low | **Git size limits came before decompression,** and clones had none. A signed-in person could make the Git server use a lot of memory. | The limits apply before and after decompression. `TestRequestLimitsApplyAfterDecompression`. A pack's own compressed deltas can still use much memory, so the installer now has Linux stop the Git server first when memory runs out. |
| D13 | High | **Connecting a GitHub repository didn't check the person's access to it,** only that the GitHub App was installed there. | The repository's `app2it.toml` must name the project's ID on the default branch. An ID, because a deleted project's name can be used again. Older connections keep working and are listed for administrators. `TestConnectNeedsTheRepositoryToNameTheProject`. |
| D5 | Low–Medium | **Tokens never expired unless asked to.** | New ones last 90 days, administrators can set a maximum, and they can list and revoke anyone's tokens. Without a maximum, people can still ask for one that never expires. Without single sign-on, a person's sign-in token doesn't expire by default, because nobody could replace the last administrator's. `TestTokenPolicy`. |
| D6 | Low–Medium | **Apps shared one runtime role by default** (S5), so an app could write to another's log group. | Each app has its own role, limited to its own logs. An administrator can still choose one shared role. See [app-roles.md](app-roles.md). |
| D7 | Low | **Nobody was told about security events.** They were only in the audit log. | Optional CloudWatch alarms that notify the customer's SNS topic. |
| D8 | Low | **app2it added no browser security headers to apps.** | AWS's managed set, which an app can override except for `nosniff`. No Content Security Policy, because it depends on the app. |
| D11 | Low | **App secrets were readable by people with access to the AWS account** (S8). | Encrypted with a key that only app2it and Lambda may use. See [app-secrets.md](app-secrets.md). |
| D12 | Low | **Terraform always created a test role that could read the database's administrator secret.** No app and no app2it service could use it. | Created only when `enable_database_test_role` is on, for our own tests. |

## Open

| # | Severity | Finding | Plan |
|---|---|---|---|
| D9 | Low | **The web firewall covers the API, not the apps.** | A rate limit and two of Amazon's rule sets for apps. Built and tested on AWS. See [app-firewall.md](app-firewall.md). |
| D10 | Low | **Apps can connect to any internet address.** First written as apps with a database; it concerns all of them. | Optional allow-list. Proposed in [app-internet-allow-list.md](app-internet-allow-list.md). |

## Checked, with no problem found

- **Console:** exact-origin and CSRF checks on every write, session expiry, and rechecks on long log streams.
- **App sign-in:** codes, state and cookies are bound to one host; the edge removes identity headers that a visitor sends.
- **Access:** role checks on every project, organization and admin route; SCIM; service accounts.
- **Names:** a project can't take another project's preview or next address.
- **Builds:** archive extraction, the build VM's network and user, each build's access to its own files only, and the build proxy.
- **Database:** a role per project, and exports that run as that role.
- **Infrastructure:** IAM policies, bucket policies, the release installer's checksum checks, and the GitHub workflows.
