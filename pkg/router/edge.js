import cf from 'cloudfront';
const rootDomain = __APPIT_DOMAIN__;
const kvs = cf.kvs();

async function handler(event) {
    var request = event.request;
    var host = request.headers.host ? request.headers.host.value.toLowerCase() : '';
    var suffix = '.' + rootDomain;
    if (!host.endsWith(suffix)) return missing();
    var slug = host.slice(0, -suffix.length);
    if (!/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(slug)) return missing();
    var domain;
    try { domain = await kvs.get(slug); } catch (error) { return missing(); }
    // Route data is written only by the control plane. Check it here too so
    // corrupt data can never turn this into an arbitrary outbound proxy.
    if (!/^[a-z0-9.-]+\.lambda-web\.[a-z0-9-]+\.on\.aws$/.test(domain)) return missing();
    request.headers['x-forwarded-host'] = { value: host };
    // Inherit the attached OAC's always-amz-auth mode. Explicitly specifying
    // the older helper's "always" would replace viewer authorization and is
    // unsupported by WebFunction origins.
    cf.updateRequestOrigin({ domainName: domain });
    return request;
}
function missing() {
    return { statusCode: 404, statusDescription: 'Not Found',
        headers: { 'content-type': { value: 'text/plain; charset=utf-8' },
            'cache-control': { value: 'no-store' }, 'x-appit-route': { value: 'missing' } },
        body: 'Application not found\n' };
}
