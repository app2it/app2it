---
title: Rollout
description: A suggested order for adopting app2it, from security review through a pilot to wider use.
sidebar:
  order: 4
---

This is a suggested order for when the code is released. Start small: a security review, one install, and a few builders with real apps.

1. **Review it.** Your security team starts with [data flows](/docs/security/data-flows/) and [known limits](/docs/security/limits/).
2. **Choose an owner and an account.** Name who owns the platform, and give it a dedicated AWS account in a supported Region.
3. **Pick a domain.** Apps get addresses under one platform domain, with a Route 53 hosted zone, such as `apps.example.com`.
4. **Install with least privilege.** Your security team applies a small bootstrap, and a restricted role installs the platform. See [permissions](/docs/security/permissions/).
5. **Connect sign-in.** Connect your identity provider, and add SCIM if you want accounts and teams to follow it.
6. **Set the checks.** See below.
7. **Pilot with a few builders.** Pick people with an app already stuck on a laptop, and have them deploy it.
8. **Widen it.** Add teams, make the [app inventory](/docs/evaluate/what-it-is/#whats-proven-and-what-isnt) part of your regular review once it's available, and watch usage and cost.

## Setting the checks

A new install starts with the secrets and owner checks in `block`, and the sign-in check in `report`, because single sign-on is connected after install. An upgrade keeps your existing settings. Switching the sign-in check to `block` once single sign-on is on means editing the host settings by hand today; a simpler way is planned.

For a pilot, you can put checks in `report` to see what they'd find in real apps, then move them to `block`. Block mode has been tested in automated tests but not yet on AWS, so try it in your pilot before relying on it.

## What to tell builders

- Build for Node. Python tools won't run on it today.
- Deploy with the CLI, and read the check messages if a deploy stops.
- Don't put secrets in code. Set them as project settings, and rotate any that were committed.
- Ask for sign-in to be on unless an app is meant to be public.

## What a successful pilot shows

- Builders got an app to a working address without help from your team.
- Your identity team did no work for each new app.
- You can name each app's owner, and see who uses it.
- The AWS bill matches what you expected.
- Someone on your team knows how to [run it](/docs/evaluate/operating/).

## Need help?

Email [hello@app2it.com](mailto:hello@app2it.com). This is a small project, so we don't promise response times or support terms.
