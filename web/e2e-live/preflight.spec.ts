import { execFileSync } from 'node:child_process';
import { expect, test } from '@playwright/test';
import { api, app } from './live';

test('signing keys are published', async ({ request }) => {
  const jwks = await (await request.get(`${api()}/.well-known/app2it/jwks.json`)).json();
  expect(jwks.keys.some((k: { kty: string; crv: string; alg: string }) => k.kty === 'EC' && k.crv === 'P-256' && k.alg === 'ES256')).toBe(true);
});

test('unknown sign-in paths are not found', async ({ request }) => {
  expect((await request.get(app('auth-demo', '/_app2it/nonexistent'), { maxRedirects: 0 })).status()).toBe(404);
});

// infra/aws/hosting-edge.tf: the load balancer is open to the internet. Its
// default action answers 404, and /_app2it/* and /.well-known/app2it/* forward to
// the control plane (listener rule hosting_app_auth), which answers 403
// ("This request did not come through app2it.") unless X-App2it-Edge is a valid
// assertion for X-Forwarded-Host (pkg/api/appauth.go edgeRequest). So a direct
// sign-in request must be refused with 403, as must one with a forged host.
test('the control-plane origin refuses sign-in requests that bypass CloudFront', async ({ request }) => {
  const region = process.env.MA5_REGION ?? 'us-east-1';
  const lb = execFileSync('aws', ['elbv2', 'describe-load-balancers', '--names', `app2it-${process.env.APP2IT_ENV ?? 'dev'}-api`,
    '--region', region, '--query', 'LoadBalancers[0].DNSName', '--output', 'text'], { encoding: 'utf8' }).trim();
  expect(lb).toMatch(/elb\.amazonaws\.com$/);
  const direct = await request.get(`https://${lb}/_app2it/start`, { ignoreHTTPSErrors: true, maxRedirects: 0, failOnStatusCode: false });
  expect(direct.status()).toBe(403);
  const forged = await request.get(`https://${lb}/_app2it/start`, { headers: { 'x-forwarded-host': new URL(app('auth-demo')).host, 'x-app2it-edge': 'forged' }, ignoreHTTPSErrors: true, maxRedirects: 0, failOnStatusCode: false });
  expect(forged.status()).toBe(403);
});

test('public and protected apps answer anonymous visitors correctly', async ({ request }) => {
  expect((await request.get(app('lantern'))).status()).toBe(200);
  const forged = await request.get(app('auth-demo', '/api/me'), { headers: { 'app2it-identity': 'forged.identity.token', accept: 'application/json' }, maxRedirects: 0 });
  expect(forged.status()).toBe(401);
  const browse = await request.get(app('auth-demo'), { headers: { accept: 'text/html' }, maxRedirects: 0 });
  expect(browse.status()).toBe(302);
});
