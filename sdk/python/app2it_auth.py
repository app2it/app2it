"""Reads the app2it user from the App2it-Identity header that app2it's edge adds
on hosts protected by app2it sign-in (docs/users/app-sign-in.md).

Copy this file into your app and add "cryptography" to its dependencies: Python
has no ES256 of its own. It follows sdk/node, and both are tested against
the same tokens.
"""

import asyncio
import base64
import hashlib
import hmac
import json
import os
import re
import threading
import time
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from datetime import datetime, timezone

from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.hazmat.primitives.asymmetric.utils import encode_dss_signature

__all__ = ["App2itAuth", "App2itResult", "App2itUser", "ASGIMiddleware", "WSGIMiddleware", "verify_job"]

_TOKEN_TYPE = "app2it-id+jwt"
_CLOCK_SKEW = 60  # seconds, as pkg/appauth.ClockSkew
_REFETCH_AFTER = 60  # seconds between key fetches
_MAX_KEY_AGE = 600  # seconds before loaded keys are refetched, so a revoked key stops verifying
_FETCH_TIMEOUT = 3  # seconds a key fetch may take
_MAX_JOB_AGE = 300  # seconds a job's signature is valid, either way, as pkg/jobs.Verify
_REPEATED = object()


@dataclass(frozen=True)
class App2itUser:
    id: str  # stable; email is profile data
    email: str
    name: str
    roles: list = field(default_factory=list)
    expires_at: datetime = None


@dataclass(frozen=True)
class App2itResult:
    status: str  # "user", "anonymous", "invalid", "expired" or "unavailable"
    user: App2itUser = None  # set only for "user"


class App2itAuth:
    """Verifies requests. Create one per app: it keeps app2it's signing keys."""

    def __init__(self, issuer=None, project_id=None, jwks_url=None, fetch=None, now=time.time, job_secret=None):
        self._issuer = issuer or os.environ.get("APP2IT_ISSUER")
        project_id = project_id or os.environ.get("APP2IT_PROJECT_ID")
        self._jwks_url = jwks_url or os.environ.get("APP2IT_JWKS_URL")
        if not (self._issuer and project_id and self._jwks_url):
            raise RuntimeError("app2it sign-in needs APP2IT_ISSUER, APP2IT_PROJECT_ID and APP2IT_JWKS_URL; "
                               "app2it sets them on every deployment")
        self._audience = "app2it:project:" + project_id
        self._fetch = fetch or _fetch
        self._now = now
        self._job_secret = job_secret
        self._lock = threading.Lock()
        self._keys = {}
        self._fetched_at = self._loaded_at = float("-inf")

    def verify(self, headers):
        """Returns an App2itResult for a request's headers: a Flask, Django,
        Starlette or FastAPI request.headers, or a dict. Only "user" means
        that someone is signed in. It may fetch keys, so call it from async
        code with asyncio.to_thread, or use ASGIMiddleware."""
        token = _header(headers, "app2it-identity")
        if token is None:
            return App2itResult("anonymous")
        invalid = App2itResult("invalid")
        parts = token.split(".") if token is not _REPEATED else []
        if len(parts) != 3:
            return invalid
        head, claims, signature = _decode(parts[0]), _decode(parts[1]), _base64url(parts[2])
        if (head is None or claims is None or head.get("alg") != "ES256" or head.get("typ") != _TOKEN_TYPE
                or not isinstance(head.get("kid"), str)):
            return invalid
        key, have_keys = self._key(head["kid"])
        if key is None:
            return invalid if have_keys else App2itResult("unavailable")
        if signature is None or len(signature) != 64:
            return invalid
        der = encode_dss_signature(int.from_bytes(signature[:32], "big"), int.from_bytes(signature[32:], "big"))
        try:
            key.verify(der, f"{parts[0]}.{parts[1]}".encode(), ec.ECDSA(hashes.SHA256()))
        except InvalidSignature:
            return invalid
        # The edge sets X-Forwarded-Host to the host the request was made to.
        host = _header(headers, "x-forwarded-host")
        expires = claims.get("exp")
        if (not _number(claims.get("v")) or claims["v"] != 1 or claims.get("iss") != self._issuer
                or claims.get("aud") != self._audience or not _text(claims.get("sub"))
                or not isinstance(host, str) or claims.get("host") != host.lower() or not _number(expires)):
            return invalid
        if self._now() > expires + _CLOCK_SKEW:
            return App2itResult("expired")
        roles = claims.get("roles")
        roles = [r for r in roles if isinstance(r, str)] if isinstance(roles, list) else []
        return App2itResult("user", App2itUser(claims["sub"], _text(claims.get("email")), _text(claims.get("name")), roles,
                                               datetime.fromtimestamp(expires, timezone.utc)))

    def _job(self, result, method, headers, path):
        # Only a request without any identity can be a job's: the edge adds none.
        if result.status != "anonymous" or method != "POST":
            return None
        return verify_job(headers, path, self._job_secret, self._now)

    def _stale(self, kid):
        # Fetch for an unknown kid, or when the keys are old (a known kid may
        # have been revoked), at most once a minute either way.
        now = self._now()
        return (kid not in self._keys or now - self._loaded_at >= _MAX_KEY_AGE) and now - self._fetched_at >= _REFETCH_AFTER

    def _key(self, kid):
        if self._stale(kid):
            with self._lock:  # one fetch at a time; the others use its result
                if self._stale(kid):
                    self._refresh()
        keys = self._keys
        return keys.get(kid), bool(keys)

    def _refresh(self):
        try:
            fresh = {}
            for jwk in self._fetch(self._jwks_url).get("keys") or []:
                try:
                    if jwk["kty"] == "EC" and jwk["crv"] == "P-256" and isinstance(jwk["kid"], str):
                        x, y = (int.from_bytes(_base64url(jwk[c]), "big") for c in "xy")
                        fresh[jwk["kid"]] = ec.EllipticCurvePublicNumbers(x, y, ec.SECP256R1()).public_key()
                except (KeyError, TypeError, ValueError):
                    pass  # Skip a malformed key; the others still verify.
            # A set without a usable key is treated as a failed fetch, never as
            # a reason to drop the keys already loaded.
            if fresh:
                self._keys = fresh
                self._loaded_at = self._now()
        except Exception:
            pass  # Keep the keys already loaded; with none, results are "unavailable".
        finally:
            self._fetched_at = self._now()


def verify_job(headers, path, secret=None, now=time.time):
    """Returns the name of the scheduled job a request comes from, or None when
    app2it didn't sign it for this path. path is the request's path with any
    query, as in app2it.toml. Jobs are POST requests."""
    secret = secret or os.environ.get("APP2IT_JOB_SECRET")
    job, signature = _header(headers, "x-app2it-job"), _header(headers, "x-app2it-job-signature")
    if not secret or not job or job is _REPEATED or not isinstance(signature, str):
        return None
    parts = re.fullmatch(r"t=([0-9]{1,12}),v1=([0-9a-f]{64})", signature)
    if not parts or abs(now() - int(parts[1])) > _MAX_JOB_AGE:
        return None
    want = hmac.new(secret.encode(), f"{parts[1]}.{job}.{path}".encode(), hashlib.sha256).hexdigest()
    return job if hmac.compare_digest(want, parts[2]) else None


class ASGIMiddleware:
    """For FastAPI and Starlette: app.add_middleware(ASGIMiddleware). The user is
    request.state.app2it_user. A scheduled job's signed call has no user;
    request.state.app2it_job is its name. Anything else gets 401, or 503
    without keys."""

    def __init__(self, app, auth=None):
        self.app, self.auth = app, auth or App2itAuth()

    async def __call__(self, scope, receive, send):
        if scope["type"] not in ("http", "websocket"):
            return await self.app(scope, receive, send)
        result = await asyncio.to_thread(self.auth.verify, scope["headers"])
        if result.status == "user":
            scope.setdefault("state", {})["app2it_user"] = result.user
            return await self.app(scope, receive, send)
        path = (scope.get("raw_path") or _quote(scope.get("path", "")).encode()).decode("latin-1")
        job = self.auth._job(result, scope.get("method"), scope["headers"], _target(path, scope.get("query_string", b"").decode("latin-1")))
        if job:
            scope.setdefault("state", {})["app2it_job"] = job
            return await self.app(scope, receive, send)
        if scope["type"] == "websocket":
            return await send({"type": "websocket.close", "code": 1008})
        status, headers, body = _refusal(result)
        await send({"type": "http.response.start", "status": status,
                    "headers": [(k.lower().encode(), v.encode()) for k, v in headers]})
        await send({"type": "http.response.body", "body": body})


class WSGIMiddleware:
    """For Flask (app.wsgi_app = WSGIMiddleware(app.wsgi_app)) and Django (wrap
    application in wsgi.py). The user is request.environ["app2it.user"]. A
    scheduled job's signed call has no user; request.environ["app2it.job"] is
    its name. Anything else gets 401, or 503 without keys."""

    def __init__(self, app, auth=None):
        self.app, self.auth = app, auth or App2itAuth()

    def __call__(self, environ, start_response):
        names = ("app2it-identity", "x-forwarded-host", "x-app2it-job", "x-app2it-job-signature")
        keys = {name: "HTTP_" + name.upper().replace("-", "_") for name in names}
        headers = {name: environ[key] for name, key in keys.items() if key in environ}
        result = self.auth.verify(headers)
        if result.status == "user":
            environ["app2it.user"] = result.user
            return self.app(environ, start_response)
        path = _quote((environ.get("SCRIPT_NAME", "") + environ.get("PATH_INFO", "")).encode("latin-1"))
        job = self.auth._job(result, environ.get("REQUEST_METHOD"), headers, _target(path, environ.get("QUERY_STRING", "")))
        if job:
            environ["app2it.job"] = job
            return self.app(environ, start_response)
        status, headers, body = _refusal(result)
        start_response("503 Service Unavailable" if status == 503 else "401 Unauthorized", headers)
        return [body]


def _quote(path):
    return urllib.parse.quote(path, safe="/:@!$&'()*+,;=~")


def _target(path, query):
    return path + "?" + query if query else path


def _refusal(result):
    unavailable = result.status == "unavailable"
    body = json.dumps({"error": "app2it_auth_unavailable" if unavailable else "app2it_auth_required"}).encode() + b"\n"
    headers = [("Content-Type", "application/json"), ("Cache-Control", "no-store"), ("Content-Length", str(len(body)))]
    return (503 if unavailable else 401), headers, body


def _fetch(url):
    request = urllib.request.Request(url, headers={"Accept": "application/json"})
    with urllib.request.urlopen(request, timeout=_FETCH_TIMEOUT) as response:
        return json.load(response)


def _header(headers, name):
    """One header's value, None without it, or _REPEATED for a header that
    appears more than once: a repeated header is never trusted."""
    pairs = headers.items() if hasattr(headers, "items") else headers
    found = []
    for key, value in pairs:
        key = key.decode("latin-1") if isinstance(key, bytes) else key
        if key.lower() == name:
            found += value if isinstance(value, (list, tuple)) else [value]
    if not found:
        return None
    value = found[0].decode("latin-1") if isinstance(found[0], bytes) else found[0]
    return value if len(found) == 1 and isinstance(value, str) else _REPEATED


def _base64url(value):
    try:
        return base64.b64decode(value + "=" * (-len(value) % 4), altchars=b"-_", validate=True)
    except ValueError:
        return None


def _decode(part):
    try:
        value = json.loads(_base64url(part) or b"")
    except (ValueError, RecursionError):
        return None
    return value if isinstance(value, dict) else None


def _number(value):
    return isinstance(value, (int, float)) and not isinstance(value, bool)


def _text(value):
    return value if isinstance(value, str) else ""
