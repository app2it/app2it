"""Offline guardrails for service policy generation; not an AWS authorization proof."""
import importlib.util
import json
from pathlib import Path
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("installer_service", ROOT / "scripts/installer-service-policy.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


def generate(**overrides):
    arguments = dict(account="123456789012", region="us-east-1", prefix="app2it", environment="prod", component="storage")
    arguments.update(overrides)
    return module.generate(**arguments)


class InstallerServicePermissions(unittest.TestCase):
    def test_storage_does_not_grant_state_access_or_data_deletion(self):
        policy = generate()
        for statement in policy["Statement"]:
            self.assertTrue(all(action.startswith("s3:") and "*" not in action for action in statement["Action"]))
            self.assertTrue(all(resource.startswith(("arn:aws:s3:::app2it-prod-bundles-", "arn:aws:s3:::app2it-prod-repos-",
                                                     "arn:aws:s3:::app2it-prod-pages-"))
                                for resource in statement["Resource"]))
            self.assertFalse(set(statement["Action"]) & {"s3:DeleteBucket", "s3:DeleteObject", "s3:DeleteObjectVersion"})
        uploads = [s for s in policy["Statement"] if "s3:PutObject" in s["Action"]]
        self.assertEqual(len(uploads), 1)
        self.assertEqual(uploads[0]["Resource"], ["arn:aws:s3:::app2it-prod-bundles-*/releases/control-plane/*.tar.gz",
                                                 "arn:aws:s3:::app2it-prod-bundles-*/releases/installer/*.sh"])

    def test_bucket_creation_location_and_existing_ownership_are_separate(self):
        for region in ("us-east-1", "us-west-2"):
            statements = generate(region=region)["Statement"]
            creation = next(s for s in statements if "s3:CreateBucket" in s["Action"])
            expected = {"StringEquals": {"aws:PrincipalAccount": "123456789012"}}
            if region == "us-east-1":
                expected["Null"] = {"s3:LocationConstraint": "true"}
            else:
                expected["StringEquals"]["s3:LocationConstraint"] = region
            self.assertEqual(creation["Condition"], expected)
            for statement in statements:
                if statement is creation:
                    continue
                self.assertEqual(statement["Condition"]["StringEquals"],
                                 {"s3:ResourceAccount": "123456789012", "aws:RequestedRegion": region})

    def test_exact_bucket_mode(self):
        policy = generate(artifact_bucket="app2it-prod-bundles-123", backup_bucket="app2it-prod-repos-456",
                          pages_bucket="app2it-prod-pages-789")
        resources = [resource for statement in policy["Statement"] for resource in statement["Resource"]]
        self.assertTrue(all("*" not in r.split("/")[0] for r in resources))
        self.assertIn("arn:aws:s3:::app2it-prod-repos-456", resources)

    def test_upgrade_has_exact_target_and_only_one_unscoped_read(self):
        policy = generate(component="operations", controller_instance="i-0123456789abcdef0")
        broad = [s for s in policy["Statement"] if "*" in s["Resource"]]
        self.assertEqual(len(broad), 1)
        self.assertEqual(broad[0]["Action"], ["ssm:GetCommandInvocation"])
        command = next(s for s in policy["Statement"] if "ssm:SendCommand" in s["Action"])
        self.assertEqual(command["Resource"], ["arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0",
                                                "arn:aws:ssm:us-east-1::document/AWS-RunShellScript"])
        secrets = next(s for s in policy["Statement"] if "secretsmanager:PutSecretValue" in s["Action"])
        self.assertEqual(len(secrets["Resource"]), 2)
        self.assertTrue(all(r.endswith("-??????") and "*" not in r for r in secrets["Resource"]))
        self.assertTrue(all(s["Condition"]["StringEquals"]["aws:RequestedRegion"] == "us-east-1"
                            for s in policy["Statement"]))

    def test_alarm_grant_is_limited_to_security_alarms_on_the_audit_log(self):
        statements = {s["Sid"]: s for s in generate(component="operations", controller_instance="i-0123456789abcdef0")["Statement"]}
        group = "arn:aws:logs:us-east-1:123456789012:log-group:/app2it-prod/audit"
        self.assertEqual(statements["ManageAuditMetricFilters"]["Resource"], [group, group + ":*"])
        alarms = statements["ManageSecurityAlarms"]
        self.assertEqual(alarms["Resource"], ["arn:aws:cloudwatch:us-east-1:123456789012:alarm:app2it-prod-security-*"])
        self.assertNotIn("cloudwatch:DisableAlarmActions", alarms["Action"])
        terraform = (ROOT / "infra/aws/security-alarms.tf").read_text()
        self.assertEqual(terraform.count('= "${local.name}-security-${each.key}"'), 2)

    def test_unsafe_inputs_fail(self):
        for case in [dict(account="*"), dict(region="cn-north-1"), dict(region="us-gov-west-1"), dict(region="us-iso-east-1"),
                     dict(environment="prod*"), dict(prefix="app2it/other"), dict(artifact_bucket="app2it-prod-bundles-*"),
                     dict(backup_bucket="app2it-stage-repos-example"), dict(artifact_bucket="app2it-prod-bundles-"),
                     dict(component="operations"), dict(component="operations", controller_instance="i-*"),
                     dict(component="unknown")]:
            with self.subTest(case=case), self.assertRaises(ValueError):
                generate(**case)

    def test_size_limits(self):
        for component in ("storage", "operations"):
            policy = generate(component=component, controller_instance="i-0123456789abcdef0")
            self.assertLessEqual(len(json.dumps(policy, separators=(",", ":"))), 6144)
