"""Offline ACM, Route 53 and CloudFront policy guardrails checked against an AWS authorization snapshot."""
import importlib.util
import json
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("installer_edge", ROOT / "scripts/installer-edge-policy.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
GLOBAL_KEYS = {"aws:RequestedRegion", "aws:RequestTag/${TagKey}", "aws:TagKeys"}
CACHE = "00000000-0000-0000-0000-000000000000"
ORIGIN = "00000000-0000-0000-0000-000000000001"


def generate(component, **overrides):
    args = dict(account="123456789012", region="us-west-2", prefix="app2it", environment="prod", component=component,
                domain="apps.example.com", zone_id="ZEXAMPLE123", cache_policy_id=CACHE, origin_request_policy_id=ORIGIN)
    args.update(overrides)
    return module.generate(**args)


def statements(**overrides):
    return [s for c in module.COMPONENTS for s in generate(c, **overrides)["Statement"]]


class EdgePermissions(unittest.TestCase):
    def test_supported_resource_condition_pairs(self):
        snapshot = json.loads((ROOT / "scripts/testdata/edge-authorization.json").read_text())
        for statement in statements() + generate("api-entry", api_entry="cloudfront")["Statement"]:
            for action in statement["Action"]:
                resources = snapshot["actions"][action]
                for arn in statement["Resource"]:
                    if arn == "*":
                        self.assertFalse(resources, action)
                        supported = set(snapshot["actionConditions"][action]) | GLOBAL_KEYS
                    else:
                        parts = re.split(r"[:/]", arn.split(":", 5)[5])
                        kind = parts[1] if ":wafv2:" in arn else parts[0]
                        self.assertIn(kind, resources, (action, arn))
                        supported = set(resources[kind] + snapshot["actionConditions"][action]) | GLOBAL_KEYS
                    for condition in statement.get("Condition", {}).values():
                        for key in condition:
                            canonical = re.sub(r"^(aws:(?:Request|Resource)Tag)/.*$", r"\1/${TagKey}", key)
                            self.assertIn(canonical, supported, (action, arn, key))

    def test_dns_names_are_paired_with_types(self):
        dns = {s["Sid"]: s for s in generate("certificates-dns")["Statement"]}
        alias = dns["PlatformAliasRecords"]["Condition"]["ForAllValues:StringEquals"]
        self.assertEqual(alias["route53:ChangeResourceRecordSetsNormalizedRecordNames"],
                         ["\\052.apps.example.com", "api.apps.example.com"])
        self.assertEqual(alias["route53:ChangeResourceRecordSetsRecordTypes"], ["A", "AAAA"])
        validation = dns["CertificateValidationRecords"]["Condition"]
        names = validation["ForAllValues:StringLike"]["route53:ChangeResourceRecordSetsNormalizedRecordNames"]
        self.assertEqual(names, ["_" + "?" * 32 + ".apps.example.com", "_" + "?" * 32 + ".api.apps.example.com"])
        self.assertNotIn("*", "".join(names))
        self.assertEqual(validation["ForAllValues:StringEquals"]["route53:ChangeResourceRecordSetsRecordTypes"], ["CNAME"])
        for sid in ("PlatformAliasRecords", "CertificateValidationRecords"):
            self.assertEqual(dns[sid]["Resource"], ["arn:aws:route53:::hostedzone/ZEXAMPLE123"])
        actions = {a for s in dns.values() for a in s["Action"]}
        self.assertFalse(actions & {"route53:CreateHostedZone", "route53:DeleteHostedZone", "route53:ChangeTagsForResource"})

    def test_certificates_are_public_dns_validated_platform_names(self):
        request = next(s for s in generate("certificates-dns")["Statement"] if s["Sid"] == "RequestPlatformCertificates")
        # ${*} is IAM's literal asterisk, so only the wildcard certificate name matches.
        self.assertEqual(request["Condition"]["ForAllValues:StringLike"]["acm:DomainNames"],
                         ["${*}.apps.example.com", "api.apps.example.com"])
        self.assertEqual(request["Condition"]["Null"], {"acm:DomainNames": "false", "acm:CertificateAuthority": "true"})
        self.assertEqual(request["Condition"]["StringEquals"]["acm:ValidationMethod"], "DNS")
        self.assertEqual(request["Condition"]["StringEquals"]["aws:RequestedRegion"], ["us-east-1", "us-west-2"])

    def test_cloudfront_ownership_and_untaggable_policies(self):
        edge = {s["Sid"]: s for s in generate("cloudfront")["Statement"]}
        create = edge["CreateTaggedEdgeResources"]["Condition"]["StringEquals"]
        self.assertEqual(create["aws:RequestTag/app2it:installation"], "app2it-prod")
        self.assertEqual(edge["ManageOwnedRouteFunction"]["Resource"], ["arn:aws:cloudfront::123456789012:function/app2it-prod-route"])
        self.assertEqual(edge["ManageCachePolicy"]["Resource"], [f"arn:aws:cloudfront::123456789012:cache-policy/{CACHE}"])
        without = {s["Sid"] for s in generate("cloudfront", cache_policy_id="", origin_request_policy_id="")["Statement"]}
        self.assertFalse({"ManageCachePolicy", "ManageOriginRequestPolicy"} & without)
        actions = {a for s in statements() if s["Effect"] == "Allow" for a in s["Action"]}
        for forbidden in ("cloudfront:CreateInvalidation", "cloudfront:CreateOriginAccessControl", "acm:ExportCertificate",
                          "acm:ImportCertificate", "acm:GetCertificate", "cloudfront:AssociateAlias",
                          "cloudfront:UpdateResponseHeadersPolicy"):
            self.assertNotIn(forbidden, actions)
        self.assertFalse([a for a in actions if "*" in a])

    def test_apps_firewall_is_one_exact_global_firewall(self):
        waf = {s["Sid"]: s for s in generate("apps-firewall")["Statement"]}
        exact = ["arn:aws:wafv2:us-east-1:123456789012:global/webacl/app2it-prod-apps/*"]
        for sid, statement in waf.items():
            if sid != "UseManagedRulesForApps":
                self.assertEqual(statement["Resource"], exact, sid)
            if statement["Effect"] == "Allow":
                self.assertEqual(statement["Condition"]["StringEquals"]["aws:RequestedRegion"], "us-east-1", sid)
        actions = {a for s in waf.values() for a in s["Action"]}
        self.assertFalse(actions & {"wafv2:PutLoggingConfiguration", "wafv2:CreateRuleGroup", "wafv2:CreateIPSet"})
        terraform = (ROOT / "infra/aws/apps-firewall.tf").read_text()
        self.assertRegex(terraform, r'\n  name\s+= "\$\{local\.name\}-apps"\n')
        self.assertRegex(terraform, r"\n  tags\s+= local\.installation_tags\n")
        # Without this, app_firewall = false fails: AWS won't delete a firewall still attached.
        self.assertIn("lifecycle { create_before_destroy = true }", terraform)

    def test_api_entry_grants_only_the_chosen_route(self):
        self.assertEqual(generate("api-entry")["Statement"], [])
        entry = {s["Sid"]: s for s in generate("api-entry", api_entry="cloudfront")["Statement"]}
        for sid in ("CreateVpcOrigins", "TagNewApiEdgeResources", "CreateApiFirewall"):
            self.assertEqual(entry[sid]["Condition"]["StringEquals"]["aws:RequestTag/app2it:installation"], "app2it-prod")
        self.assertEqual(entry["ManageOwnedVpcOrigins"]["Condition"]["StringEquals"]["aws:ResourceTag/app2it:installation"], "app2it-prod")
        self.assertEqual(entry["ManageApiFirewall"]["Resource"], ["arn:aws:wafv2:us-east-1:123456789012:global/webacl/app2it-prod-api/*"])
        actions = {a for s in entry.values() for a in s["Action"]}
        self.assertFalse([a for a in actions if "*" in a or a == "wafv2:PutLoggingConfiguration"])
        self.assertLessEqual(len(json.dumps(generate("api-entry", api_entry="cloudfront", prefix="abcdefghijklmnopqr"), separators=(",", ":"))), 6144)
        with self.assertRaises(ValueError):
            generate("api-entry", api_entry="both")
        terraform = (ROOT / "infra/aws/api-cloudfront.tf").read_text()
        self.assertIn('name    = "${local.name}-api-not-found"', terraform)
        self.assertIn('name     = "${local.name}-api"\n  scope    = "CLOUDFRONT"', terraform)
        for resource in ("aws_cloudfront_vpc_origin", "aws_cloudfront_function", "aws_cloudfront_distribution", "aws_wafv2_web_acl"):
            body = terraform.split(f'resource "{resource}"', 1)[1].split("\nresource ", 1)[0]
            self.assertRegex(body, r"\n  tags\s+= local\.installation_tags\n", resource)

    def test_terraform_names_and_tags(self):
        terraform = "".join((ROOT / f"infra/aws/{f}").read_text() for f in ("routing.tf", "hosting-edge.tf"))
        self.assertIn('name                         = "${local.name}-route"', terraform)
        self.assertIn('domain_name       = "*.${var.app_domain}"', terraform)
        self.assertIn('domain_name       = "api.${var.app_domain}"', terraform)
        for resource in ('resource "aws_acm_certificate" "apps"', 'resource "aws_acm_certificate" "hosting"',
                         'resource "aws_cloudfront_key_value_store" "routes"', 'resource "aws_cloudfront_function" "route"',
                         'resource "aws_cloudfront_distribution" "apps"'):
            body = terraform.split(resource, 1)[1].split("\nresource ", 1)[0]
            self.assertRegex(body, r"\n  tags\s+= local\.installation_tags\n", resource)
        records = re.findall(r'resource "aws_route53_record" "\w+" \{.*?\n\}', terraform, re.S)
        self.assertEqual(len(records), 5)
        for record in records:
            self.assertIn("zone_id  = var.app_hosted_zone_id" if "for_each" in record else "zone_id = var.app_hosted_zone_id", record)

    def test_scope_size_and_invalid_parameters(self):
        sids = [s["Sid"] for s in statements()]
        self.assertEqual(len(sids), len(set(sids)))
        for component in module.COMPONENTS:
            long = dict(prefix="abcdefghijklmnopqr", domain="platform.subdomain.example-company.com")
            self.assertLessEqual(len(json.dumps(generate(component, **long), separators=(",", ":"))), 6144)
        for case in [dict(domain="Apps.Example.com"), dict(domain="example.com."), dict(domain="*.example.com"),
                     dict(zone_id="Z*"), dict(zone_id="/hostedzone/Z1"), dict(cache_policy_id="*"),
                     dict(region="cn-north-1"), dict(component="edge")]:
            with self.subTest(case=case), self.assertRaises(ValueError):
                generate(**dict(dict(component="cloudfront"), **case))
