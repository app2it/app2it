# Contributing to app2it

Thanks for your interest. app2it is a small project with one maintainer, so these rules aim to keep
your time and ours well spent.

## Ways to help

- **Report a bug:** open an issue with what you did, what you expected and what happened, plus the
  app2it version (`app2it version`) and anything from the logs that helps.
- **Suggest a feature:** open an issue that describes the problem first, then your idea.
- **Fix a bug or improve the docs:** send a pull request. A small, focused change is the easiest to
  review.
- **Build a feature or a larger change:** **open an issue first** and wait for a reply before writing
  the code, so you don't build something that can't be merged. Describe the design, including what
  it changes for installations that already run app2it.

**Security problems:** don't open a public issue. Email security@app2it.com
([SECURITY.md](SECURITY.md)).

## Making a change

1. Set up your machine with [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md).
2. Make the change on a branch of your fork. Add or update tests with it.
3. Update the guides in `docs/` when the change affects people who use, install or review app2it.
   The website is built from them.
4. Run the checks. Both must pass:

   ```bash
   make test
   make build
   ```

5. Sign off every commit (below) and open a pull request against `main`. Say what the change does
   and why, and link the issue.

Pull requests are **squash-merged**, so the commits on your branch don't need to be tidy, but the
pull request's title and description become the commit message.

## Sign your work (DCO)

app2it uses the [Developer Certificate of Origin](https://developercertificate.org), not a
contributor license agreement. By adding a `Signed-off-by` line to a commit, you certify that you
wrote the change, or otherwise have the right to submit it under the project's license.

```bash
git commit -s -m "Fix the thing"
```

This adds `Signed-off-by: Your Name <you@example.com>`, using your Git name and email. A check on
each pull request looks for the line on every commit. To sign off commits you've already made:

```bash
git rebase --signoff main
git push --force-with-lease
```

## AI-assisted contributions

You're welcome to use AI tools. You are responsible for the change as if you'd written every line:
understand it, test it, and be ready to explain it in review. Mention in the pull request if a tool
wrote a large part of it.

## License

app2it is licensed under [Apache-2.0](LICENSE). Contributions are accepted under the same license.
