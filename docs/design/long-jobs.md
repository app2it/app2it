# Jobs longer than 30 seconds

**Status:** approved December 28, 2026, with option A. Built,
and tested on the demo the same day.

## Problem

`app2it.toml` accepts a job `timeout` up to 15 minutes, but every job is cut off at 30 seconds
([demo test](jobs-app-sign-in.md#demo-test-december-28-2026)). Three limits are in the way:

| Limit | Today | Most it allows |
|---|---|---|
| Lambda's request timeout, set for each release | 30 seconds | 15 minutes |
| CloudFront's wait for an answer | 60 seconds | 120 seconds per origin, more on request |
| app2it's own wait | the job's `timeout` | 15 minutes |

## Options

| Option | For | Against |
|---|---|---|
| **A. Call the app's Lambda address directly, skipping CloudFront (recommended)** | Up to 15 minutes. Builders change nothing. No Terraform change | app2it may call every app directly |
| B. Raise both limits, still through CloudFront | Small change | 2 minutes at most without a quota request to AWS. Needs a Terraform apply |
| C. The app answers at once and works in the background | No long request | Lambda may stop an idle app's environment, so work could be lost. app2it can't tell whether the job succeeded. Every builder must write it |

## Design (A)

**Permission.** app2it already writes each app's access policy, which lets only CloudFront call it. It adds a second
entry: app2it's own role may call the live endpoint, not previews or the next host. app2it could already give itself this,
so it gains no new power. The policy is updated for existing apps when app2it starts, so an upgrade is enough.

**The call.** app2it signs the request with its AWS role (SigV4) and sends it to the live endpoint. It adds
`X-Forwarded-Host` with the app's public name, as the edge does. The job headers and signature don't change, so the SDK
check from [jobs on apps with app sign-in](jobs-app-sign-in.md) still applies. The sign-in cookie that the scheduler
sends today is no longer needed and is removed. Installations without CloudFront routing keep calling the app as today.

**Time limit.** A release gets a Lambda request timeout equal to its longest job `timeout`, and never less than today's 30
seconds. It changes on the app's next deploy. Until then a longer job still fails at 30 seconds, and its history says to
deploy again.

**Restarts.** An app2it upgrade or restart waits only a few seconds for running jobs. The app may finish
the work, but app2it can't see it. When app2it starts, it marks such runs as "interrupted: app2it restarted". It doesn't
run them again, because the work may be done. Today they would stay unfinished in the history.

## Side effects

- In an app with a long job, a visitor's slow request may also run longer in Lambda. The visitor still gets an
  error from CloudFront after 60 seconds, instead of after 30.
- A long job keeps an environment running, which costs memory time for as long as it runs.

## Proven first

A temporary function in AWS, December 28, 2026, with a 15-minute limit. Signed requests sent nothing until their answer:

| Request | Result |
|---|---|
| 75 seconds, 6 minutes and 14 minutes | 200, on time |
| 16 minutes | 504 from Lambda after 15 minutes |
| Unsigned | 403 |
| What the app received | No `Authorization` header and no session token. `X-Forwarded-Host` arrived as sent |

app2it's own signing code also passed there, with encoded characters in the path and query.

The control plane reaches Lambda through a network that may drop connections idle for 350 seconds. Go sends TCP keepalives
well within that. The demo test confirmed it for 10 minutes.

## Tests

- **Scheduler and router:** the signed call, the forwarded host, no sign-in cookie, the policy's two entries, the release's
  timeout, and interrupted runs after a restart.
- **On the demo:** see below.

## Demo test, December 28, 2026

Release `18c9f82`, with a Node (Express) app and a Python (FastAPI) app, both with app sign-in and the SDK's middleware.
Upgrading was enough: the control plane added itself to the existing apps' access policies.

| Check | Node | Python |
|---|---|---|
| Request limit, from a longest job of 12 minutes | 720 seconds | 720 seconds |
| 75-second and 10-minute jobs | 204 | 204 |
| Job every two minutes, six runs | 204 | 204 |
| 60-second job with a 45-second `timeout` | Failed with the reason; the app finished the work | Same |
| Unsigned call to the Lambda address, and to the public one | 403, 401 | 403, 401 |

The apps saw the job's name and their public host, and no user, cookie, identity or AWS signature.

**Not tested on an installation:** a restart during a job, and an app that wasn't deployed again after the upgrade. Unit
tests cover both.

## Not included

- Jobs longer than 15 minutes, which is Lambda's limit for web functions.
- Automatic retries.

## Sources

- `aws lambda-web create-web-function help`: `timeoutSeconds` is 3 to 900, default 30 (read December 28, 2026)
- [CloudFront quotas](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/cloudfront-limits.html): response
  timeout. AWS's pages disagree on the maximum, so check the account's quota before choosing B
- [Policy evaluation in one account](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_evaluation-logic_policy-eval-basics.html)
- [NAT gateway idle timeout](https://docs.aws.amazon.com/vpc/latest/userguide/nat-gateway-troubleshooting.html)
