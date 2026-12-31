// Runs edge.js against an in-memory route store for app2it-managed
// authentication. TestEdgeAppAuth supplies keys and cookies through
// the environment and checks the printed EDGE assertions in Go.
const vm = require('vm');
const assert = require('assert');
const fs = require('fs');
const env = process.env;
const app = 'id.shard.lambda-web.us-east-1.on.aws';
const routes = {
    shop: 'a:prj_1:' + app,
    'shop--next': 'a:prj_1:nx.shard.lambda-web.us-east-1.on.aws',
    demo: app,
    'demo--next': 'p:' + app,
    evil: 'a:prj_1:evil.example.org',
    paused: 'm:' + (Math.floor(Date.now() / 1000) + 1800) + ':New%20%3Cb%3Eprices%3C%2Fb%3E%3A%20%C3%A9:a:prj_1:' + app,
    late: 'm:1000:Moving%20data:' + app, broken: 'm::%E0%A4%A:' + app,
    off: 'd:::' + app, 'off--next': 'd:::p:' + app, 'off-pg': 'd:::s:prj_2',
    report: 'a:prj_1:s:prj_1', notice: 's:prj_2', 'bad-page': 's:../prj_1',
    _authkey: env.KEY, _authkey_prev: env.PREV, _key: 'f'.repeat(64),
};
let origin = null;
const cf = { kvs: () => ({ get: async key => { if (!(key in routes)) throw Error('missing'); return routes[key]; } }),
    updateRequestOrigin: value => { origin = value; }, selectRequestOriginById: id => { origin = id; } };
const sandbox = { cf, crypto: require('crypto'), Buffer, Date };
vm.createContext(sandbox);
const source = fs.readFileSync(process.argv[2], 'utf8');
vm.runInContext(source.replace("import cf from 'cloudfront';", '').replace("import crypto from 'crypto';", '')
    .replace('__APP2IT_DOMAIN__', JSON.stringify('example.test')), sandbox);

const page = { 'sec-fetch-mode': { value: 'navigate' } };
const background = { 'sec-fetch-mode': { value: 'cors' } };
function req(host, opts) {
    opts = opts || {};
    const cookies = {};
    for (const [name, value] of Object.entries(opts.cookies || {})) cookies[name] = { value };
    return { method: opts.method || 'GET', uri: opts.uri || '/', querystring: opts.querystring || {},
        headers: Object.assign({ host: { value: host } }, opts.headers || {}), cookies };
}
const run = request => { origin = null; return sandbox.handler({ request }); };
const shop = 'shop.example.test';

(async () => {
    // T1, T5: a valid cookie reaches the app with the edge's identity only,
    // and no app2it cookie.
    let r = req(shop, { headers: Object.assign({ 'app2it-identity': { value: 'forged' } }, page),
        cookies: { '__Host-app2it-auth': env.VALID, '__Host-app2it-preview': 'x', session: 's' } });
    let out = await run(r);
    assert.equal(out, r);
    assert.equal(out.headers['app2it-identity'].value, env.VALID_JWT);
    assert.equal(out.headers['x-forwarded-host'].value, shop);
    assert.equal(origin.domainName, app);
    assert.deepEqual(Object.keys(out.cookies), ['session']);
    // A forged identity gets no further without a valid session.
    out = await run(req(shop, { headers: Object.assign({ 'app2it-identity': { value: 'forged' } }, background) }));
    assert.equal(out.statusCode, 401);
    // Paths with the product's earlier name are ordinary app paths now.
    out = await run(req(shop, { uri: '/_appit/start', headers: background, cookies: { '__Host-app2it-auth': env.VALID } }));
    assert.equal(out.uri, '/_appit/start');
    assert.equal(out.headers['x-app2it-edge'], undefined);
    // The previous seal key still works during a rotation.
    out = await run(req(shop, { headers: background, cookies: { '__Host-app2it-auth': env.OLDKEY } }));
    assert.equal(out.headers['app2it-identity'].value, env.VALID_JWT);

    // Out of service: nobody reaches the app, whatever they send.
    const html = { accept: { value: 'text/html,application/json;q=0.5' } }, json = { accept: { value: 'application/json' } };
    for (const [label, route] of [['paused', 'maintenance'], ['late', 'maintenance'], ['broken', 'maintenance'], ['off', 'disabled'], ['off--next', 'disabled'], ['off-pg', 'disabled']]) {
        for (const opts of [{ headers: html }, { headers: json }, { method: 'POST' }, { uri: '/_app2it/auth' }, { cookies: { '__Host-app2it-auth': env.VALID } }]) {
            out = await run(req(label + '.example.test', opts));
            assert.equal(out.statusCode, 503, label);
            assert.equal(out.headers['x-app2it-route'].value, route);
            assert.equal(out.headers['cache-control'].value, 'no-store');
            assert.equal(origin, null);
        }
    }
    out = await run(req('paused.example.test', { headers: html }));
    assert.ok(out.body.includes('<p>New &#60;b&#62;prices&#60;/b&#62;: \u00e9</p>') && /Expected back: \d{4}-\d\d-\d\d \d\d:\d\d UTC/.test(out.body), out.body);
    assert.equal(out.headers['content-type'].value, 'text/html; charset=utf-8');
    assert.ok(Math.abs(Number(out.headers['retry-after'].value) - 1800) < 30);
    out = await run(req('paused.example.test', { headers: json }));
    const told = JSON.parse(out.body);
    assert.equal(told.error, 'app2it_maintenance');
    assert.equal(told.message, 'Down for maintenance. New <b>prices</b>: \u00e9');
    assert.ok(Date.parse(told.back_at) > Date.now());
    out = await run(req('late.example.test', { headers: html })); // the time given has passed
    assert.equal(out.headers['retry-after'], undefined);
    assert.ok(!out.body.includes('Expected back'));

    // T4, T5, T13: a missing or bad cookie never reaches the app.
    for (const value of [undefined, env.EXPIRED, env.OTHERHOST, env.HOSTSWAP, env.OTHERAPP, env.WRONGKEY, env.TAMPERED, 'garbage', '.', 'a.b.c.d']) {
        const cookies = value === undefined ? {} : { '__Host-app2it-auth': value };
        out = await run(req(shop, { headers: page, uri: '/cart', querystring: { x: { value: '1' } }, cookies }));
        assert.equal(out.statusCode, 302, String(value));
        assert.equal(out.headers.location.value, '/_app2it/start?next=%2Fcart%3Fx%3D1');
        assert.equal(out.headers['cache-control'].value, 'no-store');
        assert.equal(origin, null);
        out = await run(req(shop, { headers: background, cookies }));
        assert.equal(out.statusCode, 401, String(value));
        assert.equal(out.body, '{"error":"app2it_auth_required"}\n');
        assert.equal(out.headers['content-type'].value, 'application/json');
        assert.equal(origin, null);
    }
    // Without Sec-Fetch-Mode an HTML Accept header marks a page load; a POST never redirects.
    assert.equal((await run(req(shop, { headers: { accept: { value: 'text/html,*/*' } } }))).statusCode, 302);
    assert.equal((await run(req(shop, { headers: { accept: { value: 'application/json' } } }))).statusCode, 401);
    assert.equal((await run(req(shop, { method: 'POST', headers: page }))).statusCode, 401);

    // Renewal: a page load with under five minutes left signs in again;
    // background requests still pass until expiry.
    assert.equal((await run(req(shop, { headers: page, cookies: { '__Host-app2it-auth': env.RENEW } }))).statusCode, 302);
    out = await run(req(shop, { headers: background, cookies: { '__Host-app2it-auth': env.RENEW } }));
    assert.ok(out.headers['app2it-identity']);
    // A token issued under five minutes ago is used until it expires: a
    // session-capped token must not loop through sign-in.
    out = await run(req(shop, { headers: page, cookies: { '__Host-app2it-auth': env.CAPPED } }));
    assert.equal(out.statusCode, undefined);
    assert.ok(out.headers['app2it-identity']);

    // The deployer's probe passes without an identity, for its host and briefly only.
    out = await run(req(shop, { cookies: { '__Host-app2it-probe': env.PROBE } }));
    assert.equal(out.headers['app2it-identity'], undefined);
    assert.equal(origin.domainName, app);
    assert.deepEqual(Object.keys(out.cookies), []);
    for (const value of [env.PROBE_OTHER, env.PROBE_LONG, env.PROBE_EXPIRED, 'garbage']) {
        assert.equal((await run(req(shop, { cookies: { '__Host-app2it-probe': value } }))).statusCode, 401, value);
    }

    // T12: share links never open a protected host, or a public one.
    for (const host of ['shop--next.example.test', 'demo.example.test']) {
        out = await run(req(host, { headers: page, uri: '/_app2it/auth', querystring: { t: { value: 'x' } } }));
        assert.equal(out.statusCode, 404, host);
        assert.equal(origin, null);
    }
    // A private host's share link still works as before (TestEdgeRouting covers the rest).
    assert.equal((await run(req('demo--next.example.test', { uri: '/_app2it/auth' }))).statusCode, 401);

    // Corrupt origin data is refused on protected hosts too.
    assert.equal((await run(req('evil.example.test', { cookies: { '__Host-app2it-auth': env.VALID } }))).statusCode, 404);

    // Sign-in paths are signed for the control plane and never routed to an app.
    for (const uri of ['/_app2it/start', '/_app2it/callback', '/_app2it/logout']) {
        out = await run(req(shop, { uri, method: uri === '/_app2it/logout' ? 'POST' : 'GET',
            headers: { 'x-forwarded-host': { value: 'evil.example.test' }, 'x-app2it-edge': { value: 'forged' } },
            cookies: { '__Host-app2it-state': 's', session: 'app' } }));
        assert.equal(origin, null, uri);
        assert.equal(out.headers['x-forwarded-host'].value, shop);
        assert.equal(out.cookies['__Host-app2it-state'].value, 's'); // the control plane needs it
        assert.deepEqual(Object.keys(out.cookies), ['__Host-app2it-state']); // the app's never reach it
        console.log('EDGE ' + out.headers['x-app2it-edge'].value);
    }
    // Every other /_app2it/ path belongs to the platform: 404, never the app.
    for (const uri of ['/_app2it/', '/_app2it/start/x', '/_app2it/probe', '/_app2it/callbackx', '/_app2it/logout/']) {
        out = await run(req('demo.example.test', { uri }));
        assert.equal(out.statusCode, 404, uri);
        assert.equal(origin, null);
    }
    // Viewer copies of the edge's headers never reach a public app.
    // A stale app2it cookie (protection turned off) never reaches it either (T11).
    out = await run(req('demo.example.test', { headers: { 'app2it-identity': { value: 'forged' }, 'x-app2it-edge': { value: 'forged' } },
        cookies: { '__Host-app2it-auth': env.VALID, session: 's' } }));
    assert.equal(out.headers['app2it-identity'], undefined);
    assert.equal(out.headers['x-app2it-edge'], undefined);
    assert.equal(origin.domainName, app);
    assert.deepEqual(Object.keys(out.cookies), ['session']);

    // Pages: S3 gets one fixed object name and nothing the viewer chose.
    const report = 'report.example.test', extras = { querystring: { versionId: { value: 'old' } }, headers: page };
    for (const [host, uri, cookies] of [['notice.example.test', '/prj_2/live.html', {}], [report, '/prj_1/live.html', { '__Host-app2it-auth': env.PAGE }]]) {
        for (const method of ['GET', 'HEAD']) {
            out = await run(req(host, Object.assign({ method, cookies: Object.assign({ mine: '1' }, cookies) }, extras)));
            assert.equal(origin, 'pages');
            assert.equal(out.uri, uri);
            assert.deepEqual([out.querystring, out.cookies], [{}, {}]);
            assert.equal(out.headers['app2it-identity'], undefined);
        }
        for (const bad of [{ method: 'POST' }, { method: 'PUT' }, { uri: '/prj_1/live.html' }, { uri: '/prj_2/versions/dep_1.html' }, { uri: '//' }]) {
            out = await run(req(host, Object.assign({ cookies }, extras, bad)));
            assert.equal(out.statusCode, 404, JSON.stringify(bad));
            assert.equal(origin, null);
        }
    }
    for (const cookies of [{}, { '__Host-app2it-auth': env.VALID }]) { // none, or another host's
        out = await run(req(report, { headers: page, cookies }));
        assert.ok(out.statusCode >= 300, 'a private page needs its own session');
        assert.equal(origin, null);
    }
    out = await run(req('bad-page.example.test', { headers: page }));
    assert.equal(out.statusCode, 404);
    assert.equal(origin, null);

    // T13: without the seal key, protected hosts and sign-in fail closed; public hosts work.
    delete routes._authkey;
    for (const uri of ['/', '/_app2it/start']) {
        out = await run(req(shop, { uri, headers: page, cookies: { '__Host-app2it-auth': env.VALID } }));
        assert.equal(out.statusCode, 503, uri);
        assert.equal(out.headers['cache-control'].value, 'no-store');
        assert.equal(origin, null);
    }
    assert.equal(await run(req('demo.example.test')).then(o => o.statusCode), undefined);
    console.log('edge app auth cases passed');
})().catch(error => { console.error(error); process.exit(1); });
