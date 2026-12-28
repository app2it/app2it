"""Run with scripts/sdk-python-test.sh. The tokens are sdk/node's, made by pkg/appauth."""

import asyncio
import copy
import json
import pathlib
import threading
import unittest

from app2it_auth import App2itAuth, ASGIMiddleware, WSGIMiddleware

FX = json.loads((pathlib.Path(__file__).parent.parent / "node/test/fixtures.json").read_text())
TOKENS = FX["tokens"]


def request(token, host=FX["host"]):
    return {"App2it-Identity": token, "X-Forwarded-Host": host}


class Case(unittest.TestCase):
    def setUp(self):
        self.time, self.fetches, self.sets = FX["now"], 0, [FX["jwks"]]
        self.auth = App2itAuth(FX["issuer"], FX["project_id"], "https://api.example.test/jwks", self.fetch, lambda: self.time)

    def fetch(self, url):
        served = self.sets[min(self.fetches, len(self.sets) - 1)]
        self.fetches += 1
        if isinstance(served, Exception):
            raise served
        return copy.deepcopy(served)

    def status(self, token, **kwargs):
        return self.auth.verify(request(token, **kwargs)).status


class Verify(Case):
    def test_user(self):
        result = self.auth.verify(request(TOKENS["valid"], FX["host"].upper()))
        user = result.user
        self.assertEqual((result.status, user.id, user.email, user.name, user.roles),
                         ("user", "usr_ada", "ada@example.test", "Ada Lovelace", ["admin", "user"]))
        self.assertEqual(user.expires_at.timestamp(), FX["now"] + 900)

    def test_anonymous_fetches_nothing(self):
        self.assertEqual(self.auth.verify({"X-Forwarded-Host": FX["host"]}).status, "anonymous")
        self.assertEqual(self.fetches, 0)

    def test_other_or_altered_tokens(self):
        for name in ("wrong_audience", "wrong_host", "wrong_issuer", "wrong_version", "wrong_type", "alg_mismatch", "tampered", "no_subject"):
            self.assertEqual(self.status(TOKENS[name]), "invalid", name)
        valid = TOKENS["valid"]
        for bad in ("", "x", "a.b.c", "..", valid + ".", valid[:-4], valid + "é", f"{valid},{valid}", "[" * 9000 + ".e30.x"):
            self.assertEqual(self.status(bad), "invalid", bad[:20])
        self.assertEqual(self.status(valid, host="kite.example.test"), "invalid")
        self.assertEqual(self.auth.verify({"App2it-Identity": valid}).status, "invalid")

    def test_repeated_headers(self):
        host = (b"x-forwarded-host", FX["host"].encode())
        token = (b"app2it-identity", TOKENS["valid"].encode())
        self.assertEqual(self.auth.verify([host, token]).status, "user")
        self.assertEqual(self.auth.verify([host, token, token]).status, "invalid")
        self.assertEqual(self.auth.verify([host, host, token]).status, "invalid")

    def test_expiry(self):
        self.assertEqual(self.status(TOKENS["expired"]), "expired")
        self.assertEqual(self.status(TOKENS["skewed"]), "user")

    def test_edge_tokens(self):
        self.assertEqual(self.status(TOKENS["edge_valid"]), "user")
        self.assertEqual(self.status(TOKENS["edge_expired"]), "expired")


class Keys(Case):
    def test_unavailable_then_recovers(self):
        self.sets = [OSError("down"), {"keys": []}, FX["jwks"]]
        self.assertEqual(self.status(TOKENS["valid"]), "unavailable")
        self.assertEqual(self.status(TOKENS["valid"]), "unavailable")
        self.assertEqual(self.fetches, 1)
        self.time += 60
        self.assertEqual(self.status(TOKENS["valid"]), "unavailable")
        self.time += 60
        self.assertEqual(self.status(TOKENS["valid"]), "user")

    def test_rotation_and_withdrawal(self):
        self.sets = [FX["jwks"], FX["jwks_rotated"], {"keys": [k for k in FX["jwks_rotated"]["keys"] if k not in FX["jwks"]["keys"]]}]
        self.assertEqual(self.status(TOKENS["valid"]), "user")
        self.assertEqual(self.status(TOKENS["rotated"]), "invalid")  # at most one fetch a minute
        self.time += 60
        self.assertEqual(self.status(TOKENS["rotated"]), "user")
        self.time += 600  # a withdrawn key stops working once the keys are refetched
        self.assertNotEqual(self.status(TOKENS["valid"]), "user")
        self.assertEqual(self.fetches, 3)

    def test_unknown_key_and_failed_refresh_keep_keys(self):
        self.sets = [FX["jwks"], OSError("down")]
        self.assertEqual(self.status(TOKENS["valid"]), "user")
        self.time += 60
        self.assertEqual(self.status(TOKENS["unknown_key"]), "invalid")
        self.assertEqual(self.status(TOKENS["valid"]), "user")

    def test_threads_share_one_fetch(self):
        results = []
        threads = [threading.Thread(target=lambda: results.append(self.status(TOKENS["valid"]))) for _ in range(16)]
        [t.start() for t in threads]
        [t.join() for t in threads]
        self.assertEqual((results, self.fetches), (["user"] * 16, 1))


class Middleware(Case):
    def wsgi(self, headers):
        seen = {}
        environ = {"HTTP_" + k.upper().replace("-", "_"): v for k, v in headers.items()}
        app = WSGIMiddleware(lambda env, start: [start("200 OK", []), env["app2it.user"].id.encode()][1:], self.auth)
        body = b"".join(app(environ, lambda status, headers: seen.update(status=status)))
        return seen["status"], body

    def asgi(self, headers, kind="http"):
        sent = []

        async def app(scope, receive, send):
            sent.append(scope.get("state", {}).get("app2it_user"))

        async def send(message):
            sent.append(message)

        scope = {"type": kind, "headers": [(k.lower().encode(), v.encode()) for k, v in headers.items()]}
        asyncio.run(ASGIMiddleware(app, self.auth)(scope, None, send))
        return sent

    def test_wsgi(self):
        self.assertEqual(self.wsgi(request(TOKENS["valid"])), ("200 OK", b"usr_ada"))
        self.assertEqual(self.wsgi({}), ("401 Unauthorized", b'{"error": "app2it_auth_required"}\n'))

    def test_asgi(self):
        self.assertEqual(self.asgi(request(TOKENS["valid"]))[0].id, "usr_ada")
        self.assertEqual(self.asgi({})[0]["status"], 401)
        self.assertEqual(self.asgi({}, "websocket")[0]["type"], "websocket.close")
        self.assertEqual(self.asgi({}, "lifespan"), [None])

    def test_unavailable(self):
        self.sets = [OSError("down")]
        self.assertEqual(self.asgi(request(TOKENS["valid"]))[0]["status"], 503)
        self.assertEqual(self.wsgi(request(TOKENS["valid"]))[0], "503 Service Unavailable")


if __name__ == "__main__":
    unittest.main()
