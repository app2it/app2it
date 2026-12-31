---
title: Moving an app off app2it
description: When an app outgrows the platform, what moves easily and what needs work.
sidebar:
  order: 7
---

An app that takes off can move to dedicated infrastructure. It's an ordinary Node server in your own Git repository, so there's no proprietary runtime to untangle. Some parts do need work. We haven't run this move end to end yet, so treat this page as a checklist.

| Part | How it moves |
|---|---|
| Code | It's already yours in Git. Clone it from app2it, or keep using your GitHub repository |
| Runtime | A normal Node HTTP server that reads `PORT`. Run it anywhere that runs Node |
| Database | Standard PostgreSQL. Read the URL with `app2it db info --url`, and copy it with your usual Postgres tools |
| Settings | Set them again in the new environment. Secret values are write-only, so take them from wherever you originally keep them |
| Scheduled jobs | Recreate them. app2it's jobs are POST requests to your app on a schedule, and they're signed by the platform |
| Deploy tasks | Call the same routes from your new deploy process |
| Sign-in | **This needs the most work.** See below |
| Address | Apps use `<project>.<your domain>`. Point people or a redirect at the new address |

## Sign-in

A protected app relies on app2it at the edge. Visitors sign in through app2it, which passes the app a signed token saying who they are. Once the app leaves, you need to:

1. Add sign-in through your identity provider, or another service in front of the app.
2. Replace the code that reads app2it's identity token.
3. Decide how the roles you granted in app2it carry over.

Your identity provider's accounts and groups stay as they are, because app2it never held your people's passwords.

## Keep moved apps visible

Tell your platform team when an app moves, so they can delete its project and remove it from your list of apps. Deleting a project that has a database requires destroying that database first, so copy your data and confirm it before you delete anything.
