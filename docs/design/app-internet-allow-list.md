# An internet allow-list for apps

**Status:** proposed December 29, 2026. Not approved, nothing built.

## Problem

Any app can connect to any internet address (D10 in the [security review](security-review-2026-12.md)). If an app or one
of its packages is compromised, it can send the app's data and settings anywhere.

The review said this concerns apps with a database. **It concerns all of them.** On an installation with databases, app2it
connects every app to the private network, whether or not it uses one. That also means one control can cover every app.

## Proposal

**A small filter that all apps' outside traffic must pass, with one list of allowed names for the installation.**

- Administrators keep the list, for example `api.stripe.com` or `*.slack.com`. An app can reach those names over HTTPS,
  its own database, and app2it's sign-in keys. Nothing else.
- An administrator can exempt an app, with a reason that goes in the audit log, as for the sign-in check today.
- Builders change nothing in their code.
- A report-only mode lists the names that apps use, so an administrator can make the list before blocking starts.

## Decision 1: how to filter

| Option | Added cost a month | For | Against |
|---|---:|---|---|
| **A. app2it's own transparent filter (recommended)** | about $4 | Works with any HTTPS client. No code changes | One list for the installation, not one per app. A small server to keep patched |
| B. A proxy that apps are told to use | about $4 | A list per app, and a clear error | Clients that ignore the proxy setting stop working. Node's own support is [still in development](https://nodejs.org/docs/latest-v24.x/api/http.html#built-in-proxy-support) |
| C. AWS Network Firewall | about $288, plus $0.065 per GB | AWS runs it | More than the whole base platform. It would replace the NAT gateway's charge, about $33 |
| D. Route 53 DNS Firewall | under $1 | Cheapest, nothing to run | Checks names only, so connecting straight to an IP address gets around it. It would also apply to the control plane, which shares the network |

AWS is also trying out a [proxy form of Network Firewall](https://aws.amazon.com/about-aws/whats-new/2026/08/aws-network-firewall-forward-proxy-preview/).
It's a preview in one Region, with no price yet. It's worth another look when it's released.

## Decision 2: which apps

| Option | For | Against |
|---|---|---|
| **A. Every app, with exemptions by an administrator (recommended)** | Nobody has to remember to turn it on for an app | An app that needs a new service waits for an administrator |
| B. Only the apps someone chooses | Disturbs less | The apps that need it most are the ones nobody thought about |

## Decision 3: on or off for new installations

| Option | For | Against |
|---|---|---|
| **A. Off, and recommended in the security guide (recommended)** | New installations work without anyone making a list | Not protected until someone turns it on |
| B. Report-only | The list of names starts at once | About $4 a month, for reports that may go unread |
| C. Blocking | Safest | The first app that calls an outside service fails, and builders won't know why |

This differs from the web firewall, which is on by default because it rarely stops real use. An allow-list stops
everything until someone fills it in.

## How it works

```text
limited app ── limited connector ─┬─ database (port 5432)
                                  └─ filter (port 443) ── NAT ── allowed names only
exempt app ─── today's connector ─┬─ database
                                  └─ NAT ── any address
```

- **Two connectors.** Each app's version names the connector it uses. Today there is one for all. A second gets its own
  subnets, whose only way out is the filter, and firewall rules that allow only the database and HTTPS.
- **The filter** is one `t4g.nano` without AWS credentials. It reads the name at the start of each encrypted connection
  and doesn't decrypt anything. It then **looks up that name itself and connects there**, so an app can't claim an
  allowed name while connecting somewhere else. It refuses private addresses and connections that hide or omit the name.
- **Much of it exists.** The build proxy (`pkg/buildproxy`) already has the list, the address checks and the limits.
  Reading the name and wildcards are new.
- **If the filter stops,** limited apps lose outside access but keep their database and visitors. It never falls back to
  open access.
- **Changing the list** takes effect without redeploying apps. Exempting an app takes a redeploy, because the connector
  belongs to the version.

## What it doesn't do

- **It doesn't make data theft impossible.** A compromised app can still use an allowed service, such as the attacker's
  own account at a storage provider on the list, or answer its own visitors with the data. Avoid broad names such as
  `*.amazonaws.com`.
- **It doesn't stop data hidden in DNS lookups.** AWS's resolver answers them outside the filter.
- **Only HTTPS on port 443.** An app that sends mail over SMTP, or uses a database elsewhere, needs an exemption.
- **Blocked connections look like network errors in the app.** The filter's log shows the name but not which app, because
  apps share network addresses. The builder guide would have to explain this.
- **It needs databases turned on.** Without them there is no private network, and apps connect to the internet directly.
- It doesn't cover builds, which have their own controls.

## Cost

| | A month |
|---|---:|
| Filter, one `t4g.nano` | $3.07 |
| Its 8 GB disk | $0.64 |
| Second connector | No charge found in AWS's price list; to be confirmed |

Traffic pays the same NAT charge as today. The filter stops with the installation if `scripts/idle.sh` is taught to.

## To prove first

AWS's documentation doesn't settle these, and the design depends on them. A test with temporary resources, about an hour
and well under a dollar, comes before any building:

1. One function's traffic really leaves only through its connector, also with IPv6 and with direct IP addresses.
2. Two connectors with different subnets and rules work side by side in one network.
3. A connector's traffic follows its subnet's route to a filtering server.
4. Whether functions use the network's own DNS resolver.
5. How many connectors an account may have. This needs two.

If the first or third fails, option A doesn't work, and the choice is between B and C.

## Testing

- **Without AWS:** the filter's name reading, wildcards, forged and hidden names, and private addresses; exemptions and
  their audit entries; the Terraform rules.
- **On the demo, with separate approval:** a limited Node app and a limited Python app reach their database, an allowed
  name and app2it sign-in. They can't reach another name, an IP address, or another port. An exempt app can. Stopping
  the filter closes access rather than opening it.

## Size

Large, in three pull requests: the AWS test's results and the filter; the network, installer permissions and server image;
then exemptions in the API, CLI and console, report-only mode and the guides.

## Is it worth it?

It's the last item from the security review, rated low. It matters most to installations whose apps hold customer data.
Nobody else runs app2it yet, so waiting costs little. The AWS test is cheap and settles whether the recommended way works,
so I suggest doing that next and deciding about the build afterwards.

## Decisions needed

1. **Filter:** A, app2it's own transparent filter.
2. **Apps:** A, every app, with exemptions by an administrator.
3. **New installations:** A, off, and recommended in the security guide.
