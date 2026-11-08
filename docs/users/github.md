---
title: Deploying from GitHub
description: Deploy from a connected GitHub repository, with commit statuses and pull request comments.
sidebar:
  order: 8
---

If your platform team has set up the app2it GitHub App, a project can deploy
from a GitHub repository instead of `git push app2it`:

```bash
app2it github connect acme/shop     # needs the maintainer role
```

Then push to GitHub as usual:

- The default branch deploys to the live address (or waits for
  `app2it promote` with `app2it verify-first on`).
- Other branches deploy private previews; deleting the branch removes its
  preview. See [Previews](previews.md).
- Each commit gets a status check (`app2it`, `app2it/next` or `app2it/preview`),
  and pull requests get one comment naming the preview host. Open the preview
  with `app2it preview url <branch>`.

`git push app2it` is refused while the project is connected.
`app2it github disconnect` switches back. Monorepos: several projects can
connect to the same repository.
