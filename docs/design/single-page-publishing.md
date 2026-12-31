# Single-page publishing

**Status:** approved December 30, 2026. The [AWS test](#results-of-the-aws-test) passed the same day, and changed the
cache setting below. Everything is built, and the [load test](#results-of-the-load-test) passed.

## Problem

Putting one HTML file online takes a folder, a Git repository, a project, a push and a build of about a minute. Each
file then gets its own Lambda function. That is too much for an architecture page, a report or a slide deck, which is
what AI assistants often make.

The aim is one command, for a person or an assistant:

```text
$ app2it publish architecture.html
Published https://architecture-pg.example.com
Only you can open it. Share it with: app2it protect grant --project architecture-pg --user <email>
```

Publishing the same name again updates the page and keeps its address.

## Proposal

**A page is a new kind of project, whose content is one file in S3 instead of a function.** It has no build, no
function and no cold start.

```text
Publish:  app2it publish ──► control plane (checks the file) ──► private S3 bucket
View:     architecture-pg.example.com ──► CloudFront (checks sign-in) ──► private S3 bucket
```

CloudFront already looks up every address and checks sign-in before it contacts an app. For a page, it then reads the
file from S3. Viewing doesn't touch the server or the database, except when someone signs in or their sign-in renews.

Because a page is a project, these work as they do for apps:

| Already there | For a page |
|---|---|
| Private by default | Only its owner can open it until it's shared |
| `app2it protect grant` | Share it with people or teams |
| `app2it protect off --reason` | Ask to make it public; an administrator approves |
| Deployments and `app2it rollback` | A list of versions, and a way back |
| Owners, organizations, audit log, secrets check | The same |

A page has no database, environment variables, jobs, app logs, previews, Git repository or GitHub connection. Those
commands answer "this project is a page".

## Decisions

| | Recommended | Instead of | Why |
|---|---|---|---|
| 1. Where it lives | Part of app2it | A separate app that stores pages in Postgres | Each page gets its own address and its own sharing. Pages can't affect the database that every app shares |
| 2. What it accepts | One HTML file, up to 10 MB | Folders, or larger files | Covers the common case. Folders already work as [static sites](../users/your-app.md#static-sites). CloudFront compresses files up to 10 MB. [Larger pages](#larger-pages-later) could come later |
| 3. Updating | Replace one "live" file | Point the address at a new file | Updates and rollbacks show at once. Changing an address can take over a minute to reach every location, and costs money at scale |
| 4. Old versions | Keep them all | Delete after a number or an age | Storage is cheap, and it matches app bundles. Deleting a page deletes its versions |
| 5. Limits | 100 pages per person, counted apart from projects | Share the limit of 10 projects | Pages cost far less than apps. Administrators can change it |
| 6. Without single sign-on | Refuse, unless `--public` is given | Publish publicly, as apps do | Nobody can sign in to open a private page. Publishing takes effect at once, so it should never be public by surprise |

## Using it

| Command | Effect |
|---|---|
| `app2it publish page.html` | Creates the page, or updates it if you already have one with that name |
| `--name q3-plan` | Chooses the address. Otherwise it comes from the file name, or the folder name for `index.html` |
| `--org design` | Creates it in an organization |
| `--public --reason "..."` | Also asks for it to be public, as `protect off` does. An administrator's own page is public at once |
| `app2it projects` | Lists pages beside apps, with a "page" label |
| `app2it rollback --project q3-plan` | Puts the previous version back |

- **Updating always says so:** "Updated https://... (version 4)". That makes an accidental overwrite visible, and
  `rollback` undoes it.
- **A name used by an app,** or by a page you can't deploy to, is refused.
- **Assistants and CI** use the same command with an API token. The guide for AI agents gains one rule: when a person
  needs to look at a page, publish it and return the address.
- **In the console,** "New page" accepts a dropped file. The page's screen shows its versions and sharing.

## How it works

### Storage

A new private bucket holds two kinds of file for each project:

```text
<project ID>/live.html                    what visitors get
<project ID>/versions/<deployment ID>.html  each published version, never changed
```

CloudFront may read only `*/live.html`, and only through the installation's own distribution. The control plane can read
and write the bucket. Apps can't reach it.

### Publishing

`PUT /api/pages/{name}` receives the file. The control plane:

1. checks the caller's role, the size, and that the file is UTF-8 HTML;
2. runs the deploy checks that apply: secrets, sign-in and owner;
3. saves the version, and records a deployment;
4. copies it to `live.html`;
5. for a new page, adds its address. The CLI waits until it answers, because it sees the CloudFront location nearest to
   the person.

Publishing takes a lock for each page, so two updates can't cross. A crash between steps 3 and 4 leaves a
recorded version that isn't live; the control plane repeats the copy when it starts. If the copy fails, the deployment
is marked failed and the page keeps its last version. Uploads go to disk, not memory, and at most two
are checked at a time, so many uploads can't exhaust a small server.

S3 returns the new content as soon as a copy finishes. Files are stored with `max-age=1, must-revalidate`, so CloudFront
and browsers hold a page for one second at most, and an unchanged page isn't sent again. `no-cache` looks like the
obvious choice, but with it CloudFront sent the whole page on every visit.

### Reports

Every attempt to update an existing page is recorded as a deployment with a report in the form of a build log: the size,
whether it looks like HTML, files it needs but doesn't include, and each check's result. A refused attempt is `FAILED`
or `CHECKS_FAILED`, with who tried. It never becomes a version, can't be restored, and the refused file isn't kept,
because it may hold a secret. For the same reason a stopped check can't be overridden for a page.

A new page that is refused leaves no record, because no page was created. The CLI checks the size and the content first,
so most wrong files are never uploaded.

### The address

**Every page's address ends in `-pg`,** and no app's can, so an address shows which of the two it is. The page
`architecture` has the project slug `architecture-pg`. The server adds the ending, so the CLI, the console and the API
agree. An app and a page can share a name, and a page can use names that apps can't, such as `docs`. This came after
v0.4.0, before anyone else had published pages, so older addresses aren't redirected.

CloudFront's servers learn a new address one by one, which took up to 22 seconds in three tries. `app2it publish` waits
for ten good answers in a row, each on a new connection. The console says that the address is new.

The route store gets a new kind of value. The edge function builds the file's path from it, so a visitor can never
choose a file:

| Page | Value |
|---|---|
| Public | `s:<project ID>` |
| Needs sign-in | `a:<project ID>:s:<project ID>` |

For a page, the edge function:

- answers only `GET` and `HEAD` for `/`, and 404 for anything else;
- checks sign-in exactly as it does for an app;
- removes the query string, cookies and identity, because S3 gives some query strings a meaning;
- sets the path to `/<project ID>/live.html` and selects the S3 origin.

**It fits, but only just.** CloudFront allows 10 KB for this function and 486 bytes were free. A prototype adds 469. It
passed eight local cases (public, signed in, signed out, another page's cookie, other paths, `POST`, a corrupt route and
an ordinary app), and then the AWS test. Shortening the function's comments would make room for later changes.

### Deleting

Deleting a page removes its address, its files and its data the way deleting an app does. A page has no logs of its own.
The audit log is kept.

## Security

- **Pages are untrusted code,** like apps. Each has its own address, so the browser keeps its data and sign-in apart from
  other pages and apps. The sign-in cookie can't be read by the page's scripts.
- **A page can load scripts and send data anywhere,** as apps can. Blocking this would break the many pages that load a
  chart library or a font. A list of the outside sites a page uses is a useful later addition.
- **Old versions are not reachable** from the internet, even with a page's address.
- **Making a public page private takes a minute or two** to reach every CloudFront location, as for apps. Until then some
  visitors still get the public page. The command should say so.
- **Views aren't recorded individually.** The control plane sees sign-ins and renewals, not each view. The guide should
  say so.

## Scale and cost

**1,000 people with 10 pages each,** at 100 KB a page and 5 versions, need about 5 GB: roughly 12 cents a month in S3.
Views add small CloudFront and S3 request charges.

**One existing behavior has to change first.** Reading or changing the route store through its API costs $1 per 1,000
calls. Today, adding a project or changing its sign-in makes the control plane recheck every project. A temporary test
counted about 6 calls for each deployed project. That is 4 cents a change with 7 projects, but would be about $6 a change
with 1,000 pages.

| | Today | With this design |
|---|---|---|
| A project is added or changed | Recheck every project | Update only that project |
| Full recheck | At startup | One listing, then only what differs |
| Regular listing for changes made outside app2it | Hourly | Daily |
| Regular listing with 10,000 pages, a month | $144 | $6 |

This is worth doing even without pages, so it was built first. The router's tests count the calls: with 4 projects or
80, a new project makes none until it's deployed, and turning on sign-in makes at most 5. A restart with 80 projects that
are already right makes 2, where it used to make about 480.

**Limits:**

- **Addresses:** the route store holds 5 MB. On a real installation, 9 entries counted as 673 bytes, which is their names
  and values with nothing added. A private page takes about 60 bytes, so about 80,000 fit. The console should warn
  administrators at 80%. See [How far it scales](../evaluate/scaling.md) for the other limits.
- **Many new pages at once:** the route store accepts one change at a time. The control plane queues changes, and
  retries an address that failed. It adds about 165 a minute ([load test](#results-of-the-load-test)). Updates don't use the route store.

## Changes needed

| Part | Change |
|---|---|
| Database | A `kind` for projects (`app` or `page`) and a page limit |
| Route sync | Update only what changed; understand page routes; queue changes |
| Edge function | Page routes, as above |
| Terraform | The bucket, a second origin with its own access control, permissions for the control plane and the restricted installer |
| API and CLI | `PUT /api/pages/{name}` and `app2it publish`; refuse app-only features for pages |
| Console | "New page", a page label, versions |
| Cleanup and recovery | Delete a page's files; after a database restore, make each `live.html` match its recorded version |
| Guides | A page for builders, the agent guide, security and cost |

Upgrading an installation needs a Terraform apply for the bucket and origin, then a server upgrade.

## Tests

1. **On AWS, before building the rest:** done; see the [results](#results-of-the-aws-test).
2. **Local and on every pull request:** edge cases as in the prototype, a count of route store calls, publish and
   rollback, two updates at once, a crash between steps, and access with Keycloak.
3. **Load:** 1,000 publishes and 200 at the same moment, on a small installation.
4. **On the demo:** publish, share, make public, roll back and delete, with the Okta test.

## Results of the AWS test

Run December 30, 2026, with a temporary distribution, function, route store and private bucket, since deleted. The
distribution used an installation's own cache and header settings. Sign-ins were made up, but sealed as app2it seals
them.

| Checked | Result |
|---|---|
| Sign-in, then a private file from S3 | Works. The page is returned exactly |
| Signed out, another page's sign-in, another address's sign-in, a changed sign-in, a forged identity | All refused |
| 60 requests at once, half signed in | No signed-out request got the page |
| CloudFront's processing limit | 7 to 23 on AWS's scale of 100, the same as for apps, with sign-ins up to 3.6 KB |
| Another page's file, an old version, other paths and methods | All 404 |
| The bucket's own address | Refused |
| 9 query strings that mean something to S3 | Ignored |
| A visitor's `Authorization` header | Ignored |
| A visitor's `x-amz-*` headers | Three made S3 return an error to that visitor. No other visitor got the error, in 8 tries each |
| Updating a page | Seen after 0.3 to 0.4 seconds, 3 times |
| A 50 MB page, compressed to 22 MB before the upload | Returned exactly, in 1.9 seconds. Nothing is sent again if it hasn't changed |
| Changing a public address to a private one | Still mixed answers after 51 seconds |

**Not tested:** a real sign-in through a provider, a real browser, and how fast the route store accepts many changes.
Those come with the build.

## Results of the load test

On December 30, 2026, we published 1,000 pages of about 50 KB on a small installation (2 GB of memory), half of them
private and half public, then opened and deleted them all. The other apps on it kept working throughout.

| Tested | Result |
|---|---|
| 200 people publishing at once | All succeeded. Half waited over 40 seconds, and the last one 76 |
| 700 more, 20 at once | All succeeded, at about 165 a minute. The route store's one change at a time sets that speed |
| A new address, after many are added at once | "Application not found" for up to a minute, until CloudFront has every change |
| Opening all 1,000, 200 at once | Every public page was the right one, and every private one asked for sign-in. Half answered within 0.9 seconds |
| Listing the projects | 0.2 seconds with 100 pages, 0.6 with 1,000 |
| Memory after publishing | About 240 MB in use on the server |
| Restarting the control plane with 1,000 pages | 11 seconds until it answered |
| Deleting all 1,000 | Every address stopped within about 2½ minutes, and every file was gone within 4½ |

**Not tested:** 200 large files at once, or updating many pages at once.

**Cost:** adding and deleting a page makes about a dozen calls to the route store, by reading the code. That is about one
cent a page, and most of what a page costs.

## Build order

1. The AWS test. Done.
2. Route sync: update only what changed. Done; see [what it saves](#scale-and-cost).
3. Storage, API, edge function and `app2it publish`.
4. The console, guides and load test. Done.

## Larger pages, later

The limit is 10 MB for every page. A larger one would be an exception for a named page, not a higher limit for everyone:

- An administrator allows it for one page, with a size and a reason, as they do for public apps. It's recorded in the
  audit log and can be withdrawn. Withdrawing it stops new versions; the live page stays.
- The person publishing sees "this page is 32 MB; the limit is 10 MB" and how to ask.

| Needed for | 50 MB | 100 MB |
|---|---|---|
| **Compression** | app2it must compress the page when it's published, because CloudFront stops at 10 MB. Tested: 50 MB became 22 MB and loaded in 1.9 seconds | The same. Not tested |
| **Secrets check** | 38 seconds on a laptop, and 54 in the worst case tried. The limit is 60 seconds, and a small server is slower. Skipping the content of embedded images cut 38 seconds to 5 | About twice as long, so it needs both the skipping and a longer time limit, or a check that runs after the upload returns |
| **Upload** | 22 MB took 37 seconds to reach AWS on a home connection, so the command needs progress and a retry | About twice as long. Uploading straight to S3 would keep it off the server |
| **Sending it to visitors** | About 22 GB for each 1,000 first visits | About 44 GB |
| **Server disk and memory** | The check used 55 MB of memory | Measure on a small installation first |

Skipping embedded images means that a secret hidden inside one isn't found, which is already true of image files in a
repository. Embedded scripts and other text would still be checked.

The figures for 50 MB come from one made-up page, half of it an embedded image. Those for 100 MB are estimates from it.
Pages this large are often better as an app or a static site.

## Not in the first version

- Pages over 10 MB, as above.
- Folders and extra files such as images. Put images inside the HTML, or use a static site.
- Comments, review and presenting.
- Private links for people without an account, and links that expire.
- Turning a page into an app at the same address.
- View counts.
- Telling a page who is signed in, so it can greet them. A built-in address such as `/_app2it/me` could answer with the
  name, email and roles. It would be off by default for each page, because a page could send them elsewhere.

## Sources

Read December 30, 2026:

- [Origin selection in CloudFront Functions](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/helper-functions-origin-modification.html):
  a function can select any origin already defined in its distribution, with that origin's own settings.
- [CloudFront quotas](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/cloudfront-limits.html): function
  10 KB; one route store per function; store 5 MB.
- [Access control for S3 origins](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/private-content-restricting-access-to-s3.html):
  always signing requests replaces a visitor's `Authorization` header.
- [CloudFront pricing](https://aws.amazon.com/cloudfront/pricing/pay-as-you-go/): route store API calls $1 per 1,000; reads
  by a function $0.03 per million.
- [Compression](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/ServingCompressedFiles.html): 1,000 to
  10,000,000 bytes.

**Not found in these pages:** how fast the route store accepts changes, and what S3 does with a visitor's query strings
and headers sent through CloudFront. The AWS test answered the second.
