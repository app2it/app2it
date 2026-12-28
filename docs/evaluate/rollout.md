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
5. **Connect sign-in.** The recommended setup with Okta is one app that does both OpenID Connect sign-in and SCIM provisioning, so accounts and teams follow its assignments. See [Single sign-on](../operators/sso.md#recommended-setup-one-okta-app-for-sign-in-and-provisioning).
6. **Set the checks.** See below.
7. **Pilot with a few builders.** Pick people with an app already stuck on a laptop, and have them deploy it.
8. **Widen it.** Add teams, make the [app inventory](../operators/app-inventory.md) part of your regular review, and watch usage and cost.

## Setting the checks

A new install starts with the secrets and owner checks in `block`. The sign-in check starts in `block` if you set up single sign-on at install, and in `report` if you connect it later; one command then switches it. An upgrade keeps your existing settings.

For a pilot, you can put checks in `report` to see what they'd find in real apps, then move them to `block`. Block mode has been tested on AWS, including an admin override, so a pilot is a good time to switch to it.

## What to tell builders

- Build for Node. Python (FastAPI, Flask, Django) is a preview that an administrator has to allow, and
  Streamlit won't run.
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
