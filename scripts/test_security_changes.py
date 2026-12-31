"""scripts/security-changes.py on made-up audit logs; run with python3 -m unittest discover -s scripts."""
import importlib.util
import io
import json
import re
import shlex
import sys
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from unittest import mock

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("security_changes", HERE / "security-changes.py")
sc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sc)

SINCE, UNTIL = "2026-12-30T10:00:00Z", "2026-12-30T12:00:00Z"


def log(*entries, first=10, start=0):
    """Events a second apart from 10:00, chained as app2it chains them."""
    out = []
    for i, (action, target, detail) in enumerate(entries):
        n = start + i
        out.append({"seq": first + i, "id": f"aud_{first + i}_{n}", "time": f"2026-12-30T10:{n // 60:02}:{n % 60:02}.123456Z",
                    "actor_id": "usr_admin", "source": "192.0.2.1", "action": action, "target_type": "x", "target_id": target,
                    "detail": detail, "prev_hash": f"h{first + i - 1}", "hash": f"h{first + i}"})
    return out


def run(events, *args):
    with tempfile.TemporaryDirectory() as tmp:
        path = Path(tmp) / "audit.jsonl"
        path.write_text("".join(json.dumps(e) + "\n" for e in events))
        argv = ["security-changes.py", "--since", SINCE, "--until", UNTIL, "--file", str(path), *args]
        out = io.StringIO()
        with mock.patch.object(sys, "argv", argv), redirect_stdout(out):
            code = sc.main()
    return code, out.getvalue()


def split(*entries):
    events = sc.in_window([sc.Event(e) for e in log(*entries)], sc.when(SINCE), sc.when(UNTIL))
    return tuple([todo for _, todo in part] for part in sc.changes(events))


class SecurityChangesTest(unittest.TestCase):
    def test_every_audit_action_is_considered(self):
        actions = set()
        for path in (HERE.parent / "pkg/models").glob("*.go"):
            actions |= set(re.findall(r'^\s*Audit\w+\s*=\s*"([^"]+)"', path.read_text(), re.M))
        self.assertGreater(len(actions), 60)
        self.assertEqual(actions - set(sc.RULES) - sc.IGNORED, {"app.sealkey.rotate"})  # never recorded yet
        self.assertEqual((set(sc.RULES) | sc.IGNORED) - actions, set())
        self.assertFalse(set(sc.RULES) & sc.IGNORED)

    def test_a_disabled_app_is_disabled_again(self):
        now, also = split(
            ("project.maintenance.on", "prj_1", {"slug": "shop", "reason": "Prices"}),
            ("project.disable", "prj_1", {"slug": "shop", "reason": "leaks data"}),
            ("project.disable", "prj_2", {"slug": "wiki", "reason": "review"}),
            ("project.enable", "prj_2", {"slug": "wiki"}))
        self.assertEqual(now, ["app2it disable --reason 'leaks data' --project shop"])
        self.assertEqual(also, ["app2it enable --project wiki"])

    def test_removed_access_is_repeated(self):
        now, also = split(
            ("token.revoke", "tok_1", None),
            ("user.disable", "usr_1", {}),
            ("user.delete", "usr_2", {"reason": "left; the company"}),
            ("user.erase", "usr_2", None),
            ("org.member.remove", "org_1", {"org": "pay", "user": "usr_3"}),
            ("team.member.remove", "team_1", {"org": "pay", "team": "core", "user": "usr_3"}),
            ("access.revoke", "prj_1", {"slug": "shop", "team": "core", "role": ""}),
            ("app.protect", "prj_1", {"slug": "shop"}),
            ("app.grant.remove", "prj_1", {"slug": "shop", "subject_type": "user", "subject_id": "usr_3", "role": "user"}),
            ("project.public_revoke", "prj_1", {"slug": "shop", "reason": ""}),
            ("env.set", "prj_1", {"slug": "shop", "keys": "API_KEY", "secret_keys": "API_KEY"}),
            ("deploy.request", "prj_1", {"slug": "shop"}))
        self.assertEqual(also, [])
        self.assertEqual(now[:10], [
            "app2it admin tokens revoke tok_1",
            "app2it admin disable usr_1",
            "app2it admin delete usr_2 --reason 'left; the company'",
            "app2it admin erase usr_2 --confirm EMAIL  # EMAIL: see app2it admin users --all",
            "app2it org remove pay usr_3",
            "app2it team remove pay core usr_3",
            "app2it access revoke core --project shop",
            "app2it protect on --project shop",
            "app2it protect revoke --user usr_3 --role user --project shop",
            "app2it admin allow-public shop --revoke"])
        self.assertIn("API_KEY", now[10])
        self.assertEqual(len(now), 11)

    def test_only_the_last_change_counts(self):
        now, also = split(
            ("user.disable", "usr_1", {}), ("user.enable", "usr_1", {}),
            ("access.grant", "prj_1", {"slug": "shop", "team": "core", "role": "maintainer"}),
            ("access.grant", "prj_1", {"slug": "shop", "team": "core", "role": "viewer"}),
            ("app.unprotect", "prj_2", {"slug": "wiki"}), ("app.protect", "prj_2", {"slug": "wiki"}))
        # The role before the restore may have been higher than viewer.
        self.assertEqual(now, ["app2it access grant core viewer --project shop", "app2it protect on --project wiki"])
        self.assertEqual(also, ["app2it admin enable usr_1"])

    def test_what_was_created_since_is_gone(self):
        now, also = split(
            ("token.create", "tok_1", {"name": "ci"}), ("token.revoke", "tok_1", None),
            ("user.create", "usr_1", {"admin": "false"}), ("user.disable", "usr_1", {}),
            ("user.create", "usr_2", {"admin": "false"}), ("user.delete", "usr_2", {"reason": "test"}),
            ("team.member.add", "team_1", {"org": "pay", "team": "core", "user": "usr_1"}),
            ("user.create", "usr_3", {"admin": "true"}))
        self.assertEqual(now, [])
        self.assertEqual(len(also), 3)  # usr_1, their team and usr_3
        self.assertIn("app2it team add pay core usr_1", also)
        self.assertIn("ADMINISTRATOR", also[-1])

    def test_a_deleted_user_needs_only_the_deletion(self):
        now, also = split(
            ("team.member.remove", "team_1", {"org": "pay", "team": "core", "user": "usr_1"}),
            ("user.tokens.reset", "usr_1", {}), ("user.delete", "usr_1", {"reason": "left"}),
            ("team.member.remove", "team_2", {"org": "pay", "team": "old", "user": "usr_2"}),
            ("team.delete", "team_2", {"org": "pay", "team": "old"}))
        self.assertEqual(now, ["app2it admin delete usr_1 --reason left", "app2it team delete pay old"])
        self.assertEqual(also, [])

    def test_unknown_actions_are_shown(self):
        self.assertEqual(split(("vault.opened", "x", {})), ([sc.OTHER], []))

    def test_only_emergency_key_rotation_matters(self):
        self.assertEqual(split(("app.key.rotate", "key_1", {"emergency": "false"})), ([], []))
        self.assertEqual(len(split(("app.key.rotate", "key_1", {"emergency": "true"}))[0]), 1)

    def test_protection_of_a_new_project_is_not_forgotten(self):
        now, also = split(
            ("project.create", "prj_1", {"slug": "shop"}), ("app.protect", "prj_1", {"slug": "shop"}),
            ("access.grant", "prj_1", {"slug": "shop", "team": "core", "role": "viewer"}),
            ("access.revoke", "prj_1", {"slug": "shop", "team": "old", "role": ""}),
            ("project.create", "prj_2", {"slug": "gone"}), ("app.protect", "prj_2", {"slug": "gone"}),
            ("project.delete", "prj_2", {"slug": "gone", "reason": "test"}))
        self.assertEqual(now, [])
        self.assertEqual(also[1:], ["app2it protect on --project shop", "app2it access grant core viewer --project shop"])
        self.assertIn("create the project shop", also[0])

    def test_names_cannot_inject_commands_or_escape_codes(self):
        evil = "x; rm -rf ~ $(id) `id` '\"\n\x1b[2J"
        now, _ = split(("user.delete", "usr_1", {"reason": evil}), ("access.revoke", "prj_1", {"slug": evil, "team": evil}),
                       ("group.delete", "grp_1", {"name": evil}))
        for todo in now:
            self.assertNotIn("\n", todo)
            self.assertNotIn("\x1b", todo)
        self.assertEqual(shlex.split(now[0]), ["app2it", "admin", "delete", "usr_1", "--reason", sc.clean(evil)])
        self.assertEqual(len(shlex.split(now[1])), 6)

    def test_window_and_repeated_exports(self):
        events = log(("user.disable", "usr_1", {}), ("user.disable", "usr_2", {}))
        early = dict(log(("user.disable", "usr_0", {}), first=9)[0], time="2026-12-30T09:59:59.999999999Z")
        code, out = run([early, events[0], events[1], events[0]])
        self.assertEqual(code, 0, out)
        self.assertIn("2 events, number 10 to 11", out)
        self.assertNotIn("usr_0", out)

    def test_missing_events_are_reported(self):
        events = log(*[("user.disable", f"usr_{i}", {}) for i in range(4)])
        code, out = run([events[0], events[3]])
        self.assertEqual(code, 1)
        self.assertIn("events 11 to 12 are missing", out)
        self.assertIn("app2it admin disable usr_3", out)  # what was found is still shown
        changed = [dict(e) for e in events]
        changed[2]["prev_hash"] = "other"
        code, out = run(changed)
        self.assertEqual(code, 1)
        self.assertIn("event 12 doesn't follow event 11", out)

    def test_numbers_used_again_after_the_restore(self):
        before = log(*[("user.disable", f"usr_{i}", {}) for i in range(3)])
        after = log(("user.enable", "usr_0", {}), ("user.signin", "usr_9", {}), start=3600 - 60)
        code, out = run(before + after)
        self.assertEqual(code, 1)
        self.assertIn("used twice", out)
        code, out = run(before + after, "--until", "2026-12-30T10:30:00Z")
        self.assertEqual(code, 0, out)
        self.assertIn("app2it admin disable usr_0", out)

    def test_refusals(self):
        with self.assertRaisesRegex(SystemExit, "no events in that time"):
            run([])
        with self.assertRaisesRegex(SystemExit, "time zone"):
            run(log(("user.disable", "usr_1", {})), "--since", "2026-12-30T10:00:00")
        with self.assertRaisesRegex(SystemExit, "before --until"):
            run(log(("user.disable", "usr_1", {})), "--since", "2027-01-01T00:00:00Z")
        with self.assertRaisesRegex(SystemExit, "isn't an audit event"):
            run([{"message": "hello"}])

    def test_reads_cloudwatch(self):
        calls = []

        def fake(cmd, **kw):
            calls.append(cmd)
            out = json.dumps({"events": [{"message": json.dumps(e)} for e in log(("token.revoke", "tok_1", None))]})
            return mock.Mock(returncode=0, stdout=out, stderr="")

        with mock.patch.dict(sc.os.environ, {"APP2IT_ENV": "prod", "AWS_REGION": "eu-west-1", "APP2IT_STATE_PREFIX": ""}), \
                mock.patch.object(sc.subprocess, "run", fake), redirect_stdout(io.StringIO()) as out, \
                mock.patch.object(sys, "argv", ["x", "--since", SINCE, "--until", UNTIL]):
            self.assertEqual(sc.main(), 0)
        self.assertIn("app2it admin tokens revoke tok_1", out.getvalue())
        self.assertEqual(calls[0][0], "bash")  # the account is checked first
        self.assertEqual(calls[1][:5], ["aws", "logs", "filter-log-events", "--log-group-name", "/app2it-prod/audit"])
        self.assertIn("eu-west-1", calls[1])


if __name__ == "__main__":
    unittest.main()
