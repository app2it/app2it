import cf from 'cloudfront';
import crypto from 'crypto';
const rootDomain = __APPIT_DOMAIN__;
const kvs = cf.kvs();
const cookieName = '__Host-appit-preview';

async function handler(event) {
    var request = event.request;
    var host = request.headers.host ? request.headers.host.value.toLowerCase() : '';
    var suffix = '.' + rootDomain;
    if (!host.endsWith(suffix)) return missing();
    var slug = host.slice(0, -suffix.length);
    if (!/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(slug)) return missing();
    var domain;
    try { domain = await kvs.get(slug); } catch (error) { return missing(); }
    // Private hosts (previews and releases awaiting promote, D59) are stored
    // as "p:<domain>" and need a signed token for this exact host.
    var isPrivate = domain.startsWith('p:');
    if (isPrivate) domain = domain.slice(2);
    // Route data is written only by the control plane. Check it here too so
    // corrupt data can never turn this into an arbitrary outbound proxy.
    if (!/^[a-z0-9.-]+\.lambda-web\.[a-z0-9-]+\.on\.aws$/.test(domain)) return missing();
    if (isPrivate) {
        var key;
        try { key = await kvs.get('_key'); } catch (error) { return locked(); }
        var now = Math.floor(Date.now() / 1000);
        if (request.uri === '/_appit/auth') {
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
        delete request.cookies[cookieName]; // the app never sees it
    }
    request.headers['x-forwarded-host'] = { value: host };
    // Inherit the attached OAC's always-amz-auth mode. Explicitly specifying
    // the older helper's "always" would replace viewer authorization and is
    // unsupported by WebFunction origins.
    cf.updateRequestOrigin({ domainName: domain });
    return request;
}
// A token is "<expiry>.<hex HMAC-SHA256(key, '<host label>.<expiry>')>".
function validToken(key, label, token, now) {
    var parts = /^([0-9]{1,12})\.([0-9a-f]{64})$/.exec(token || '');
    if (!key || !parts || parseInt(parts[1], 10) <= now) return false;
    var want = crypto.createHmac('sha256', key).update(label + '.' + parts[1]).digest('hex');
    var diff = 0;
    for (var i = 0; i < 64; i++) diff |= want.charCodeAt(i) ^ parts[2].charCodeAt(i);
    return diff === 0;
}
function missing() {
    return { statusCode: 404, statusDescription: 'Not Found',
        headers: { 'content-type': { value: 'text/plain; charset=utf-8' },
            'cache-control': { value: 'no-store' }, 'x-appit-route': { value: 'missing' } },
        body: 'Application not found\n' };
}
function locked() {
    return { statusCode: 401, statusDescription: 'Unauthorized',
        headers: { 'content-type': { value: 'text/plain; charset=utf-8' },
            'cache-control': { value: 'no-store' }, 'x-appit-route': { value: 'private' } },
        body: 'This preview is private. Ask a project member for a link (appit preview url).\n' };
}
