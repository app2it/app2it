"""installer-policy.py --validate fails on blocking Access Analyzer findings, with a stub aws CLI."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
EXAMPLE = ROOT / "docs/operators/examples/installer.json"


def run_validate(finding_type):
    with tempfile.TemporaryDirectory() as tmp:
        response = {"findings": [{"findingType": finding_type, "issueCode": "FIXTURE_CODE"}] if finding_type else []}
        stub = Path(tmp) / "aws"
        stub.write_text(f"#!/bin/sh\ncat <<'JSON'\n{json.dumps(response)}\nJSON\n")
        stub.chmod(0o755)
        env = dict(os.environ, PATH=f"{tmp}{os.pathsep}{os.environ['PATH']}")
        return subprocess.run([sys.executable, str(ROOT / "scripts/installer-policy.py"), "--config", str(EXAMPLE), "--validate"],
                              capture_output=True, text=True, env=env)


class Findings(unittest.TestCase):
    def test_blocking_findings_fail(self):
        for finding_type in ("ERROR", "SECURITY_WARNING"):
            with self.subTest(finding_type=finding_type):
                result = run_validate(finding_type)
                self.assertEqual(result.returncode, 1, result.stderr)
                self.assertIn("FIXTURE_CODE", result.stderr)

    def test_other_findings_are_reported_only(self):
        for finding_type in (None, "WARNING", "SUGGESTION"):
            with self.subTest(finding_type=finding_type):
                result = run_validate(finding_type)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn("findings", json.loads(result.stdout))


if __name__ == "__main__":
    unittest.main()
