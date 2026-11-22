---
title: Try the demo
description: How invited guests sign in to the app2it demo, look around and deploy an app.
---

<!-- Draft, not published. The site sync doesn't copy docs/demo. Publish once the
demo's Okta org has seats for guests (it is full at 10 of 10 users), and once the CLI
has a public release for "Install the CLI from the releases page" to point to. -->

The app2it demo is a real installation, in its own AWS account, run the way a company would run
it. It's **invite only**: we create your account and send you a sign-in.

## Sign in

1. Open **https://api.app2it.net/console/** and sign in with the account from your invitation.
2. You land in the console. Your projects are in the **Demo guests** organization.

## Look around

- **welcome**: https://welcome.app2it.net, a protected app. It shows who you are and your role,
  as app2it reports them to the app. Open it in a private window and you're asked to sign in first.
- **stopped-example**: a deploy that app2it stopped because the app had no sign-in. Open it in the
  console to see the check and its message.

## Deploy your own app

You can own up to two projects, and one build runs at a time.

```bash
# Install the CLI from the releases page, then:
app2it login app2it.net --sso
cd my-app                        # a Node app that listens on $PORT
app2it init --org guests
app2it protect on                # the demo blocks apps without sign-in
git push app2it main
```

Your app goes live at `https://<project>.app2it.net`. Builds run on the shared host, and the
secrets, sign-in and owner checks are all set to block.

## Ground rules

- Don't deploy anything you wouldn't want an administrator to read. We can see every app, log and
  audit event.
- Apps and accounts may be reset without notice.
- Questions or problems: reply to your invitation.
