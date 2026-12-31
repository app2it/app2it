import cf from 'cloudfront';
import crypto from 'crypto';
const rootDomain = __APP2IT_DOMAIN__;
const kvs = cf.kvs();
const cookieName = '__Host-app2it-preview';
// App2it-managed authentication; pkg/appauth is the Go side.
const authCookie = '__Host-app2it-auth';
const probeCookie = '__Host-app2it-probe';
const signInPaths = { '/_app2it/start': true, '/_app2it/callback': true, '/_app2it/logout': true };
const renewBefore = 300; // seconds left when a page load renews the sign-in
const originPattern = /^[a-z0-9.-]+\.lambda-web\.[a-z0-9-]+\.on\.aws$/;

async function handler(event) {
    var request = event.request;
    var host = request.headers.host ? request.headers.host.value.toLowerCase() : '';
    var suffix = '.' + rootDomain;
    if (!host.endsWith(suffix)) return missing();
    var slug = host.slice(0, -suffix.length);
    if (!/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(slug)) return missing();
    // Only the edge sets these; a viewer's copy never passes.
    delete request.headers['app2it-identity'];
    delete request.headers['x-app2it-edge'];
    var now = Math.floor(Date.now() / 1000);
    if (signInPaths[request.uri]) {
        // Their cache behaviors send these to the control plane, which trusts
        // the host only when signed. Otherwise: the placeholder, never an app.
        var keys = await sealKeys();
        if (!keys) return unavailable();
        request.headers['x-forwarded-host'] = { value: host };
        request.headers['x-app2it-edge'] = { value: now + '.' + mac(keys[0], host + '|' + now) };
        // The control plane never gets the app's cookies.
        for (var c in request.cookies) if (!c.startsWith('__Host-app2it-')) delete request.cookies[c];
        return request;
    }
    // Every other /_app2it/ path belongs to the platform, never the app.
    if (request.uri.startsWith('/_app2it/') && request.uri !== '/_app2it/auth') return missing();
    var domain;
    try { domain = await kvs.get(slug); } catch (error) { return missing(); }
    // Out of service: "m:<back at>:<reason>:" is maintenance and "d:::" is
    // disabled, before the host's usual value. Nobody reaches the app, signed in or not.
    var off = /^([md]):([0-9]*):([^:]*):/.exec(domain);
    if (off) return closed(request, off[1] === 'm', parseInt(off[2], 10), off[3], now);
    // Protected hosts are stored as "a:<project ID>:<domain>"; private ones
    // (previews and releases awaiting promote) as "p:<domain>".
    var project = /^a:([a-z0-9_]{1,64}):/.exec(domain);
    if (project) domain = domain.slice(project[0].length);
    var isPrivate = !project && domain.startsWith('p:');
    if (isPrivate) domain = domain.slice(2);
    // Route data is written only by the control plane. Check it here too so
    // corrupt data can never turn this into an arbitrary outbound proxy.
    var page = /^s:([a-z0-9_]{1,64})$/.exec(domain);
    if (!page && !originPattern.test(domain)) return missing();
    if (page && (request.uri !== '/' || !/^(GET|HEAD)$/.test(request.method))) return missing();
    if (request.uri === '/_app2it/auth' && !isPrivate) return missing();
    if (project) {
        var refused = await gate(request, host, project[1], now);
        if (refused) return refused;
    } else if (isPrivate) {
        var key;
        try { key = await kvs.get('_key'); } catch (error) { return locked(); }
        if (request.uri === '/_app2it/auth') {
            var token = request.querystring.t ? request.querystring.t.value : '';
            if (!validToken(key, slug, token, now)) return locked();
            var next = '/';
            try { next = decodeURIComponent(request.querystring.next.value); } catch (error) { next = '/'; }
            // Relative paths only: never redirect to another site.
            if (!/^\/(?![\/\\])[^\s]*$/.test(next)) next = '/';
            var cookies = {};
            cookies[cookieName] = { value: token,
                attributes: 'Secure; HttpOnly; SameSite=Lax; Path=/; Max-Age=' + (parseInt(token, 10) - now) };
            return { statusCode: 302, statusDescription: 'Found',
                headers: { location: { value: next }, 'cache-control': { value: 'no-store' } }, cookies: cookies };
        }
        var cookie = request.cookies[cookieName];
        if (!cookie || !validToken(key, slug, cookie.value, now)) return locked();
    }
    // The app never sees app2it cookies (T11), even stale ones.
    for (var name in request.cookies) if (/^__Host-app(2)?it-/.test(name)) delete request.cookies[name];
    if (page) {
        // One S3 object, whatever the viewer sent.
        delete request.headers['app2it-identity'];
        request.cookies = {};
        request.querystring = {};
        request.uri = '/' + page[1] + '/live.html';
        cf.selectRequestOriginById('pages');
        return request;
    }
    request.headers['x-forwarded-host'] = { value: host };
    // Inherit the OAC's always-amz-auth mode: "always" would replace viewer
    // authorization and WebFunction origins don't support it.
    cf.updateRequestOrigin({ domainName: domain });
    return request;
}
// gate admits a protected host's request with its identity, or answers it.
// The seal proves app2it issued the cookie for this host; apps verify ES256.
async function gate(request, host, project, now) {
    var keys = await sealKeys();
    if (!keys) return unavailable();
    var cookies = request.cookies;
    var claims = cookies[authCookie] ? unseal(keys, host, cookies[authCookie].value) : null;
    if (claims && (claims.host !== host || claims.aud !== 'app2it:project:' + project || !(claims.exp > now))) claims = null;
    var probe = !claims && cookies[probeCookie] && validProbe(keys, host, cookies[probeCookie].value, now);
    var page = navigation(request);
    // A fresh token is never renewed: one capped at session end would loop.
    if (claims && !(page && claims.exp - now < renewBefore && now - claims.iat >= renewBefore)) {
        request.headers['app2it-identity'] = { value: claims.jwt };
        return null;
    }
    if (probe) return null; // the deployer's warm-up request, with no identity
    if (page) return signIn(request);
    return reply(401, 'Unauthorized', 'protected', '{"error":"app2it_auth_required"}\n', 'application/json');
}
// sealKeys is [current, previous if any], or null without a current key.
async function sealKeys() {
    var current, previous = '';
    try { current = await kvs.get('_authkey'); } catch (error) { return null; }
    if (!/^[0-9a-f]{64}$/.test(current)) return null;
    try { previous = await kvs.get('_authkey_prev'); } catch (error) { previous = ''; }
    return /^[0-9a-f]{64}$/.test(previous) ? [current, previous] : [current];
}
// unseal returns the claims the edge checks from "<jwt>.<seal>", or null.
function unseal(keys, host, value) {
    var i = value.lastIndexOf('.');
    if (i <= 0) return null;
    var jwt = value.slice(0, i), seal = value.slice(i + 1), sealed = false;
    for (var k = 0; k < keys.length; k++) if (same(mac(keys[k], 'v1|' + host + '|' + jwt), seal)) sealed = true;
    var parts = jwt.split('.');
    if (!sealed || parts.length !== 3) return null;
    var claims;
    // Use the runtime's native decoder: a JS byte loop exceeds its instruction limit.
    try { claims = JSON.parse(Buffer.from(parts[1], 'base64url').toString('utf8')); } catch (error) { return null; }
    if (!claims || typeof claims !== 'object') return null;
    return { jwt: jwt, host: claims.host, aud: claims.aud, exp: claims.exp, iat: claims.iat };
}
// A probe is "<exp>.<mac('probe|<host>|<exp>')>", valid 2 minutes at most.
function validProbe(keys, host, value, now) {
    var parts = /^([0-9]{1,12})\.([A-Za-z0-9_-]{43})$/.exec(value);
    if (!parts) return false;
    var exp = parseInt(parts[1], 10);
    if (exp <= now || exp > now + 120) return false;
    for (var k = 0; k < keys.length; k++) if (same(mac(keys[k], 'probe|' + host + '|' + parts[1]), parts[2])) return true;
    return false;
}
// navigation reports a page load, which may be redirected to sign in;
// others get a 401 for the SDK's browser helper.
function navigation(request) {
    if (request.method !== 'GET') return false;
    var mode = request.headers['sec-fetch-mode'];
    if (mode) return mode.value === 'navigate';
    var accept = request.headers.accept;
    return !!accept && accept.value.indexOf('text/html') >= 0;
}
function signIn(request) {
    var query = [];
    for (var name in request.querystring) {
        var q = request.querystring[name];
        var values = q.multiValue || [q];
        for (var i = 0; i < values.length; i++) query.push(name + '=' + values[i].value);
    }
    var next = request.uri + (query.length ? '?' + query.join('&') : '');
    return { statusCode: 302, statusDescription: 'Found',
        headers: { location: { value: '/_app2it/start?next=' + encodeURIComponent(next) }, 'cache-control': { value: 'no-store' } } };
}
// mac is unpadded base64url(HMAC-SHA256(key, message)), as in pkg/appauth.
function mac(key, message) {
    return crypto.createHmac('sha256', key).update(message).digest('base64')
        .replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}
function same(a, b) {
    if (typeof b !== 'string' || a.length !== b.length) return false;
    var diff = 0;
    for (var i = 0; i < a.length; i++) diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
    return diff === 0;
}
// A token is "<expiry>.<hex HMAC-SHA256(key, '<host label>.<expiry>')>".
function validToken(key, label, token, now) {
    var parts = /^([0-9]{1,12})\.([0-9a-f]{64})$/.exec(token || '');
    if (!key || !parts || parseInt(parts[1], 10) <= now) return false;
    var want = crypto.createHmac('sha256', key).update(label + '.' + parts[1]).digest('hex');
    return same(want, parts[2]);
}
// closed answers for an app that is out of service.
function closed(request, maintenance, back, reason, now) {
    try { reason = decodeURIComponent(reason); } catch (error) { reason = ''; }
    var title = maintenance ? 'Down for maintenance' : 'This app is turned off';
    if (!maintenance) reason = 'Ask its owner or your platform team.';
    var later = back > now, when = later ? new Date(back * 1000).toISOString() : '';
    var accept = request.headers.accept ? request.headers.accept.value : '';
    var route = maintenance ? 'maintenance' : 'disabled', r;
    if (accept.indexOf('json') >= 0 && accept.indexOf('text/html') < 0) {
        var data = { error: 'app2it_' + route, message: title + '. ' + reason };
        if (later) data.back_at = when;
        r = reply(503, 'Service Unavailable', route, JSON.stringify(data) + '\n', 'application/json');
    } else {
        reason = reason.replace(/[&<>]/g, function (c) { return '&#' + c.charCodeAt(0) + ';'; });
        r = reply(503, 'Service Unavailable', route, '<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width">' +
            '<title>' + title + '</title><style>body{font:1.1rem/1.5 system-ui,sans-serif;max-width:34rem;margin:20vh auto;padding:0 1.5rem;color:#1b2433}' +
            '@media(prefers-color-scheme:dark){body{background:#111a28;color:#e6ebf4}}</style><h1>' + title + '</h1><p>' + reason + '</p>' +
            (later ? '<p>Expected back: ' + when.slice(0, 10) + ' ' + when.slice(11, 16) + ' UTC</p>' : '') + '</html>\n', 'text/html; charset=utf-8');
    }
    if (later) r.headers['retry-after'] = { value: String(back - now) };
    return r;
}
function missing() { return reply(404, 'Not Found', 'missing', 'Application not found\n'); }
function locked() {
    return reply(401, 'Unauthorized', 'private', 'This preview is private. Ask a project member for a link (app2it preview url).\n');
}
function unavailable() { return reply(503, 'Service Unavailable', 'protected', 'Sign-in is temporarily unavailable. Try again shortly.\n'); }
function reply(code, text, route, body, type) {
    return { statusCode: code, statusDescription: text,
        headers: { 'content-type': { value: type || 'text/plain; charset=utf-8' },
            'cache-control': { value: 'no-store' }, 'x-app2it-route': { value: route } }, body: body };
}
