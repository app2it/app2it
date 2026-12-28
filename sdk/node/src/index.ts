// Reads the app2it user from the App2it-Identity header that app2it's edge adds
// on hosts protected by app2it sign-in (docs/users/app-sign-in.md). No
// dependencies: Node 24's fetch and crypto verify the ES256 token.
import { createHmac, createPublicKey, timingSafeEqual, verify as verifySignature, type JsonWebKey, type KeyObject } from 'node:crypto';

export interface App2itUser {
  id: string;
  email: string;
  name: string;
  roles: string[];
  expiresAt: Date;
}

export type App2itResult =
  | { status: 'user'; user: App2itUser }
  | { status: 'anonymous' | 'invalid' | 'expired' | 'unavailable' };

export interface App2itAuthOptions {
  issuer?: string; // default: process.env.APP2IT_ISSUER
  projectId?: string; // default: process.env.APP2IT_PROJECT_ID
  jwksUrl?: string; // default: process.env.APP2IT_JWKS_URL
  fetch?: typeof fetch;
  now?: () => number; // milliseconds since the epoch; for tests
  jobSecret?: string; // default: process.env.APP2IT_JOB_SECRET
}

// Request headers as Node's http module, Express, Fastify or fetch give them.
// Plain objects need lowercase names.
export type HeaderBag = Headers | Record<string, string | string[] | undefined>;

export interface ResponseLike {
  statusCode: number;
  setHeader(name: string, value: string): unknown;
  end(body?: string): unknown;
}

export interface App2itAuth {
  verify(headers: HeaderBag): Promise<App2itResult>;
  // middleware returns Connect-style middleware (Express and similar). On a
  // user it sets req.app2itUser and calls next. A scheduled job's signed call
  // has no user: it sets req.app2itJob and calls next. Otherwise it
  // answers 401 or 503 itself. An unexpected error is passed to next(error).
  middleware(): Middleware;
}

export interface RequestLike {
  headers: HeaderBag;
  method?: string;
  url?: string;
  originalUrl?: string; // Express: the URL before any router's prefix is removed
  app2itUser?: App2itUser;
  app2itJob?: string;
}

export type Middleware = (req: RequestLike, res: ResponseLike, next: (error?: unknown) => void) => void;

const tokenType = 'app2it-id+jwt';
const clockSkew = 60; // seconds, as pkg/appauth.ClockSkew
const refetchAfter = 60_000; // milliseconds between key fetches
const maxKeyAge = 10 * 60_000; // milliseconds before loaded keys are refetched, so a revoked key stops verifying
const maxJobAge = 300; // seconds a job's signature is valid, either way, as pkg/jobs.Verify
const fetchTimeout = 3_000; // milliseconds a key fetch may take

export function app2itAuth(options: App2itAuthOptions = {}): App2itAuth {
  const issuer = options.issuer ?? process.env.APP2IT_ISSUER;
  const projectId = options.projectId ?? process.env.APP2IT_PROJECT_ID;
  const jwksUrl = options.jwksUrl ?? process.env.APP2IT_JWKS_URL;
  if (!issuer || !projectId || !jwksUrl) {
    throw new Error('app2it sign-in needs APP2IT_ISSUER, APP2IT_PROJECT_ID and APP2IT_JWKS_URL; app2it sets them on every deployment');
  }
  const audience = `app2it:project:${projectId}`;
  const fetchKeys = options.fetch ?? fetch;
  const now = options.now ?? Date.now;
  const keys = new Map<string, KeyObject>();
  let fetchedAt = -Infinity; // last fetch attempt
  let loadedAt = -Infinity; // last fetch that replaced the keys
  let loading: Promise<void> | undefined;

  async function refresh(): Promise<void> {
    try {
      const response = await fetchKeys(jwksUrl!, { headers: { accept: 'application/json' }, signal: AbortSignal.timeout(fetchTimeout) });
      if (!response.ok) return;
      const set = (await response.json()) as { keys?: (JsonWebKey & { kid?: unknown })[] };
      const fresh = new Map<string, KeyObject>();
      for (const jwk of set.keys ?? []) {
        if (jwk.kty === 'EC' && jwk.crv === 'P-256' && typeof jwk.kid === 'string') {
          try {
            fresh.set(jwk.kid, createPublicKey({ key: jwk, format: 'jwk' }));
          } catch {
            // Skip a malformed key; the others still verify.
          }
        }
      }
      // A set without a usable key is treated as a failed fetch, never as a
      // reason to drop the keys already loaded.
      if (fresh.size === 0) return;
      keys.clear();
      for (const [kid, key] of fresh) keys.set(kid, key);
      loadedAt = now();
    } catch {
      // Keep the keys already loaded; with none, results are "unavailable".
    } finally {
      fetchedAt = now();
    }
  }

  function load(): Promise<void> {
    loading ??= refresh().finally(() => {
      loading = undefined;
    });
    return loading;
  }

  async function keyFor(kid: string): Promise<KeyObject | 'unknown' | 'unavailable'> {
    // Fetch for an unknown kid, or when the keys are old (a known kid may have
    // been revoked), at most once a minute either way.
    const t = now();
    if ((!keys.has(kid) || t - loadedAt >= maxKeyAge) && t - fetchedAt >= refetchAfter) await load();
    return keys.get(kid) ?? (keys.size === 0 ? 'unavailable' : 'unknown');
  }

  async function verify(headers: HeaderBag): Promise<App2itResult> {
    const token = header(headers, 'app2it-identity');
    if (token === undefined) return { status: 'anonymous' };
    if (token === repeated) return { status: 'invalid' };
    const parts = token.split('.');
    const head = parts.length === 3 ? decode(parts[0]) : undefined;
    const claims = parts.length === 3 ? decode(parts[1]) : undefined;
    if (!head || !claims || head.alg !== 'ES256' || head.typ !== tokenType || typeof head.kid !== 'string') return { status: 'invalid' };
    const key = await keyFor(head.kid);
    if (key === 'unavailable') return { status: 'unavailable' };
    if (key === 'unknown') return { status: 'invalid' };
    const signature = Buffer.from(parts[2], 'base64url');
    const signed = Buffer.from(`${parts[0]}.${parts[1]}`);
    if (signature.length !== 64 || !verifySignature('sha256', signed, { key, dsaEncoding: 'ieee-p1363' }, signature)) {
      return { status: 'invalid' };
    }
    // The edge sets X-Forwarded-Host to the host the request was made to.
    const forwarded = header(headers, 'x-forwarded-host');
    const host = typeof forwarded === 'string' ? forwarded.toLowerCase() : undefined;
    if (claims.v !== 1 || claims.iss !== issuer || claims.aud !== audience || typeof claims.sub !== 'string' || claims.sub === '' ||
      host === undefined || claims.host !== host || typeof claims.exp !== 'number') {
      return { status: 'invalid' };
    }
    if (now() / 1000 > claims.exp + clockSkew) return { status: 'expired' };
    const roles = Array.isArray(claims.roles) ? claims.roles.filter((r): r is string => typeof r === 'string') : [];
    return { status: 'user', user: { id: claims.sub, email: text(claims.email), name: text(claims.name), roles, expiresAt: new Date(claims.exp * 1000) } };
  }

  function middleware(): Middleware {
    return (req, res, next) => {
      verify(req.headers).then((result) => {
        if (result.status === 'user') {
          req.app2itUser = result.user;
          next();
          return;
        }
        // Only a request without any identity can be a job's: the edge adds none.
        const job = result.status === 'anonymous' && req.method === 'POST'
          ? verifyJob(req.headers, req.originalUrl ?? req.url ?? '', { secret: options.jobSecret, now }) : undefined;
        if (job !== undefined) {
          req.app2itJob = job;
          next();
          return;
        }
        const unavailable = result.status === 'unavailable';
        res.statusCode = unavailable ? 503 : 401;
        res.setHeader('content-type', 'application/json');
        res.setHeader('cache-control', 'no-store');
        res.end(JSON.stringify({ error: unavailable ? 'app2it_auth_unavailable' : 'app2it_auth_required' }) + '\n');
      }, (error: unknown) => next(error));
    };
  }

  return { verify, middleware };
}

// verifyJob returns the name of the scheduled job a request comes from, or
// undefined when app2it didn't sign it for this path. path is the request's
// path with any query, as in app2it.toml. Jobs are POST requests.
export function verifyJob(headers: HeaderBag, path: string, options: { secret?: string; now?: () => number } = {}): string | undefined {
  const secret = options.secret ?? process.env.APP2IT_JOB_SECRET;
  const job = header(headers, 'x-app2it-job');
  const signature = header(headers, 'x-app2it-job-signature');
  if (!secret || typeof job !== 'string' || job === '' || typeof signature !== 'string') return undefined;
  const parts = /^t=([0-9]{1,12}),v1=([0-9a-f]{64})$/.exec(signature);
  if (!parts || Math.abs((options.now ?? Date.now)() / 1000 - Number(parts[1])) > maxJobAge) return undefined;
  const want = createHmac('sha256', secret).update(`${parts[1]}.${job}.${path}`).digest();
  return timingSafeEqual(want, Buffer.from(parts[2], 'hex')) ? job : undefined;
}

const repeated = Symbol('repeated header');

// header returns one header value, or repeated for a header that appears more
// than once or isn't a string; a repeated header is never trusted.
function header(headers: HeaderBag, name: string): string | typeof repeated | undefined {
  if (headers instanceof Headers) return headers.get(name) ?? undefined;
  const value: unknown = headers[name];
  if (value === undefined) return undefined;
  if (Array.isArray(value)) return value.length === 1 && typeof value[0] === 'string' ? value[0] : repeated;
  return typeof value === 'string' ? value : repeated;
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any -- claims are checked field by field
function decode(part: string): Record<string, any> | undefined {
  try {
    const value: unknown = JSON.parse(Buffer.from(part, 'base64url').toString('utf8'));
    return value !== null && typeof value === 'object' && !Array.isArray(value) ? (value as Record<string, any>) : undefined;
  } catch {
    return undefined;
  }
}

function text(value: unknown): string {
  return typeof value === 'string' ? value : '';
}

