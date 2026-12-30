"""scripts/idle.sh against a fake aws command, for both kinds of database."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
# States live in files, so a stop or start is visible to the next call.
FAKE = r'''#!/bin/bash
echo "$*" >> "$FAKE_DIR/calls"
case "$1 $2" in
"ec2 describe-instances")
  if [[ $* == *State.Name* ]]; then cat "$FAKE_DIR/host"; else echo i-1; fi ;;
"ec2 stop-instances") echo stopped > "$FAKE_DIR/host" ;;
"ec2 start-instances") echo running > "$FAKE_DIR/host" ;;
"ec2 wait") ;;
"rds describe-db-instances")
  if [[ -n ${FAKE_ERROR:-} ]]; then echo "An error occurred (AccessDenied)" >&2; exit 254; fi
  if [[ $FAKE_KIND != postgres ]]; then echo "An error occurred (DBInstanceNotFound)" >&2; exit 254; fi
  cat "$FAKE_DIR/db" ;;
"rds describe-db-clusters") [[ $FAKE_KIND == aurora ]] || exit 254; cat "$FAKE_DIR/db" ;;
"rds stop-db-instance"|"rds stop-db-cluster") echo stopped > "$FAKE_DIR/db" ;;
"rds start-db-instance"|"rds start-db-cluster") echo available > "$FAKE_DIR/db" ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
'''


class Idle(unittest.TestCase):
    def run_script(self, kind, action, host, db, **env):
        with tempfile.TemporaryDirectory() as tmp:
            tmp = Path(tmp)
            (tmp / "aws").write_text(FAKE)
            (tmp / "aws").chmod(0o755)
            (tmp / "host").write_text(host + "\n")
            (tmp / "db").write_text(db + "\n")
            result = subprocess.run(["bash", str(ROOT / "scripts/idle.sh"), action], capture_output=True, text=True, timeout=30,
                                    env=dict(os.environ, PATH=f"{tmp}:{os.environ['PATH']}", FAKE_DIR=str(tmp), FAKE_KIND=kind,
                                             APP2IT_ENV="test", **env))
            return result, (tmp / "calls").read_text()

    def test_stop_and_start_each_kind(self):
        for kind, name, noun in (("aurora", "app2it-test-aurora", "db-cluster"), ("postgres", "app2it-test-postgres", "db-instance")):
            for action, host, db, after in (("stop", "running", "available", "stopped"), ("start", "stopped", "stopped", "available")):
                with self.subTest(kind=kind, action=action):
                    result, calls = self.run_script(kind, action, host, db)
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertIn(f"rds {action}-{noun} --{noun}-identifier {name}", calls)
                    self.assertIn(f"database {name}: {after}", result.stdout)

    def test_other_errors_are_not_taken_for_aurora(self):
        result, calls = self.run_script("aurora", "stop", "running", "available", FAKE_ERROR="1")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("AccessDenied", result.stderr)
        self.assertNotIn("stop-", calls)


if __name__ == "__main__":
    unittest.main()
