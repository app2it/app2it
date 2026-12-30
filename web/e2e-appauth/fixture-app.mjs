// The app behind the edge harness in the app2it sign-in browser tests. It
// reports what the Node SDK makes of each request, and which cookies reach
// it.
import http from 'node:http';
import { readFileSync } from 'node:fs';
import { app2itAuth } from '../../sdk/node/dist/index.js';

const port = Number(process.env.APP_PORT ?? 4192);
const issuer = process.env.APP2IT_ISSUER ?? 'http://api.app2it.localhost:4193';
const jwksUrl = process.env.APP2IT_JWKS_URL ?? 'http://127.0.0.1:4193/.well-known/app2it/jwks.json';
const projects = { shop: 'prj_shop', kite: 'prj_kite', demo: 'prj_demo', gate: 'prj_gate', mine: 'prj_mine' };
const auths = Object.fromEntries(Object.entries(projects).map(([label, projectId]) => [label, app2itAuth({ issuer, projectId, jwksUrl })]));
const helper = readFileSync(new URL('../../sdk/node/dist/browser.js', import.meta.url));
const escape = (s) => s.replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c]);

http.createServer(async (req, res) => {
  const url = new URL(req.url, 'http://app');
  if (url.pathname === '/healthz') return void res.end('ok\n');
  if (url.pathname === '/app2it-auth-browser.js') {
    res.writeHead(200, { 'content-type': 'text/javascript' });
    return void res.end(helper);
  }
  const host = String(req.headers['x-forwarded-host'] ?? '');
  const auth = auths[host.split('.')[0]];
  const result = auth ? await auth.verify(req.headers) : { status: 'invalid' };
  if (url.pathname === '/api/me') {
    const status = result.status === 'user' ? 200 : 401;
    res.writeHead(status, { 'content-type': 'application/json', 'cache-control': 'no-store' });
    return void res.end(JSON.stringify(result.status === 'user' ? result.user : { error: 'app2it_auth_required' }));
  }
  res.writeHead(200, { 'content-type': 'text/html; charset=utf-8', 'cache-control': 'no-store' });
  res.end(`<!doctype html><title>${escape(host)}</title><h1>${escape(host)}</h1>
<pre id="result">${escape(JSON.stringify(result))}</pre>
<p id="cookies">${escape(String(req.headers.cookie ?? ''))}</p>
<button id="me">Who am I</button><pre id="me-result"></pre>
<button id="logout">Sign out of this app</button>
<script type="module">
import { app2itFetch, logout } from '/app2it-auth-browser.js';
document.getElementById('me').onclick = async () => {
  const r = await app2itFetch('/api/me');
  document.getElementById('me-result').textContent = r.status + ' ' + await r.text();
};
document.getElementById('logout').onclick = () => logout();
</script>`);
}).listen(port, '127.0.0.1', () => console.log(`fixture app on ${port}`));
