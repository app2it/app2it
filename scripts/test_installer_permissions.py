"""Offline checks for the generated installer IAM delegation; not an IAM simulator."""
import importlib.util
import json
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("installer_iam", ROOT / "scripts/installer-iam-policy.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
ACCOUNT = "123456789012"
BASE = f"arn:aws:iam::{ACCOUNT}:"
PLATFORM = BASE + "policy/CustomerPlatformBoundary"
PROJECT = BASE + "policy/CustomerRuntimeBoundary"
INSTALLER = BASE + "role/security/App2itInstaller"


def documents(**overrides):
    values = dict(account=ACCOUNT, prefix="app2it", environment="prod", platform_boundary=PLATFORM,
                  project_boundary=PROJECT, installer_role=INSTALLER)
    values.update(overrides)
    return [module.generate(**values, component=component) for component in ("roles", "policies")]


class InstallerPermissions(unittest.TestCase):
    def setUp(self):
        self.docs = documents()
        self.statements = [s for document in self.docs for s in document["Statement"]]
        self.allows = [s for s in self.statements if s["Effect"] == "Allow"]

    def test_no_wildcard_allows_or_customer_identity_edits(self):
        for statement in self.allows:
            for action in statement["Action"]:
                self.assertNotIn("*", action)
            for resource in statement["Resource"]:
                self.assertNotIn("*", resource)
                self.assertNotIn(resource, (PLATFORM, PROJECT, INSTALLER))
            self.assertFalse(any(a.startswith(("iam:CreateUser", "iam:AttachUser", "iam:CreateServiceLinkedRole"))
                                 for a in statement["Action"]))
        denied = {a for s in self.statements if s["Effect"] == "Deny" for a in s["Action"]}
        self.assertIn("iam:DeleteRolePermissionsBoundary", denied)
        self.assertIn("iam:PutRolePermissionsBoundary", denied)

    def test_privilege_writes_require_platform_boundary(self):
        for action in ("iam:CreateRole", "iam:PutRolePolicy", "iam:UpdateAssumeRolePolicy", "iam:AttachRolePolicy"):
            matches = [s for s in self.allows if action in s["Action"]]
            self.assertTrue(matches, action)
            for statement in matches:
                self.assertEqual(statement["Condition"]["StringEquals"]["iam:PermissionsBoundary"], PLATFORM)

    def test_passrole_only_to_intended_service(self):
        for statement in self.allows:
            if "iam:PassRole" not in statement["Action"]:
                continue
            service = statement["Condition"]["StringEquals"]["iam:PassedToService"]
            if service == "ec2.amazonaws.com":
                self.assertEqual(statement["Resource"], [BASE + "role/app2it-prod-control-plane-host"])
            else:
                self.assertEqual(service, "lambda.amazonaws.com")
                self.assertEqual(len(statement["Resource"]), 4)
                self.assertNotIn(BASE + "role/app2it-prod-control-plane-host", statement["Resource"])

    def test_attachment_targets_and_sources(self):
        statements = [s for s in self.allows if "iam:AttachRolePolicy" in s["Action"]]
        self.assertEqual(len(statements), 4)
        for statement in statements:
            self.assertEqual(len(statement["Resource"]), 1)
            for arn in statement["Condition"]["ArnEquals"]["iam:PolicyARN"]:
                self.assertNotIn("AdministratorAccess", arn)
                self.assertNotIn("*", arn)
                self.assertTrue(arn.startswith("arn:aws:iam::aws:policy/") or
                                arn == BASE + "policy/app2it-prod-control-plane")

    def test_terraform_role_inventory(self):
        # Fail if infrastructure gains another platform role without reviewing
        # the delegated namespace. Resolve literal suffixes from the HCL source.
        suffixes = set()
        role_count = 0
        for path in (ROOT / "infra/aws").glob("*.tf"):
            text = path.read_text()
            for block in re.findall(r'resource "aws_iam_role" "[^"]+" \{(.*?)(?=\n\})', text, re.S):
                role_count += 1
                match = re.search(r'name\s*=\s*"\$\{local.name\}-([^"$]+)"', block)
                self.assertIsNotNone(match, f"Review role naming in {path}")
                suffixes.add(match[1])
        # The build roles have their own opt-in generator.
        spec = importlib.util.spec_from_file_location("installer_codebuild", ROOT / "scripts/installer-codebuild-policy.py")
        codebuild = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(codebuild)
        self.assertEqual(role_count, 7)
        self.assertEqual(suffixes, set(module.ROLE_SUFFIXES) | set(codebuild.ROLE_SUFFIXES))

    def test_reject_unsafe_inputs(self):
        cases = [dict(account="*"), dict(prefix="app2it*"), dict(environment="prod/other"),
                 dict(platform_boundary=BASE + "policy/*"), dict(project_boundary=PLATFORM),
                 dict(platform_boundary=BASE + "policy/app2it-prod-control-plane"),
                 dict(installer_role=BASE + "role/app2it-prod-control-plane-host"),
                 dict(installer_role=BASE + "role/app2it/app2it-prod-runtime-prj_x"),
                 dict(project_boundary="arn:aws:iam::999999999999:policy/Other")]
        for case in cases:
            with self.subTest(case=case), self.assertRaises(ValueError):
                documents(**case)

    def test_policy_size(self):
        for document in documents(prefix="abcdefghijklmnopqr", environment="prod"):
            self.assertLessEqual(len(json.dumps(document, separators=(",", ":"))), 6144)
