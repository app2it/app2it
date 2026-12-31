"""Offline Lambda and CloudFormation policy guardrails checked against an AWS authorization snapshot."""
import importlib.util
import json
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("installer_stacks", ROOT / "scripts/installer-stacks-policy.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
GLOBAL_KEYS = {"aws:RequestedRegion", "aws:RequestTag/${TagKey}", "aws:TagKeys", "aws:CalledViaFirst"}
KINDS = {"network-connector": "networkConnector"}


def generate(component, **overrides):
    args = dict(account="123456789012", region="us-west-2", prefix="app2it", environment="prod", component=component)
    args.update(overrides)
    return module.generate(**args)


def statements(**overrides):
    return [s for c in module.COMPONENTS for s in generate(c, **overrides)["Statement"]]


def resource_kind(arn):
    rest = arn.split(":", 5)[5]
    kind = re.split(r"[:/]", rest)[0]
    return KINDS.get(kind, kind)


class StackPermissions(unittest.TestCase):
    def test_supported_resource_condition_pairs(self):
        snapshot = json.loads((ROOT / "scripts/testdata/stacks-authorization.json").read_text())
        for statement in statements():
            for action in statement["Action"]:
                resources = snapshot["actions"][action]
                for arn in statement["Resource"]:
                    if arn == "*":
                        self.assertFalse(resources, action)
                        supported = set(snapshot["actionConditions"][action]) | GLOBAL_KEYS
                    else:
                        kind = resource_kind(arn)
                        self.assertIn(kind, resources, (action, arn))
                        supported = set(resources[kind] + snapshot["actionConditions"][action]) | GLOBAL_KEYS
                    for condition in statement["Condition"].values():
                        for key in condition:
                            canonical = re.sub(r"^(aws:(?:Request|Resource)Tag)/.*$", r"\1/${TagKey}", key)
                            self.assertIn(canonical, supported, (action, arn, key))

    def test_names_and_types_match_terraform(self):
        terraform = "".join((ROOT / f"infra/aws/{f}").read_text() for f in ("database.tf", "routing.tf", "pages.tf", "logging.tf"))
        self.assertIn('function_name    = "${local.name}-log-forwarder"', terraform)
        for resource_type, arns in module.stacks("123456789012", "us-west-2", "app2it-prod").items():
            for arn in arns:
                stack = arn.split("/")[1].removeprefix("app2it-prod")
                self.assertIn(f'"${{local.name}}{stack}"', terraform)
            self.assertIn(f'Type = "{resource_type}"', terraform)
        for arn in module.stacks("1" * 12, "us-west-2", "x")["AWS::CloudFront::OriginAccessControl"]:
            self.assertTrue(arn.startswith("arn:aws:cloudformation:us-east-1:"))
        for resource in ('resource "aws_lambda_function" "log_forwarder"', 'resource "aws_cloudformation_stack" "connector"',
                         'resource "aws_cloudformation_stack" "oac"', 'resource "aws_cloudformation_stack" "pages_oac"'):
            body = terraform.split(resource, 1)[1].split("\nresource ", 1)[0]
            self.assertRegex(body, r"\n  tags\s+= local\.installation_tags\n", resource)
            self.assertNotIn("iam_role_arn", body)
            self.assertNotIn("template_url", body)
            self.assertNotIn("vpc_config", body)
            self.assertNotIn("layers", body)

    def test_stacks_run_without_service_roles_or_remote_templates(self):
        stack_statements = {s["Sid"]: s for s in generate("stacks")["Statement"]}
        # ResourceTypes is only set when callers pass that optional parameter, which
        # Terraform never does (AWS acceptance); relying on it would deny every stack.
        self.assertNotIn("cloudformation:ResourceTypes", json.dumps(stack_statements))
        for label in ("NetworkConnector", "OriginAccessControl"):
            create = stack_statements[f"Create{label}Stack"]
            self.assertEqual(create["Condition"]["Null"]["cloudformation:StackPolicyUrl"], "true")
            for sid in (f"Create{label}Stack", f"Update{label}Stack", f"Delete{label}Stack"):
                self.assertEqual(stack_statements[sid]["Condition"]["Null"]["cloudformation:RoleArn"], "true")
            for sid in (f"Create{label}Stack", f"Update{label}Stack"):
                self.assertEqual(stack_statements[sid]["Condition"]["Null"]["cloudformation:TemplateUrl"], "true")
        self.assertEqual(stack_statements["TagNetworkConnectorStackOnCreate"]["Condition"]["StringEquals"]["cloudformation:CreateAction"],
                         "CreateStack")

    def test_stack_resources_only_through_cloudformation(self):
        for statement in statements():
            services = {a.split(":")[0] for a in statement["Action"]}
            connector = any("NetworkConnector" in a for a in statement["Action"])
            if statement["Effect"] == "Allow" and ("cloudfront" in services or connector):
                self.assertEqual(statement["Condition"]["StringEquals"]["aws:CalledViaFirst"], "cloudformation.amazonaws.com")
        actions = {a for s in statements() if s["Effect"] == "Allow" for a in s["Action"]}
        for forbidden in ("lambda:PassNetworkConnector", "lambda:InvokeFunction", "lambda:CreateFunctionUrlConfig",
                          "lambda:PublishLayerVersion", "cloudformation:SetStackPolicy", "cloudformation:CreateStackSet",
                          "cloudformation:CreateChangeSet", "cloudformation:ExecuteChangeSet", "iam:PassRole"):
            self.assertNotIn(forbidden, actions)
        self.assertFalse([a for a in actions if "*" in a])
        invoke = next(s for s in generate("functions")["Statement"] if s["Sid"] == "AllowLogsInvoke")
        self.assertEqual(invoke["Condition"]["StringEquals"]["lambda:Principal"], "logs.us-west-2.amazonaws.com")

    def test_scope_size_and_invalid_parameters(self):
        sids = [s["Sid"] for s in statements()]
        self.assertEqual(len(sids), len(set(sids)))
        for statement in statements():
            for arn in statement["Resource"]:
                self.assertTrue(arn == "*" or ":123456789012:" in arn, arn)
                if arn.startswith("arn:aws:lambda:"):
                    self.assertIn(":us-west-2:", arn)
            if statement["Effect"] == "Allow":
                self.assertIn(statement["Condition"]["StringEquals"]["aws:RequestedRegion"], ("us-west-2", "us-east-1"))
        for component in module.COMPONENTS:
            self.assertLessEqual(len(json.dumps(generate(component, prefix="abcdefghijklmnopqr"), separators=(",", ":"))), 6144)
        for case in [dict(account="*"), dict(region="us-iso-east-1"), dict(prefix="App2it"), dict(environment="a" * 30),
                     dict(component="functions-stacks")]:
            with self.subTest(case=case), self.assertRaises(ValueError):
                generate(**dict(dict(component="functions"), **case))
