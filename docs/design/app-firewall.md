# A web firewall for apps

**Status:** approved December 29, 2026 (options 1B and 2A) and built. Tested on AWS the same day; see [Results](#results-december-29-2026).

## Problem

app2it puts AWS's web firewall (WAF) in front of its API, but not in front of the apps (D9 in the
[security review](security-review-2026-12.md)). Apps share one CloudFront distribution, and nothing there limits how
often one visitor may call them.

- **Cost and availability.** Each request to a public app can start or occupy a Lambda environment, and may reach the
  shared database. One script can run up a bill, or use up capacity that other apps need.
- **Known attackers and exploits.** Scanners try every public address for known holes. Apps built quickly by many people
  are more likely than most to have one.

Two things already help. AWS's basic protection against network floods is always on for CloudFront. Apps that require
app2it sign-in turn visitors away at the edge, before Lambda. This mostly concerns public apps.

## Proposal

**One firewall on the apps' CloudFront distribution, with three rules that rarely stop real use.** On by default, with
one setting to turn it off. Builders don't have to do anything.

| Rule | What it stops |
|---|---|
| Rate limit | More than 10,000 requests in 5 minutes from one address to one app |
| Amazon's IP reputation list | Addresses that AWS has seen attacking or scanning |
| Amazon's known bad inputs | Requests that match known exploits |

## Cost

AWS [changes its prices](https://aws.amazon.com/waf/pricing/) on February 1, 2027:

| | Until January 31 | From February 1 |
|---|---:|---:|
| This firewall | $8 a month | about $7.30 a month |
| Each million requests | $0.60 | $0.60 |
| The API's existing firewall | $7 a month | about $7.30 a month |

From February, rules and Amazon's rule sets cost nothing extra, so leaving one out saves nothing. The firewall costs the
same while an installation is stopped with `scripts/idle.sh`. Low-use apps won't notice the charge for requests: the
demo had about 14,000 in December, which is less than 1 cent.

## Decision 1: which rules

| Option | For | Against |
|---|---|---|
| A. Rate limit and IP reputation, as for the API | Fewest surprises | Doesn't look for exploits |
| **B. Those two and known bad inputs (recommended)** | Stops well-known exploits. Same price from February | A small chance of blocking a real request |
| C. Those three and Amazon's common rule set | Broadest | **Breaks normal apps.** It blocks any request body over 8 KB, which includes most uploads, and text that looks like HTML |

## Decision 2: on or off by default

| Option | For | Against |
|---|---|---|
| **A. On, with `app_firewall = false` to turn it off (recommended)** | Installations are protected without anyone having to know about it | About $7.30 a month for each |
| B. Off until someone turns it on | No cost | The people who need it most won't know |

**For the demo I suggest off** after the test, because it has a cost target of its own and holds no real data.

## Why not the free CloudFront plan

CloudFront sells [fixed-price plans](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/flat-rate-pricing-plan.html)
that include a firewall, from $0 a month. app2it can't use the cheap ones. It needs its own caching and request rules,
which start with the $200 Business plan, and the edge data store that finds each app, which the free plan lacks.

## How it works

- **Where.** A firewall for CloudFront is a separate, global one, so the API's can't be reused. Terraform creates it in
  `us-east-1` and attaches it to the apps' distribution.
- **Counting by address and app.** People in one office often share one address. Counting each app separately keeps a
  busy app from locking the office out of the others. The limit is a setting, `app_rate_limit_per_5min`.
- **What a visitor sees.** Over the limit: HTTP 429 and a short text that says to wait a few minutes. The two Amazon
  rule sets answer with CloudFront's own 403 page. The guide for builders will explain both.
- **Speed.** AWS says the limit usually takes effect within 30 seconds, sometimes minutes. It's protection against
  floods, not an exact quota.
- **Scheduled jobs and the console** don't pass through it: jobs go straight to the app, and the API has its own firewall.
- **The installer** needs permission to manage this one firewall, by exact name. It fits AWS's size limits,
  even with the longest names allowed.

## What it doesn't do

- It isn't a substitute for safe code. It doesn't look for SQL injection or cross-site scripting.
- It doesn't stop an attack spread over many addresses. AWS's rules for that ask browsers to solve a challenge, which
  would break apps' own API calls.
- It has no rules per app, and no list of allowed countries or addresses. Those can come later if someone needs them.
- It keeps no log of its own. AWS shows counts, and samples from the last 3 hours.

## Testing

- **Without AWS:** the rules and their order, that the setting removes everything, and that the installer can manage only
  this firewall.
- **On the demo, with separate approval:** apps still work, including sign-in, an upload over 8 KB and a live stream.
  A burst over a temporary low limit gets a 429 on one app while another still answers. A harmless request that
  matches a known exploit gets a 403. A sign-in app answers both cases too. A deployment passes its first-request check. The
  restricted installer can create the firewall and remove it.

## Results, December 29, 2026

On the demo, as the restricted installer, with a temporary app opened through its preview address:

| Check | Without the firewall | With it |
|---|---|---|
| Page, query and JSON request | 200 | 200 |
| 27 KB form, 5 MB upload and 5 MB multipart upload | 200, all bytes arrived | 200, all bytes arrived |
| Three known exploit patterns, in a header, a query and a path | 200, reached the app | 403, didn't reach the app |
| An app that needs sign-in: a page, then an exploit pattern | Redirect to sign-in; not tried | Redirect to sign-in; 403 |
| Over the limit, set to 100 for the test | Not tried | 429 with the message, 34 seconds after the requests began. Two other apps still answered |

- **It took effect within about 20 seconds** of starting the Terraform apply, and the whole apply took a minute.
- **It runs before app2it's sign-in check** at the edge: the exploit pattern got a 403, not the redirect.
- **Turning it off failed at first.** Terraform tried to delete the firewall while it was still attached, which AWS
  refuses. It now detaches it first, and turning it off through the setting worked.
- **Not tested:** a live stream, a deployment made while the firewall is on, the IP reputation list with a listed address,
  and the default limit of 10,000.

## Size

Small: one Terraform file, the installer's permission, two settings and the guides. No change to app2it's own code.

## Decisions

1. **Rules:** B, rate limit, IP reputation and known bad inputs.
2. **Default:** A, on, with a setting to turn it off. Off on the demo after its test.
