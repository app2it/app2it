"""Offline load balancer, WAF and audit log policy guardrails checked against an AWS authorization snapshot."""
import importlib.util
import json
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("installer_ingress", ROOT / "scripts/installer-ingress-policy.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
GLOBAL_KEYS = {"aws:RequestedRegion", "aws:RequestTag/${TagKey}", "aws:TagKeys"}


def generate(component, **overrides):
    args = dict(account="123456789012", region="eu-west-1", prefix="app2it", environment="prod", component=component)
    args.update(overrides)
    return module.generate(**args)


def statements(**overrides):
    return [s for c in module.COMPONENTS for s in generate(c, **overrides)["Statement"]]


def resource_kind(arn, choices):
    """Map an ARN to the most specific reference resource type it matches."""
    service, rest = arn.split(":")[2], arn.split(":", 5)[5]
    if service == "logs":
        return "log-group"
    if service == "kms":
        return "key"
    if service == "wafv2":
        return rest.split("/")[1]
    candidates = [c for c in choices if rest.startswith(c.rstrip("/") + "/") or rest.startswith(c)]
    return max(candidates, key=len) if candidates else rest


class IngressPermissions(unittest.TestCase):
    def test_supported_resource_condition_pairs(self):
        snapshot = json.loads((ROOT / "scripts/testdata/ingress-authorization.json").read_text())
        key = "arn:aws:kms:eu-west-1:123456789012:key/00000000-0000-0000-0000-000000000000"
        for statement in statements(data_kms_key_arn=key):
            for action in statement["Action"]:
                resources = snapshot["actions"][action]
                for arn in statement["Resource"]:
                    if arn == "*":
                        self.assertFalse(resources, action)
                        supported = set(snapshot["actionConditions"][action]) | GLOBAL_KEYS
                    else:
                        kind = resource_kind(arn, resources)
                        self.assertIn(kind, resources, (action, arn))
                        supported = set(resources[kind] + snapshot["actionConditions"][action]) | GLOBAL_KEYS
                    for condition in statement["Condition"].values():
                        for key in condition:
                            canonical = re.sub(r"^(aws:(?:Request|Resource)Tag)/.*$", r"\1/${TagKey}", key)
                            self.assertIn(canonical, supported, (action, arn, key))

    def test_load_balancer_shape(self):
        create = {s["Sid"]: s for s in generate("load-balancer-create")["Statement"]}
        self.assertEqual(create["CreateLoadBalancer"]["Resource"],
                         ["arn:aws:elasticloadbalancing:eu-west-1:123456789012:loadbalancer/app/app2it-prod-api/*"])
        # Terraform omits Scheme for internet-facing; an explicit internal scheme is still denied.
        self.assertEqual(create["CreateLoadBalancer"]["Condition"]["StringEqualsIfExists"],
                         {"elasticloadbalancing:Scheme": "internet-facing"})
        https = create["CreateHttpsListener"]["Condition"]
        self.assertEqual(https["ForAllValues:StringEquals"]["elasticloadbalancing:SecurityPolicy"], [module.TLS_POLICY])
        self.assertEqual(https["Null"], {"elasticloadbalancing:ListenerProtocol": "false",
                                         "elasticloadbalancing:SecurityPolicy": "false"})
        self.assertEqual(https["StringEquals"]["aws:ResourceTag/app2it:installation"], "app2it-prod")
        self.assertEqual(create["TagOnCreate"]["Condition"]["StringEquals"]["elasticloadbalancing:CreateAction"], module.ELB_CREATES)
        modify = next(s for s in generate("load-balancer-manage")["Statement"] if s["Sid"] == "ModifyOwnedListeners")
        self.assertEqual(modify["Condition"]["ForAllValues:StringEquals"]["elasticloadbalancing:SecurityPolicy"], [module.TLS_POLICY])

    def test_audit_evidence_and_waf_scope(self):
        actions = {a for s in statements() if s["Effect"] == "Allow" for a in s["Action"]}
        for forbidden in ("logs:DeleteLogGroup", "logs:DisassociateKmsKey", "logs:GetLogEvents", "logs:PutLogEvents",
                          "logs:DeleteLogStream", "logs:PutSubscriptionFilter", "wafv2:PutLoggingConfiguration",
                          "wafv2:CreateRuleGroup", "wafv2:CreateIPSet", "elasticloadbalancing:CreateTrustStore"):
            self.assertNotIn(forbidden, actions)
        self.assertFalse([a for a in actions if "*" in a])
        waf = {s["Sid"]: s for s in generate("waf-logs")["Statement"]}
        self.assertEqual(waf["AssociateApiLoadBalancer"]["Resource"],
                         ["arn:aws:elasticloadbalancing:eu-west-1:123456789012:loadbalancer/app/app2it-prod-api/*"])
        self.assertEqual(waf["CreateAuditLogGroup"]["Resource"][0], "arn:aws:logs:eu-west-1:123456789012:log-group:/app2it-prod/audit")

    def test_no_load_balancer_grant_behind_cloudfront(self):
        granted = statements(api_entry="cloudfront")
        self.assertEqual({a.split(":")[0] for s in granted for a in s["Action"]}, {"logs"})
        self.assertIn("CreateAuditLogGroup", {s["Sid"] for s in granted})
        with self.assertRaises(ValueError):
            generate("waf-logs", api_entry="both")

    def test_terraform_names_and_tags(self):
        terraform = "".join((ROOT / f"infra/aws/{f}").read_text() for f in ("hosting-edge.tf", "audit.tf"))
        self.assertIn('name               = "${local.name}-api"', terraform)
        self.assertIn('{ api = 4000, git = 8080 }', terraform)
        self.assertIn(f'ssl_policy        = "{module.TLS_POLICY}"', terraform)
        self.assertIn('name              = "/${local.name}/audit"', terraform)
        self.assertIn("internal           = false", terraform)
        for resource in re.findall(r'resource "(aws_lb(?:_target_group|_listener|_listener_rule)?|aws_wafv2_web_acl|aws_cloudwatch_log_group)" "(\w+)"',
                                   terraform):
            body = terraform.split(f'resource "{resource[0]}" "{resource[1]}"', 1)[1].split("\nresource ", 1)[0]
            self.assertRegex(body, r"\n  tags\s+= local\.installation_tags\n", resource)

    def test_scope_size_and_invalid_parameters(self):
        sids = [s["Sid"] for s in statements()]
        self.assertEqual(len(sids), len(set(sids)))
        for statement in statements():
            for arn in statement["Resource"]:
                self.assertTrue(arn == "*" or ":eu-west-1:123456789012:" in arn, arn)
            if statement["Effect"] == "Allow":
                self.assertEqual(statement["Condition"]["StringEquals"]["aws:RequestedRegion"], "eu-west-1")
        for component in module.COMPONENTS:
            self.assertLessEqual(len(json.dumps(generate(component, prefix="abcdefghijklmnopqr"), separators=(",", ":"))), 6144)
        for case in [dict(account="1"), dict(region="us-gov-east-1"), dict(prefix="a_b"), dict(component="load-balancer")]:
            with self.subTest(case=case), self.assertRaises(ValueError):
                generate(**dict(dict(component="waf-logs"), **case))

    def test_audit_log_key_is_exact_and_only_through_logs(self):
        key = "arn:aws:kms:eu-west-1:123456789012:key/00000000-0000-0000-0000-000000000000"
        self.assertNotIn("DescribeAuditLogKey", {s["Sid"] for s in generate("waf-logs")["Statement"]})
        grant = next(s for s in generate("waf-logs", data_kms_key_arn=key)["Statement"] if s["Sid"] == "DescribeAuditLogKey")
        self.assertEqual((grant["Action"], grant["Resource"]), (["kms:DescribeKey"], [key]))
        self.assertEqual(grant["Condition"]["StringEquals"]["kms:ViaService"], "logs.eu-west-1.amazonaws.com")
        for bad in ("arn:aws:kms:eu-west-1:123456789012:key/*", key.replace("eu-west-1", "us-east-1")):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                generate("waf-logs", data_kms_key_arn=bad)


class AuditKeyAlias(unittest.TestCase):
    def test_audit_key_by_alias(self):
        alias = "alias/app2it-prod-data"
        stmt = next(s for s in generate("waf-logs", data_kms_key_alias=alias)["Statement"] if s["Sid"] == "DescribeAuditLogKey")
        self.assertEqual(stmt["Action"], ["kms:DescribeKey"])
        self.assertEqual(stmt["Resource"], ["arn:aws:kms:eu-west-1:123456789012:key/*"])
        self.assertEqual(stmt["Condition"]["ForAnyValue:StringEquals"], {"kms:ResourceAliases": alias})
        self.assertEqual(stmt["Condition"]["StringEquals"]["kms:ViaService"], "logs.eu-west-1.amazonaws.com")

    def test_alias_validation(self):
        key = "arn:aws:kms:eu-west-1:123456789012:key/00000000-0000-0000-0000-000000000000"
        for bad in ("alias/aws/s3", "alias/other-data", "app2it-prod-data", "alias/app2it-prod-data*"):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                generate("waf-logs", data_kms_key_alias=bad)
        with self.assertRaises(ValueError):
            generate("waf-logs", data_kms_key_arn=key, data_kms_key_alias="alias/app2it-prod-data")
