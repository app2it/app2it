// Edge harness for the app2it sign-in browser tests. It runs the real
// pkg/router/edge.js (the CloudFront viewer-request function) in a vm with
// the test server's route store. It then forwards requests as CloudFront
// does: the sign-in paths, which return without choosing an origin, go to
// the control plane, and everything else goes to the origin the function
// chose (the fixture app).
import http from 'node:http';
import vm from 'node:vm';
import crypto from 'node:crypto';
import { readFileSync } from 'node:fs';

const port = Number(process.env.EDGE_PORT ?? 4191);
const controlPlane = { host: '127.0.0.1', port: Number(process.env.CONTROL_PLANE_PORT ?? 4193) };
const app = { host: '127.0.0.1', port: Number(process.env.APP_PORT ?? 4192) };
const renewBefore = Number(process.env.RENEW_BEFORE ?? 20);

let source = readFileSync(new URL('../../pkg/router/edge.js', import.meta.url), 'utf8');
function patch(from, to) {
  if (!source.includes(from)) throw new Error(`edge.js no longer contains ${JSON.stringify(from)}; update the harness`);
  source = source.replace(from, to);
}
patch("import cf from 'cloudfront';", '');
patch("import crypto from 'crypto';", '');
patch('__APP2IT_DOMAIN__', JSON.stringify('app2it.localhost'));
// Tokens live a minute here (appauth-test-server -token-lifetime).
patch('const renewBefore = 300;', `const renewBefore = ${renewBefore};`);

let routes = {};
let origin = null;
const cf = {
  kvs: () => ({ get: async (key) => { if (!(key in routes)) throw new Error('missing'); return routes[key]; } }),
  updateRequestOrigin: (value) => { origin = value; },
};
const sandbox = { cf, crypto, Buffer, Date };
vm.createContext(sandbox);
vm.runInContext(source, sandbox);

// The function keeps the chosen origin in one variable, so requests are
// handled one at a time.
let queue = Promise.resolve();
http.createServer((req, res) => {
  queue = queue.then(() => handle(req, res)).catch((error) => {
    console.error(error);
    if (!res.headersSent) res.writeHead(500);
    res.end();
  });
}).listen(port, '127.0.0.1', () => console.log(`edge harness on ${port}`));

async function handle(req, res) {
  const url = new URL(req.url, 'http://edge');
  if (url.pathname === '/_harness/healthz') return void res.end('ok\n');
  const response = await fetch(`http://${controlPlane.host}:${controlPlane.port}/_test/routes`);
  routes = await response.json();
  origin = null;
  const request = viewerRequest(req, url);
  const out = await sandbox.handler({ request });
  if (out !== request) return reply(res, out);
  forward(req, res, request, origin === null ? controlPlane : app);
}

function viewerRequest(req, url) {
  const headers = {};
  for (const [name, value] of Object.entries(req.headers)) {
    if (name !== 'cookie') headers[name] = { value: Array.isArray(value) ? value.join(',') : value };
  }
  headers.host = { value: String(req.headers.host ?? '').replace(/:\d+$/, '') }; // CloudFront's Host has no port
  const cookies = {};
  for (const part of String(req.headers.cookie ?? '').split(';')) {
    const i = part.indexOf('=');
    if (i > 0) cookies[part.slice(0, i).trim()] = { value: part.slice(i + 1).trim() };
  }
  const querystring = {};
  for (const pair of url.search.slice(1).split('&').filter(Boolean)) {
    const i = pair.indexOf('=');
    const name = i < 0 ? pair : pair.slice(0, i);
    const value = i < 0 ? '' : pair.slice(i + 1);
    const q = querystring[name];
    if (!q) querystring[name] = { value };
    else (q.multiValue ??= [{ value: q.value }]).push({ value });
  }
  return { method: req.method, uri: url.pathname, querystring, headers, cookies };
}

function reply(res, out) {
  const headers = {};
  for (const [name, h] of Object.entries(out.headers ?? {})) headers[name] = h.value;
  const cookies = Object.entries(out.cookies ?? {}).map(([n, c]) => `${n}=${c.value}${c.attributes ? '; ' + c.attributes : ''}`);
  if (cookies.length) headers['set-cookie'] = cookies;
  res.writeHead(out.statusCode, out.statusDescription, headers);
  res.end(out.body ?? '');
}

function forward(req, res, request, target) {
  const query = [];
  for (const [name, q] of Object.entries(request.querystring)) {
    for (const v of q.multiValue ?? [q]) query.push(v.value === '' ? name : `${name}=${v.value}`);
  }
  const headers = {};
  for (const [name, h] of Object.entries(request.headers)) headers[name] = h.value;
  const cookie = Object.entries(request.cookies).map(([n, c]) => `${n}=${c.value}`).join('; ');
  if (cookie) headers.cookie = cookie;
  headers.host = `${target.host}:${target.port}`; // the origin request policy sends the origin's Host
  const upstream = http.request({ ...target, method: request.method, path: request.uri + (query.length ? `?${query.join('&')}` : ''), headers }, (up) => {
    res.writeHead(up.statusCode, up.statusMessage, up.headers);
    up.pipe(res);
  });
  upstream.on('error', () => {
    if (!res.headersSent) res.writeHead(502);
    res.end('origin unreachable\n');
  });
  req.pipe(upstream);
}
