---
title: Your app
description: The Node server the platform runs, how its entry is chosen, static sites and binaries.
sidebar:
  order: 2
---

app2it runs one Node process per project, on arm64: Node 24, or [Node 26 if you choose it](#node-version). The process is a normal HTTP server. The platform imports your entry file. It does not run a shell command such as `npm start`.

[Python apps](python.md) run on their own runtime, and this page is mostly about Node.

Two other kinds of project run on the same Node process, with an entry file app2it adds: [static sites](#static-sites) and [binaries](#binaries) built for linux/arm64 (Go, Rust).

## A server that deploys

```js
const http = require('http');

const port = Number(process.env.PORT || 3000);

const server = http.createServer((req, res) => {
  res.writeHead(200, { 'content-type': 'text/plain; charset=utf-8' });
  res.end('hello\n');
});

server.listen(port, '0.0.0.0');
```

Three rules make this work in production:

1. Call `listen` while the file is being imported. The platform allows about nine seconds for that import, then gives up. The deploy then fails and the previous release keeps serving. After each release app2it requests `/`; a `502` or `504` there counts as a release that did not start, so don't return those codes from `/` on purpose. Do database work after `listen` returns. [Databases](databases.md) shows the order.
2. Bind `0.0.0.0`. The platform connects to `0.0.0.0:3000`. A server bound only to `127.0.0.1` never receives traffic.
3. Read `process.env.PORT`. The platform sets it to `3000`. `app2it env set PORT=...` is rejected. A process that listens on any other port receives no traffic.

`package.json` for that file:

```json
{
  "name": "hello",
  "private": true,
  "scripts": {
    "start": "node server.js"
  }
}
```

`"start"` must be exactly `node <file>`. `next start`, `npm run migrate && node server.js`, and a start script with a shell pipe all fail the build. Flags such as `node --watch server.js` are ignored, and the build log says so. When the file you want is produced by the build, set it in `app2it.toml` instead of `start`.

The entry is chosen in this order:

1. `[run] entry` in `app2it.toml`
2. `"start": "node <file>"`
3. `"main"` in `package.json`
4. `server.js`, then `index.js`, then `app.js`

The entry has to be a file inside the project. The check happens after the build, so `dist/server.js` is valid when your build creates it. Put the text `process.env.PORT` in a source file that you commit. The warning scan runs before the build and only sees `.js`, `.mjs`, `.cjs`, `.ts`, `.mts`, and `.cts` files outside `node_modules`.

## Security headers

app2it adds browser security headers to your app's responses, unless your administrator turned them off:
`Strict-Transport-Security`, `X-Frame-Options: SAMEORIGIN`, `Referrer-Policy`, `X-XSS-Protection` and
`X-Content-Type-Options: nosniff`. If your app sends one of these itself, yours is used, except for the last.

- **To show your app inside a page on another site,** send a header that names the site:

  ```js
  res.setHeader('Content-Security-Policy', "frame-ancestors 'self' https://intranet.example.com");
  ```

  Browsers then ignore `X-Frame-Options`.
- **Send the right `Content-Type`,** for example `text/javascript` for scripts. With `nosniff`, browsers refuse scripts and
  styles sent as another type.
- **Consider your own Content Security Policy.** app2it doesn't add one, because it depends on what your app loads.

## If visitors get a 429 or 403

A web firewall stands in front of apps, unless your administrator turned it off. When it stops a request, your app never
sees it, so your app's log shows nothing.

- **429 with "Too many requests from your network":** more than 10,000 requests in 5 minutes came from one address to your
  app, or the limit your administrator chose. An office can share one address. Look for a page that polls too often. It
  clears by itself within minutes once the requests slow down.
- **A CloudFront 403 page** can mean that the request looked like a known attack, or came from an address known for them.
  If it's a mistake, send your administrator the time and the web address.

## Node version

Apps run on Node 24 unless the project asks for Node 26. Either:

- set `node = "26"` under `[run]` in `app2it.toml`, or
- set `engines.node` in `package.json` to a range that rules out Node 24, such as `"26.x"` or `">=26"`.

A range that allows both, such as `">=20"`, stays on Node 24. `app2it.toml` wins when both are set. If
`engines.node` allows neither version, the app runs on Node 24 and the build log warns you.

The build uses the same version as the running app, and the build log names it. A new version takes
effect on the next deploy. A rollback runs the earlier release on the version it was built for.

## package.json and the build

The platform picks npm, pnpm, or yarn from the `packageManager` field or from the lockfile. bun is unsupported. Commit a lockfile. Without `package-lock.json`, npm install does not pin versions, and the build log warns you.

| Manager | Install | Then, if you have a build | After the build |
| --- | --- | --- | --- |
| npm | `npm ci` when a lockfile exists, otherwise `npm install` | `npm run build` | `npm prune --omit=dev` |
| pnpm | `pnpm install --frozen-lockfile` | `pnpm run build` | `pnpm prune --prod` |
| yarn 1 | `yarn install --frozen-lockfile` | `yarn run build` | dev dependencies stay in the bundle |
| yarn 2+ | `yarn install --immutable` | `yarn run build` | dev dependencies stay in the bundle |

Yarn 2+ needs `nodeLinker: node-modules` in `.yarnrc.yml`. Plug'n'Play fails the build.

There is no build step when `package.json` has no `build` script and `app2it.toml` sets no build command. A TypeScript compiler, or anything else used only while building, belongs in `devDependencies` for npm and pnpm. Those are removed before the app is published. A package the running server imports belongs in `dependencies`.

## app2it.toml

Optional. It lives at the repository root. A key the file does not recognize fails the build, so a typo does not silently do nothing.

```toml
[project]
name = "hello"                 # label only; it does not rename the project

[build]
command = "npm run compile"    # used instead of "<package manager> run build"
secrets = ["NPM_TOKEN"]        # stop early if the build wouldn't get these variables

[run]
entry = "dist/server.js"       # file the platform imports
node = "26"                    # Node version: "24" (default) or "26"

[database]
enabled = true                 # create the project database on the first build

[static]                       # static sites only
dir = "dist"                   # directory to serve (default: the root)
spa = true                     # unknown HTML paths get index.html
```

`[run] type` is `"node"`, `"python"`, `"static"` or `"binary"`. Without it, app2it decides from your files; `[run] binary`
names the executable of a binary project.

`[build] command` runs with `sh -c` in the isolated build. `[database]` is described in [Databases](databases.md).

## Requests

Read a request body to the end before you write the response. The platform delivers the body and the response on one stream, so writing early stalls the request.

```js
async function readBody(req) {
  const chunks = [];
  for await (const chunk of req) chunks.push(chunk);
  return Buffer.concat(chunks);
}
```

One file in a push can be up to 100 MB, and a push up to 512 MB. Keep large data in storage outside Git.

WebSocket upgrades are not available. A long-lived response can stream, including server-sent events. A single request is limited to 30 seconds unless the operator has raised that limit. An environment with no traffic for about five minutes goes idle. The next request starts it again, and that request is slower. The deploy log records the time of the first request after traffic switches.

`NODE_ENV` is `production` unless you set it yourself. See [Configuration](configuration.md).

## Static pages and media

The function can serve HTML, CSS, and scripts that you ship in the repository or generate during the build. The `lantern` example is a single HTML file. The `kite-loft` example writes its page during `npm run build`.

Put large media somewhere the browser can fetch it, and store that URL in your app. The function is the server, not a file host for video. The `screening-room` example does this.

## Static sites

A repository with an `index.html` at its root and no `package.json` is served
as a static site, with no build. With a build (for example Vite), add
`package.json` as usual and tell app2it what to serve:

```toml
[static]
dir = "dist"
spa = true      # for client-side routing; leave out for multi-page sites
```

app2it serves `GET` and `HEAD` with content types for common files, answers a
directory with its `index.html`, and serves `404.html` (status 404) for missing
files when there is one. HTML is sent with `cache-control: no-cache`, other
files with five minutes of caching. Files outside the directory, including
through symlinks, are never served.

## Binaries

Web Functions run Node, so app2it starts your binary from a small Node
launcher:

```toml
[run]
binary = "bin/server"         # linux/arm64, listening on 0.0.0.0:$PORT (3000)

[build]
command = "./build.sh"        # optional: whatever produces bin/server
```

- The binary must be built for **linux/arm64** (`GOOS=linux GOARCH=arm64
  CGO_ENABLED=0 go build -o bin/server`) and listen on `0.0.0.0:$PORT`
  within about 8 seconds of starting.
- The build image has Node only. Either commit the binary on a deploy branch
  (built in CI), or have `[build] command` fetch a toolchain where your
  installation's build network allows it; with the filtering build proxy that
  usually means building in CI instead.
- `DATABASE_URL` and your environment variables reach the binary unchanged. Its
  standard output and errors appear in `app2it logs -f`.
- If the binary exits, the environment stops and the next request starts a new
  one.
