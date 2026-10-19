# Deploying from GitHub

If your platform team has set up the appit GitHub App, a project can deploy
from a GitHub repository instead of `git push appit`:

```bash
appit github connect acme/shop     # needs the maintainer role
```

Then push to GitHub as usual:

- The default branch deploys to the live address (or waits for
  `appit promote` with `appit verify-first on`).
- Other branches deploy private previews; deleting the branch removes its
  preview. See [Previews](previews.md).
- Each commit gets a status check (`appit`, `appit/next` or `appit/preview`),
  and pull requests get one comment naming the preview host. Open the preview
  with `appit preview url <branch>`.

`git push appit` is refused while the project is connected.
`appit github disconnect` switches back. Monorepos: several projects can
connect to the same repository.
