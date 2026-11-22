"""Offline security regression checks; run with python3 -m unittest discover -s scripts."""
import importlib.util
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("state_policy", ROOT / "scripts/state-policy.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class StatePermissions(unittest.TestCase):
    def test_scope(self):
        statements = module.policy("customer-state", "app2it", "prod")["Statement"]
        grants = {(action, statement["Resource"]) for statement in statements
                  for action in ([statement["Action"]] if isinstance(statement["Action"], str)
                                 else statement["Action"])}
        state = "arn:aws:s3:::customer-state/app2it/prod/terraform.tfstate"
        self.assertIn(("s3:DeleteObject", state + ".tflock"), grants)
        self.assertNotIn(("s3:DeleteObject", state), grants)
        self.assertTrue(all("*" not in action + resource for action, resource in grants))
        self.assertEqual(len(grants), 6)

    def test_cli_defaults_to_the_app2it_prefix(self):
        out = subprocess.run(["python3", str(ROOT / "scripts/state-policy.py"), "--bucket", "customer-state",
                              "--environment", "prod"], capture_output=True, text=True, check=True).stdout
        self.assertIn("app2it/prod/terraform.tfstate", out)
        self.assertNotIn("appit/", out)

    def test_reject_wildcards_and_injection(self):
        for bucket, prefix, env in [("*", "app2it", "prod"), ("customer-state", "*", "prod"),
                                    ("customer-state", "app2it", 'prod"\nkey="other')]:
            with self.assertRaises(ValueError):
                module.policy(bucket, prefix, env)

    def test_kms(self):
        arn = "arn:aws:kms:us-east-1:123456789012:key/abc-123"
        statement = module.policy("customer-state", "app2it", "prod", arn)["Statement"][-1]
        self.assertEqual(statement["Resource"], arn)
        self.assertEqual(statement["Condition"]["StringEquals"]["kms:ViaService"], "s3.us-east-1.amazonaws.com")
        with self.assertRaises(ValueError):
            module.policy("customer-state", "app2it", "prod", "arn:aws:kms:*:123456789012:key/*")

    def test_existing_bucket_never_calls_aws_and_refuses_backend_change(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "scripts").mkdir()
            (root / "infra/aws").mkdir(parents=True)
            script = root / "scripts/bootstrap-state.sh"
            shutil.copy(ROOT / "scripts/bootstrap-state.sh", script)
            fake = root / "scripts/aws"
            fake.write_text('#!/bin/sh\necho "AWS MUST NOT RUN" >&2\nexit 99\n')
            fake.chmod(0o755)
            import os
            env = dict(os.environ, PATH=str(fake.parent) + ":" + os.environ["PATH"])
            command = ["sh", str(script), "--region", "us-east-1", "--environment", "prod",
                       "--existing-bucket", "--bucket", "customer-state"]
            first = subprocess.run(command, env=env, capture_output=True, text=True)
            self.assertEqual(first.returncode, 0, first.stderr)
            backend = root / "infra/aws/prod.tfbackend"
            original = backend.read_text()
            self.assertIn('key          = "app2it/prod/terraform.tfstate"', original)
            self.assertEqual(subprocess.run(command, env=env, capture_output=True).returncode, 0)
            command[-1] = "other-state"
            self.assertNotEqual(subprocess.run(command, env=env, capture_output=True).returncode, 0)
            self.assertEqual(backend.read_text(), original)
