"""Offline KMS key and named-secret policy guardrails checked against an AWS authorization snapshot."""
import importlib.util
import json
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("installer_secrets", ROOT / "scripts/installer-secrets-policy.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
GLOBAL_KEYS = {"aws:RequestedRegion", "aws:RequestTag/${TagKey}", "aws:TagKeys"}


def generate(**overrides):
    args = dict(account="123456789012", region="us-east-1", prefix="appit", environment="prod", component="keys-secrets")
    args.update(overrides)
    return module.generate(**args)


def by_sid(**overrides):
    return {s["Sid"]: s for s in generate(**overrides)["Statement"]}


class SecretsPermissions(unittest.TestCase):
    def test_supported_resource_condition_pairs(self):
        snapshot = json.loads((ROOT / "scripts/testdata/secrets-authorization.json").read_text())
        for statement in generate()["Statement"]:
            for action in statement["Action"]:
                resources = snapshot["actions"][action]
                for arn in statement["Resource"]:
                    if arn == "*":
                        # Only actions AWS defines without a resource type.
                        self.assertFalse(resources, action)
                        supported = set(snapshot["actionConditions"][action]) | GLOBAL_KEYS
                    else:
                        kind = {"secretsmanager": "Secret"}.get(arn.split(":")[2]) or arn.split(":", 5)[5].split("/")[0]
                        self.assertIn(kind, resources, (action, arn))
                        supported = set(resources[kind] + snapshot["actionConditions"][action]) | GLOBAL_KEYS
                    for condition in statement["Condition"].values():
                        for key in condition:
                            canonical = re.sub(r"^(aws:(?:Request|Resource)Tag)/.*$", r"\1/${TagKey}", key)
                            self.assertIn(canonical, supported, (action, arn, key))

    def test_resources_match_terraform(self):
        terraform = "".join((ROOT / f"infra/aws/{f}").read_text() for f in ("database.tf", "kms.tf", "hosting.tf", "logging.tf"))
        for alias in module.ALIASES:
            self.assertIn(f'name          = "alias/${{local.name}}-{alias}"', terraform)
        for secret in module.SECRETS:
            self.assertIn(f'name  = "${{local.name}}-{secret}"', terraform)
        for resource in ('resource "aws_kms_key" "secrets"', 'resource "aws_kms_key" "data"',
                         'resource "aws_secretsmanager_secret" "control_plane_config"',
                         'resource "aws_secretsmanager_secret" "log_ingest"'):
            body = terraform.split(resource, 1)[1].split("\nresource ", 1)[0]
            self.assertRegex(body, r"\n  tags\s+= local\.installation_tags\n", resource)
            self.assertNotIn("bypass_policy_lockout_safety_check", body)
            self.assertNotIn("multi_region", body)
            self.assertNotIn("replica", body)

    def test_creation_requires_tags_and_key_shape(self):
        statements = by_sid()
        create = statements["CreateOwnedKey"]
        self.assertEqual(create["Resource"], ["*"])
        self.assertEqual(create["Condition"]["StringEquals"]["aws:RequestTag/appit:installation"], "appit-prod")
        self.assertEqual(create["Condition"]["StringEquals"]["kms:KeyOrigin"], "AWS_KMS")
        self.assertEqual(create["Condition"]["Bool"], {"kms:MultiRegion": "false", "kms:BypassPolicyLockoutSafetyCheck": "false"})
        self.assertEqual(statements["TagNewKeys"]["Condition"]["StringEquals"]["aws:RequestTag/appit:installation"], "appit-prod")
        secret = statements["CreateNamedSecrets"]
        self.assertEqual(secret["Resource"], [
            "arn:aws:secretsmanager:us-east-1:123456789012:secret:appit-prod-host-config-??????",
            "arn:aws:secretsmanager:us-east-1:123456789012:secret:appit-prod-log-ingest-??????"])
        self.assertEqual(secret["Condition"]["Null"], {"secretsmanager:AddReplicaRegions": "true"})
        # Alias resources have no tags; their key side is checked separately.
        self.assertNotIn("aws:ResourceTag/appit:installation", statements["ManageInstallationAliases"]["Condition"]["StringEquals"])
        self.assertEqual(statements["ManageOwnedKeys"]["Condition"]["StringEquals"]["aws:ResourceTag/appit:installation"], "appit-prod")

    def test_no_destruction_policy_or_plaintext_access(self):
        actions = {a for s in generate()["Statement"] if s["Effect"] == "Allow" for a in s["Action"]}
        for forbidden in ("kms:PutKeyPolicy", "kms:ScheduleKeyDeletion", "kms:DisableKey", "kms:DisableKeyRotation",
                          "kms:CreateGrant", "kms:Decrypt", "kms:Encrypt", "kms:GenerateDataKey", "kms:ImportKeyMaterial",
                          "secretsmanager:DeleteSecret", "secretsmanager:PutResourcePolicy",
                          "secretsmanager:DeleteResourcePolicy", "secretsmanager:GetSecretValue",
                          "secretsmanager:PutSecretValue", "secretsmanager:ReplicateSecretToRegions"):
            self.assertNotIn(forbidden, actions)
        self.assertFalse([a for a in actions if "*" in a])
        denies = {s["Sid"] for s in generate()["Statement"] if s["Effect"] == "Deny"}
        self.assertEqual(denies, {"PreventKeyOwnershipReplacement", "PreventKeyOwnershipRemoval",
                                  "PreventSecretOwnershipReplacement", "PreventSecretOwnershipRemoval"})

    def test_scope_size_and_invalid_parameters(self):
        sids = [s["Sid"] for s in generate()["Statement"]]
        self.assertEqual(len(sids), len(set(sids)))
        for statement in generate()["Statement"]:
            self.assertEqual(statement["Condition"]["StringEquals"]["aws:RequestedRegion"], "us-east-1")
            for arn in statement["Resource"]:
                self.assertTrue(arn == "*" or ":us-east-1:123456789012:" in arn, arn)
        self.assertLessEqual(len(json.dumps(generate(prefix="abcdefghijklmnopqr"), separators=(",", ":"))), 6144)
        for case in [dict(account="*"), dict(region="cn-north-1"), dict(prefix="appit*"), dict(environment="prod/x"),
                     dict(component="kms-keys")]:
            with self.subTest(case=case), self.assertRaises(ValueError):
                generate(**case)
