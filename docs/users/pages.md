---
title: Single pages
description: Put one HTML file online with one command, share it, update it, and find out why an update was refused.
sidebar:
  order: 3
---

If you have one HTML file, such as a report, a diagram or a slide deck from an AI assistant, you can publish it without Git, a project or a build:

```bash
app2it publish architecture.html
```

```text
Published https://architecture-pg.apps.example.com

Only you can open it. To share it:
  with a person or team:   app2it protect grant --project architecture-pg --user <email> | --team <slug>
  with anyone:             app2it protect off --project architecture-pg --reason <text>
```

In the console, choose **New page** on the Projects page.

Use an [app](your-app.md) instead if you need a server, a database, scheduled jobs or more than one file.

## The address

A page is named after its file, or after its folder if the file is `index.html`. Choose another name with `--name`:

```bash
app2it publish architecture.html --name q1-plan    # https://q1-plan-pg.apps.example.com
```

**Every page's address ends in `-pg`,** so you can tell a page from an app. app2it adds it for you. Commands such as `rollback` and `protect` need the full name, `q1-plan-pg`.

A name can have up to 60 characters. Only one page on an installation can use it.

## Update a page

Run the same command again with the same name. The address stays the same, and visitors see the new version within a second or two. A new address can take up to a minute to work, so the command waits for it. The page is already saved, so you can stop waiting with Ctrl+C.

To put an earlier version back:

```bash
app2it rollback --project q1-plan-pg
```

The console's **Versions** tab lists every version, with **Restore** next to the earlier ones.

## What the file can contain

- **One HTML file of up to 10 MB,** saved as UTF-8 text.
- **Put styles, scripts and images inside the file,** or load them from a full web address. Nothing else is uploaded, so `<img src="chart.png">` shows a broken image. The CLI and the version's report warn you about files like this. They can't see files that a script loads.
- **Leave out passwords and API keys.** Everyone who can open a page can read its source. A deploy check looks for secrets, but it can't find them all.
- **A page can save data in the visitor's browser,** apart from every other page and app. It has no server to save data to.

## Who can open it

A new page is private to you. Share it with people or teams, and they sign in with your organization's single sign-on:

```bash
app2it protect grant --project q1-plan-pg --user ada@example.com
app2it protect --project q1-plan-pg      # who has access
```

With `--public`, anyone with the link can open a new page. If your platform requires sign-in, add `--reason`. The page stays private until a platform admin approves it.

- **Making a public page private takes a minute or two** to reach everyone.
- **app2it doesn't list who viewed a page.** It records sign-ins, not each view.
- **If your platform has no single sign-on,** it can't check who opens a page, so it accepts only pages that you publish as public.

## If an update is refused

The terminal shows the reason at once, and visitors keep seeing the version from before. For a page that already exists, the attempt is also kept, so you or a teammate can look at it later:

```bash
app2it deployments --project q1-plan-pg   # every attempt, who made it, and why it failed
app2it logs --project q1-plan-pg          # the report of the latest one
```

```text
14:02:07 # received 2.4 MB
14:02:07 # it looks like HTML
14:02:08 # check failed: secrets: possible secret at page.html:212 (rule aws-access-token). Remove it from the page, rotate it if it was ever shared, and publish again.
14:02:08 # nothing was published; visitors still see the version from before
```

The report never shows the secret itself, and app2it doesn't keep the refused file. Two kinds of attempt aren't listed: a file that the CLI refuses before uploading it, and a new page that was refused, because there is no page to attach it to.

## Limits

- Each person may own 100 pages in an organization. They don't count as projects. An organization owner can change the limit.
- To delete a page, run `app2it projects delete q1-plan-pg --confirm q1-plan-pg`. Its address usually stops working within about a minute, or a few minutes if many are deleted at once, and its versions are removed a few minutes later. Your platform team can recover them for 30 days.
