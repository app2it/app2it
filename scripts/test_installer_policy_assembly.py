"""Offline checks that packing the installer components preserves their meaning and fits AWS limits."""
import copy
import hashlib
import importlib.util
import json
import subprocess
import sys
from pathlib import Path
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("installer_policy", ROOT / "scripts/installer-policy.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
EXAMPLE = json.loads((ROOT / "docs/operators/examples/installer.json").read_text())
LONGEST = dict(EXAMPLE, name_prefix="abcdefghijklmnopqr", data_kms_key_alias="alias/abcdefghijklmnopqr-prod-data", app_domain="platform.subdomain.example-company.com",
               cache_policy_id="00000000-0000-0000-0000-000000000000",
               origin_request_policy_id="00000000-0000-0000-0000-000000000001",
               state_kms_key_arn="arn:aws:kms:us-east-1:123456789012:key/00000000-0000-0000-0000-000000000003")

CONTAINERS = dict(EXAMPLE, codebuild_builds=False)


def all_statements(policies):
    return [s for document in policies.values() for s in document["Statement"]]


class PolicyAssembly(unittest.TestCase):
    def test_manifest_records_hashes_and_inputs(self):
        with tempfile.TemporaryDirectory() as tmp:
            cfg = Path(tmp) / "c.json"
            cfg.write_text(json.dumps(EXAMPLE))
            out = Path(tmp) / "out"
            subprocess.run([sys.executable, str(ROOT / "scripts/installer-policy.py"), "--config", str(cfg),
                            "--out-dir", str(out)], check=True, capture_output=True)
            manifest = json.loads((out / "manifest.json").read_text())
            for name, meta in manifest["policies"].items():
                data = (out / f"{name}.json").read_bytes()
                self.assertEqual(meta["sha256"], hashlib.sha256(data).hexdigest(), name)
            for key in ("installer_role_arn", "platform_boundary_arn", "project_boundary_arn", "app_domain", "hosted_zone_id"):
                self.assertEqual(manifest["inputs"][key], EXAMPLE[key])
            self.assertEqual(manifest["inputs"]["data_kms_key_alias"], EXAMPLE["data_kms_key_alias"])

    def test_alias_config_assembles(self):
        self.assertIn("data_kms_key_alias", EXAMPLE)
        self.assertNotIn("data_kms_key_arn", EXAMPLE)
        _, docs = module.components(EXAMPLE)
        self.assertIn("kms:ResourceAliases", json.dumps(docs))

    def test_packing_preserves_every_permission_and_deny(self):
        for config in (EXAMPLE, LONGEST, CONTAINERS):
            with self.subTest(prefix=config["name_prefix"]):
                _, docs = module.components(config)
                original = [s for doc in docs.values() for s in doc["Statement"]]
                policies, _ = module.assemble(config)
                packed = all_statements(policies)
                self.assertEqual(module.atoms(packed), module.atoms(original))
                self.assertEqual(sum(s["Effect"] == "Deny" for s in packed) > 0, True)
                self.assertEqual({a for a in module.atoms(original) if a[0] == "Deny"},
                                 {a for a in module.atoms(packed) if a[0] == "Deny"})

    def test_sizes_and_attachment_limits(self):
        for config in (EXAMPLE, LONGEST, CONTAINERS, dict(LONGEST, database_engine="postgres"), dict(LONGEST, api_entry="cloudfront"),
                       dict(LONGEST, database_engine="postgres", api_entry="cloudfront"), dict(LONGEST, codebuild_builds=False)):
            policies, manifest = module.assemble(config)
            managed = [n for n in policies if n.startswith("managed-")]
            self.assertLessEqual(len(managed), config["max_managed_policies"])
            for name, document in policies.items():
                limit = module.MANAGED_LIMIT if name.startswith("managed-") else module.INLINE_LIMIT
                self.assertLessEqual(len(json.dumps(document, separators=(",", ":"))), limit, name)
                self.assertEqual(manifest["policies"][name]["statements"], len(document["Statement"]))
                self.assertNotIn("Sources", json.dumps(document))
        self.assertNotIn("inline-01", module.assemble(CONTAINERS)[0])
        self.assertIn("inline-01", module.assemble(LONGEST)[0])
        with self.assertRaisesRegex(RuntimeError, "managed-policy quota"):
            module.assemble(dict(LONGEST, use_inline_policy=False))
        self.assertNotIn("inline-01", module.assemble(dict(LONGEST, max_managed_policies=20))[0])

    def test_manifest_traces_every_component(self):
        policies, manifest = module.assemble(EXAMPLE)
        sources = {source.split(":")[0] for p in manifest["policies"].values() for group in p["sources"] for source in group}
        self.assertEqual(sources, set(manifest["components"]))
        self.assertEqual(len(manifest["components"]), 25)
        self.assertEqual(len(module.assemble(CONTAINERS)[1]["components"]), 22)
        without_compute = {k: v for k, v in EXAMPLE.items() if k != "compute_profiles"}
        self.assertNotIn("compute-launch", module.assemble(without_compute)[1]["components"])

    def test_merge_only_joins_identical_effect_and_condition(self):
        statements = [
            {"Effect": "Allow", "Action": "s3:GetObject", "Resource": "arn:aws:s3:::a/*", "Sources": ["x"]},
            {"Effect": "Allow", "Action": "s3:PutObject", "Resource": "arn:aws:s3:::a/*", "Sources": ["y"]},
            {"Effect": "Deny", "Action": "s3:PutObject", "Resource": "arn:aws:s3:::a/*", "Sources": ["z"]},
            {"Effect": "Allow", "Action": "s3:GetObject", "Resource": "arn:aws:s3:::b/*",
             "Condition": {"Bool": {"aws:SecureTransport": "true"}}, "Sources": ["w"]},
        ]
        merged = module.merge(statements)
        self.assertEqual(len(merged), 3)
        strip = [{k: v for k, v in s.items() if k != "Sources"} for s in merged]
        self.assertEqual(module.atoms(strip), module.atoms(statements))

    def test_strict_config(self):
        for patch in ({"unexpected": "x"}, {"schema_version": 2}, {"account_id": "*"}, {"app_domain": ""},
                      {"max_managed_policies": 21}, {"max_managed_policies": True}, {"use_inline_policy": "yes"}, {"database_engine": "mysql"}, {"api_entry": "both"}):
            config = dict(copy.deepcopy(EXAMPLE), **patch)
            with self.subTest(patch=patch), self.assertRaises(ValueError):
                module.validate(config)
        for patch in ({"app_domain": "Apps.Example.com"}, {"app_domain": "apps.example.com."},
                      {"hosted_zone_id": "/hostedzone/Z0123456789ABCDEFGHIJ"}, {"hosted_zone_id": "not-a-zone"}):
            config = dict(copy.deepcopy(EXAMPLE), **patch)
            with self.subTest(patch=patch), self.assertRaises(ValueError):
                module.assemble(config)
        missing = {k: v for k, v in EXAMPLE.items() if k != "hosted_zone_id"}
        with self.assertRaises(ValueError):
            module.validate(missing)
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "duplicate.json"
            path.write_text('{"schema_version": 1, "schema_version": 1}')
            with self.assertRaises(ValueError):
                module.read_config(path)
