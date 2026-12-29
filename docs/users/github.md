---
title: Deploying from GitHub
description: Deploy from a connected GitHub repository, with commit statuses and pull request comments.
sidebar:
  order: 8
---

If your platform team has set up the app2it GitHub App, a project can deploy
from a GitHub repository instead of `git push app2it`.

1. Run `app2it github` in the project, or open its **Settings** in the console. It shows two lines like these. Add them to
   `app2it.toml` on the repository's default branch:

   ```toml
   [github]
   projects = ["prj_0123456789abcdef"]
   ```

2. Connect the repository. You need the maintainer role on the project:

   ```bash
   app2it github connect acme/shop
   ```

The lines show that someone who can change the repository agrees to the connection. The value is the project's ID, not its
name. Keep them there: you need them again if you reconnect. A project with a [root directory](configuration.md#monorepos) uses the
`app2it.toml` in that directory.

Then push to GitHub as usual:

- The default branch deploys to the live address (or waits for
  `app2it promote` with `app2it verify-first on`).
- Other branches deploy private previews; deleting the branch removes its
  preview. See [Previews](previews.md).
- Each commit gets a status check (`app2it`, `app2it/next` or `app2it/preview`),
  and pull requests get one comment naming the preview host. Open the preview
  with `app2it preview url <branch>`.

`git push app2it` is refused while the project is connected.
`app2it github disconnect` switches back.

Several projects can connect to the same repository. If they share an `app2it.toml`, list each ID in `projects`.

**Connected before v0.3.0?** The connection keeps working. Add the lines and connect again to confirm it; until then it's on
your administrator's list of apps that need attention.
