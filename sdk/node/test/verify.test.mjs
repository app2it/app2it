import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { app2itAuth, verifyJob } from '../dist/index.js';

const fx = JSON.parse(readFileSync(new URL('./fixtures.json', import.meta.url)));
const jwksUrl = 'https://api.example.test/.well-known/app2it/jwks.json';

// jwks serves the given key sets in order (the last repeats); an Error
// entry makes that fetch fail.
function jwks(...sets) {
  let calls = 0;
  const fake = async (url) => {
    assert.equal(String(url), jwksUrl);
    const set = sets[Math.min(calls++, sets.length - 1)];
    if (set instanceof Error) throw set;
    return new Response(JSON.stringify(set), { headers: { 'content-type': 'application/json' } });
  };
  fake.calls = () => calls;
  return fake;
}
function setup(fetchImpl) {
  const clock = { seconds: fx.now };
  const auth = app2itAuth({ issuer: fx.issuer, projectId: fx.project_id, jwksUrl, fetch: fetchImpl, now: () => clock.seconds * 1000 });
  return { auth, clock };
}
const request = (token, host = fx.host) => ({ 'app2it-identity': token, 'x-forwarded-host': host });

test('a valid token is the user', async () => {
  const { auth } = setup(jwks(JSON.parse(JSON.stringify(fx.jwks))));
  const result = await auth.verify(request(fx.tokens.valid));
  assert.equal(result.status, 'user');
  assert.deepEqual(
    { id: result.user.id, email: result.user.email, name: result.user.name, roles: result.user.roles },
    { id: 'usr_ada', email: 'ada@example.test', name: 'Ada Lovelace', roles: ['admin', 'user'] });
  assert.equal(result.user.expiresAt.getTime(), (fx.now + 900) * 1000);
  // A Headers object works too, as do mixed-case host values.
  const headers = new Headers({ 'App2it-Identity': fx.tokens.valid, 'X-Forwarded-Host': fx.host.toUpperCase() });
  assert.equal((await auth.verify(headers)).status, 'user');
});

test('no header is anonymous', async () => {
  const fetchImpl = jwks(fx.jwks);
  const { auth } = setup(fetchImpl);
  assert.deepEqual(await auth.verify({ 'x-forwarded-host': fx.host }), { status: 'anonymous' });
  assert.equal(fetchImpl.calls(), 0);
});

test('tokens that are not for this app, or altered, are invalid', async () => {
  const { auth } = setup(jwks(fx.jwks));
  for (const name of ['wrong_audience', 'wrong_host', 'wrong_issuer', 'wrong_version', 'wrong_type', 'alg_mismatch', 'tampered', 'no_subject']) {
    assert.deepEqual(await auth.verify(request(fx.tokens[name])), { status: 'invalid' }, name);
  }
  for (const headers of [
    request('not-a-token'),
    request(fx.tokens.valid, 'kite.example.test'),
    { 'app2it-identity': fx.tokens.valid },
    { 'app2it-identity': [fx.tokens.valid, fx.tokens.valid], 'x-forwarded-host': fx.host },
  ]) {
    assert.deepEqual(await auth.verify(headers), { status: 'invalid' }, JSON.stringify(headers).slice(0, 80));
  }
});

test('expiry allows 60 seconds of clock skew', async () => {
  const { auth } = setup(jwks(fx.jwks));
  assert.equal((await auth.verify(request(fx.tokens.skewed))).status, 'user');
  assert.deepEqual(await auth.verify(request(fx.tokens.expired)), { status: 'expired' });
});

test('an unknown key is refetched at most once a minute', async () => {
  const fetchImpl = jwks(fx.jwks, fx.jwks_rotated);
  const { auth, clock } = setup(fetchImpl);
  assert.equal((await auth.verify(request(fx.tokens.valid))).status, 'user');
  assert.deepEqual(await auth.verify(request(fx.tokens.rotated)), { status: 'invalid' }); // within the minute
  assert.equal(fetchImpl.calls(), 1);
  clock.seconds += 61;
  assert.equal((await auth.verify(request(fx.tokens.rotated))).status, 'user');
  assert.equal(fetchImpl.calls(), 2);
  assert.deepEqual(await auth.verify(request(fx.tokens.unknown_key)), { status: 'invalid' });
  assert.equal(fetchImpl.calls(), 2);
});

test('no keys at all is unavailable, never a user', async () => {
  const fetchImpl = jwks(new Error('network down'), fx.jwks);
  const { auth, clock } = setup(fetchImpl);
  assert.deepEqual(await auth.verify(request(fx.tokens.valid)), { status: 'unavailable' });
  clock.seconds += 61;
  assert.equal((await auth.verify(request(fx.tokens.valid))).status, 'user');
});

test('configuration comes from the APP2IT_ variables, never the retired APPIT_ ones', () => {
  const saved = { ...process.env };
  try {
    delete process.env.APP2IT_ISSUER;
    Object.assign(process.env, { APPIT_ISSUER: fx.issuer, APPIT_PROJECT_ID: fx.project_id, APPIT_JWKS_URL: jwksUrl });
    assert.throws(() => app2itAuth(), /APP2IT_ISSUER/);
    Object.assign(process.env, { APP2IT_ISSUER: fx.issuer, APP2IT_PROJECT_ID: fx.project_id, APP2IT_JWKS_URL: jwksUrl });
    assert.ok(app2itAuth());
  } finally {
    process.env = saved;
  }
});

test('middleware sets req.app2itUser, or answers 401 or 503', async () => {
  const run = (auth, headers) => new Promise((resolve) => {
    const req = { headers };
    const res = { statusCode: 200, headers: {}, setHeader(n, v) { this.headers[n] = v; }, end(body) { resolve({ req, res: this, body, next: false }); } };
    auth.middleware()(req, res, () => resolve({ req, res, next: true }));
  });
  const ok = await run(setup(jwks(fx.jwks)).auth, request(fx.tokens.valid));
  assert.equal(ok.next, true);
  assert.equal(ok.req.app2itUser.id, 'usr_ada');
  assert.equal(ok.req.appitUser, undefined);
  const none = await run(setup(jwks(fx.jwks)).auth, {});
  assert.equal(none.res.statusCode, 401);
  assert.deepEqual(JSON.parse(none.body), { error: 'app2it_auth_required' });
  const down = await run(setup(jwks(new Error('down'))).auth, request(fx.tokens.valid));
  assert.equal(down.res.statusCode, 503);
});

test('a malformed key in the set does not hide the others', async () => {
  const set = { keys: [{ kty: 'EC', crv: 'P-256', kid: 'bad', x: 'AA', y: 'AA' }, ...fx.jwks.keys] };
  const { auth } = setup(jwks(set));
  assert.equal((await auth.verify(request(fx.tokens.valid))).status, 'user');
});

test('a repeated identity header is invalid, not anonymous', async () => {
  const { auth } = setup(jwks(fx.jwks));
  const headers = new Headers({ 'x-forwarded-host': fx.host });
  headers.append('app2it-identity', fx.tokens.valid);
  headers.append('app2it-identity', fx.tokens.valid);
  assert.deepEqual(await auth.verify(headers), { status: 'invalid' });
  assert.deepEqual(await auth.verify({ 'app2it-identity': 42, 'x-forwarded-host': fx.host }), { status: 'invalid' });
});

test('keys older than 10 minutes are refetched, so a revoked key stops verifying', async () => {
  const fetchImpl = jwks(fx.jwks, { keys: fx.jwks_rotated.keys.filter((k) => k.kid !== 'k1') });
  const { auth, clock } = setup(fetchImpl);
  assert.equal((await auth.verify(request(fx.tokens.valid))).status, 'user');
  clock.seconds += 9 * 60;
  assert.equal((await auth.verify(request(fx.tokens.valid))).status, 'user');
  assert.equal(fetchImpl.calls(), 1);
  clock.seconds += 60;
  assert.deepEqual(await auth.verify(request(fx.tokens.valid)), { status: 'invalid' });
  assert.equal(fetchImpl.calls(), 2);
});

test('a failed refetch of old keys keeps them', async () => {
  const fetchImpl = jwks(fx.jwks, new Error('network down'));
  const { auth, clock } = setup(fetchImpl);
  assert.equal((await auth.verify(request(fx.tokens.valid))).status, 'user');
  clock.seconds += 10 * 60;
  assert.equal((await auth.verify(request(fx.tokens.valid))).status, 'user');
  assert.equal(fetchImpl.calls(), 2);
  // Retried at most once a minute while the keys stay old.
  assert.equal((await auth.verify(request(fx.tokens.valid))).status, 'user');
  assert.equal(fetchImpl.calls(), 2);
  clock.seconds += 61;
  assert.equal((await auth.verify(request(fx.tokens.valid))).status, 'user');
  assert.equal(fetchImpl.calls(), 3);
});

test('an empty key set does not replace the loaded keys', async () => {
  const fetchImpl = jwks(fx.jwks, { keys: [] });
  const { auth, clock } = setup(fetchImpl);
  assert.equal((await auth.verify(request(fx.tokens.valid))).status, 'user');
  clock.seconds += 61;
  assert.deepEqual(await auth.verify(request(fx.tokens.unknown_key)), { status: 'invalid' });
  assert.equal(fetchImpl.calls(), 2);
  assert.equal((await auth.verify(request(fx.tokens.valid))).status, 'user');
});

test('a key fetch that hangs times out after 3 seconds', async () => {
  const hanging = (url, init) => new Promise((_, reject) => {
    assert.ok(init?.signal, 'fetch has an abort signal');
    init.signal.addEventListener('abort', () => reject(init.signal.reason));
  });
  const { auth } = setup(hanging);
  const started = performance.now();
  assert.deepEqual(await auth.verify(request(fx.tokens.valid)), { status: 'unavailable' });
  const elapsed = performance.now() - started;
  assert.ok(elapsed >= 2_500 && elapsed < 4_500, `took ${elapsed} ms`);
});

test('boundary: expired exactly at the 60 second skew', async () => {
  const { auth } = setup(jwks(fx.jwks));
  assert.equal((await auth.verify(request(fx.tokens.edge_valid))).status, 'user');
  assert.deepEqual(await auth.verify(request(fx.tokens.edge_expired)), { status: 'expired' });
});

test('middleware passes an unexpected error to next', async () => {
  const { auth } = setup(jwks(fx.jwks));
  const boom = new Error('boom');
  const req = { headers: new Proxy({}, { get() { throw boom; } }) };
  const res = { statusCode: 200, setHeader() {}, end() { assert.fail('answered instead of calling next'); } };
  const got = await new Promise((resolve) => auth.middleware()(req, res, resolve));
  assert.equal(got, boom);
});

// Calls signed by pkg/jobs, which also checks them (TestSDKJobFixture).
const jobs = JSON.parse(readFileSync(new URL('./jobs.json', import.meta.url)));
const jobNow = () => jobs.now * 1000;
const jobHeaders = (c) => ({ 'x-app2it-job': c.job, 'x-app2it-job-signature': c.signature });

test('verifyJob accepts only calls app2it signed for the path', () => {
  for (const c of jobs.calls) {
    assert.equal(verifyJob(jobHeaders(c), c.path, { secret: jobs.secret, now: jobNow }), c.ok ? c.job : undefined, c.name);
  }
  const { path, ...valid } = jobs.calls[0];
  const saved = process.env.APP2IT_JOB_SECRET;
  delete process.env.APP2IT_JOB_SECRET;
  assert.equal(verifyJob(jobHeaders(valid), path, { now: jobNow }), undefined, 'no secret');
  if (saved !== undefined) process.env.APP2IT_JOB_SECRET = saved;
  assert.equal(verifyJob({}, path, { secret: jobs.secret, now: jobNow }), undefined);
  const twice = { ...jobHeaders(valid), 'x-app2it-job': [valid.job, valid.job] };
  assert.equal(verifyJob(twice, path, { secret: jobs.secret, now: jobNow }), undefined);
});

test('middleware lets a signed job through without a user', async () => {
  const auth = app2itAuth({ issuer: fx.issuer, projectId: fx.project_id, jwksUrl, fetch: jwks(fx.jwks), now: jobNow, jobSecret: jobs.secret });
  const run = (req) => new Promise((resolve) => {
    const res = { statusCode: 200, setHeader() {}, end() { resolve({ req, status: this.statusCode }); } };
    auth.middleware()(req, res, () => resolve({ req, status: 'next' }));
  });
  for (const c of jobs.calls) {
    const got = await run({ method: 'POST', url: c.path, headers: jobHeaders(c) });
    assert.deepEqual([got.status, got.req.app2itJob, got.req.app2itUser], c.ok ? ['next', c.job, undefined] : [401, undefined, undefined], c.name);
  }
  const { path, ...valid } = jobs.calls[0];
  assert.equal((await run({ method: 'POST', url: '/', originalUrl: path, headers: jobHeaders(valid) })).status, 'next');
  assert.equal((await run({ method: 'GET', url: path, headers: jobHeaders(valid) })).status, 401);
  // A bad identity is never excused by job headers.
  assert.equal((await run({ method: 'POST', url: path, headers: { ...jobHeaders(valid), ...request(fx.tokens.tampered) } })).status, 401);
});
