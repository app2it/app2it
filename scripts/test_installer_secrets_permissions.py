"""Offline KMS key and named-secret policy guardrails checked against an AWS authorization snapshot."""
import importlib.util
import json
from pathlib import Path
import re
import subprocess
import sys
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("installer_secrets", ROOT / "scripts/installer-secrets-policy.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
GLOBAL_KEYS = {"aws:RequestedRegion", "aws:RequestTag/${TagKey}", "aws:TagKeys"}
sys.path.insert(0, str(ROOT / "scripts"))
import policy_eval  # noqa: E402


def generate(**overrides):
    args = dict(account="123456789012", region="us-east-1", prefix="app2it", environment="prod", component="keys-secrets")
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
        self.assertEqual(create["Condition"]["StringEquals"]["aws:RequestTag/app2it:installation"], "app2it-prod")
        self.assertEqual(create["Condition"]["StringEquals"]["kms:KeyOrigin"], "AWS_KMS")
        self.assertEqual(create["Condition"]["Bool"], {"kms:MultiRegion": "false", "kms:BypassPolicyLockoutSafetyCheck": "false"})
        self.assertEqual(statements["TagNewKeys"]["Condition"]["StringEquals"]["aws:RequestTag/app2it:installation"], "app2it-prod")
        secret = statements["CreateNamedSecrets"]
        self.assertEqual(secret["Resource"], [
            "arn:aws:secretsmanager:us-east-1:123456789012:secret:app2it-prod-host-config-??????",
            "arn:aws:secretsmanager:us-east-1:123456789012:secret:app2it-prod-log-ingest-??????"])
        self.assertEqual(secret["Condition"]["Null"], {"secretsmanager:AddReplicaRegions": "true"})
        # Alias resources have no tags; their key side is checked separately.
        self.assertNotIn("aws:ResourceTag/app2it:installation", statements["ManageInstallationAliases"]["Condition"]["StringEquals"])
        self.assertEqual(statements["ManageOwnedKeys"]["Condition"]["StringEquals"]["aws:ResourceTag/app2it:installation"], "app2it-prod")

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
                                  "PreventKeyOwnershipAdoption", "PreventKeyOwnershipTakeover",
                                  "PreventSecretOwnershipReplacement", "PreventSecretOwnershipRemoval"})

    def test_owner_tag_only_at_key_creation(self):
        # The owner tag may be set while creating a key (AWS puts the new key's tags in
        # aws:ResourceTag for requests that create a resource with tags), never added to an
        # existing key that lacks it, and never changed on another installation's key.
        statements = by_sid()
        adoption = statements["PreventKeyOwnershipAdoption"]
        self.assertEqual(adoption["Action"], ["kms:TagResource"])
        self.assertEqual(adoption["Resource"], ["arn:aws:kms:us-east-1:123456789012:key/*"])
        self.assertEqual(adoption["Condition"]["Null"], {"aws:RequestTag/app2it:installation": "false",
                                                         "aws:ResourceTag/app2it:installation": "true"})
        takeover = statements["PreventKeyOwnershipTakeover"]
        self.assertEqual(takeover["Action"], ["kms:TagResource", "kms:UntagResource"])
        self.assertEqual(takeover["Condition"]["Null"], {"aws:ResourceTag/app2it:installation": "false"})
        self.assertEqual(takeover["Condition"]["StringNotEquals"], {"aws:ResourceTag/app2it:installation": "app2it-prod"})
        doc = [generate()]
        key = "arn:aws:kms:us-east-1:123456789012:key/22222222-2222-2222-2222-222222222222"
        region = {"aws:RequestedRegion": "us-east-1"}
        mine = {"aws:RequestTag/app2it:installation": "app2it-prod"}
        at_create = dict(region, **mine, **{"aws:ResourceTag/app2it:installation": "app2it-prod"})
        for label, context, expected in [
            ("tag at create", at_create, "allowed"),
            ("adopt untagged key", dict(region, **mine), "explicitDeny"),
            ("adopt key with other tags only", dict(region, **mine, **{"aws:ResourceTag/Name": "x"}), "explicitDeny"),
            ("take another installation's key", dict(region, **mine, **{"aws:ResourceTag/app2it:installation": "other"}),
             "explicitDeny"),
            ("untag another installation's key", dict(region, **{"aws:ResourceTag/app2it:installation": "other",
                                                                  "aws:TagKeys": ["Name"]}), "explicitDeny"),
            # Re-sending the owner tag to an owned key has the same context as "tag at
            # create"; offline (and in IAM) they are indistinguishable, so it is not repeated.
            ("other tag on owned key", dict(region, **{"aws:ResourceTag/app2it:installation": "app2it-prod",
                                                       "aws:RequestTag/Name": "x"}), "allowed"),
        ]:
            action = "kms:UntagResource" if label.startswith("untag") else "kms:TagResource"
            with self.subTest(label):
                self.assertEqual(policy_eval.decide(doc, action, key, context), expected)

    def test_simulator_cases_hold_offline(self):
        # Every simulate() case, evaluated by the offline evaluator instead of AWS.
        def fake(argv, **_):
            request = json.loads(argv[argv.index("--cli-input-json") + 1])
            context = {e["ContextKeyName"]: (e["ContextKeyValues"] if e["ContextKeyType"].endswith("List")
                                             else e["ContextKeyValues"][0]) for e in request["ContextEntries"]}
            decision = policy_eval.decide([json.loads(d) for d in request["PolicyInputList"]],
                                          request["ActionNames"][0], request["ResourceArns"][0], context)
            return subprocess.CompletedProcess(argv, 0, json.dumps({"EvaluationResults": [{"EvalDecision": decision}]}), "")
        values = ("123456789012", "us-east-1", "app2it", "prod")
        with mock.patch.object(module.subprocess, "run", side_effect=fake):
            report = module.simulate([module.generate(*values, c) for c in module.COMPONENTS], *values)
        cases = {r["case"] for r in report["results"]}
        for case in ("tag-key-at-create", "reject-adopt-untagged-key", "reject-take-other-installation-key",
                     "reject-untag-other-installation-key"):
            self.assertIn(case, cases)

    def test_scope_size_and_invalid_parameters(self):
        sids = [s["Sid"] for s in generate()["Statement"]]
        self.assertEqual(len(sids), len(set(sids)))
        for statement in generate()["Statement"]:
            if statement["Effect"] == "Allow":  # denies need no narrowing
                self.assertEqual(statement["Condition"]["StringEquals"]["aws:RequestedRegion"], "us-east-1")
            for arn in statement["Resource"]:
                self.assertTrue(arn == "*" or ":us-east-1:123456789012:" in arn, arn)
        self.assertLessEqual(len(json.dumps(generate(prefix="abcdefghijklmnopqr"), separators=(",", ":"))), 6144)
        for case in [dict(account="*"), dict(region="cn-north-1"), dict(prefix="app2it*"), dict(environment="prod/x"),
                     dict(component="kms-keys")]:
            with self.subTest(case=case), self.assertRaises(ValueError):
                generate(**case)
