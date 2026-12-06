"""Offline network policy guardrails checked against an AWS authorization snapshot."""
import importlib.util
import json
from pathlib import Path
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("installer_network", ROOT / "scripts/installer-network-policy.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
COMPONENTS = ("network-create", "network-manage", "network-tags")


def generate(component, **overrides):
    args = dict(account="123456789012", region="us-east-1", prefix="app2it", environment="prod", component=component)
    args.update(overrides)
    return module.generate(**args)


class NetworkPermissions(unittest.TestCase):
    def test_supported_resource_condition_pairs(self):
        snapshot = json.loads((ROOT / "scripts/testdata/ec2-network-authorization.json").read_text())
        reference = snapshot["actions"]
        for component in COMPONENTS:
            for statement in generate(component)["Statement"]:
                for action in statement["Action"]:
                    self.assertNotIn("*", action)
                    resources = reference[action.removeprefix("ec2:")]
                    for arn in statement["Resource"]:
                        if arn == "*":
                            self.assertFalse(resources, action)
                            self.assertTrue(action.startswith("ec2:Describe"))
                            continue
                        kind = arn.split(":", 5)[5].split("/")[0]
                        self.assertIn(kind, resources, action)
                        for condition in statement["Condition"].values():
                            for key in condition:
                                if key == "aws:RequestedRegion":
                                    continue  # Global AWS key, supported for all requests.
                                canonical = key.split("/", 1)[0] + "/${TagKey}" if "/" in key else key
                                self.assertIn(canonical, resources[kind] + snapshot["actionConditions"][action.removeprefix("ec2:")], (action, kind, key))

    def test_creation_and_dependency_ownership_are_distinct(self):
        statements = generate("network-create")["Statement"]
        creation = next(s for s in statements if s["Sid"] == "CreateSubnet")
        parent = next(s for s in statements if s["Sid"] == "UseOwnedVpc")
        self.assertEqual(creation["Action"], ["ec2:CreateSubnet"])
        self.assertEqual(creation["Resource"], ["arn:aws:ec2:us-east-1:123456789012:subnet/*"])
        self.assertEqual(creation["Condition"]["StringEquals"]["aws:RequestTag/app2it:installation"], "app2it-prod")
        self.assertNotIn("aws:RequestTag/app2it:installation", parent["Condition"]["StringEquals"])
        self.assertEqual(parent["Condition"]["StringEquals"]["ec2:ResourceTag/app2it:installation"], "app2it-prod")
        self.assertNotIn("ec2:CreateVpc", parent["Action"])

    def test_ownership_cannot_be_adopted_or_removed(self):
        statements = generate("network-tags")["Statement"]
        allows = [s for s in statements if s["Effect"] == "Allow"]
        for statement in allows:
            conditions = statement["Condition"]["StringEquals"]
            self.assertTrue("ec2:ResourceTag/app2it:installation" in conditions or "ec2:CreateAction" in conditions)
        denies = {s["Sid"]: s for s in statements if s["Effect"] == "Deny"}
        self.assertEqual(len(denies), 3)
        self.assertEqual(denies["PreventDeletingAllTags"]["Condition"]["Null"]["aws:TagKeys"], "true")
        self.assertEqual(denies["PreventOwnershipRemoval"]["Condition"]["ForAnyValue:StringEquals"]["aws:TagKeys"], ["app2it:installation"])

    def test_region_account_and_endpoint_scope(self):
        for component in COMPONENTS:
            for statement in generate(component)["Statement"]:
                self.assertEqual(statement["Condition"]["StringEquals"]["aws:RequestedRegion"], "us-east-1")
                self.assertTrue(all(r == "*" or r.startswith("arn:aws:ec2:us-east-1:123456789012:") for r in statement["Resource"]))
                self.assertNotIn("ec2:RunInstances", statement["Action"])
        endpoint = next(s for s in generate("network-create")["Statement"] if s["Sid"] == "CreateVpcEndpoint")
        self.assertEqual(endpoint["Condition"]["StringEquals"]["ec2:VpceServiceName"], "com.amazonaws.us-east-1.secretsmanager")

    def test_size_and_invalid_parameters(self):
        for component in COMPONENTS:
            self.assertLessEqual(len(json.dumps(generate(component, prefix="abcdefghijklmnopqr"), separators=(",", ":"))), 6144)
        for case in [dict(account="*"), dict(region="us-gov-west-1"), dict(prefix="app2it*"), dict(environment="prod/other")]:
            with self.subTest(case=case), self.assertRaises(ValueError):
                generate("network-create", **case)
