#!/usr/bin/env python3
"""Generate the ACM, Route 53, CloudFront and apps' firewall components of the installer identity grant.

Generation is offline. --simulate uses only the read-only IAM policy simulator.
DNS changes are limited to the platform's record names and types in the supplied
zone. This does not constitute a full installer policy.
"""
import argparse
import json
import re
import subprocess

COMPONENTS = ("certificates-dns", "cloudfront", "apps-firewall", "api-entry")
ENTRIES = ("load-balancer", "cloudfront")  # Terraform api_entry
OWNER = "app2it:installation"
EDGE_REGION = "us-east-1"
# ACM DNS-validation records are an underscore and 32 hexadecimal characters.
VALIDATION_LABEL = "_" + "?" * 32


def validate(account, region, prefix, environment, domain, zone_id, policy_ids):
    if not re.fullmatch(r"[0-9]{12}", account):
        raise ValueError("account must be twelve digits")
    if not re.fullmatch(r"[a-z]{2}-[a-z]+(?:-[a-z]+)?-[0-9]+", region) or region.startswith(("cn-", "us-gov-", "us-iso")):
        raise ValueError("region must be a commercial AWS region name")
    if not all(re.fullmatch(r"[a-z0-9-]+", v) for v in (prefix, environment)):
        raise ValueError("prefix/environment must contain only a-z, 0-9 and -")
    if len(f"{prefix}-{environment}") > 23:
        raise ValueError("combined prefix/environment must be at most 23 characters")
    label = r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?"
    if not re.fullmatch(rf"(?:{label}\.)+[a-z]{{2,63}}", domain) or len(domain) > 200:
        raise ValueError("app domain must be a lowercase DNS name without a trailing dot")
    if not re.fullmatch(r"Z[A-Z0-9]{1,31}", zone_id):
        raise ValueError("hosted zone ID must be an exact Route 53 zone ID")
    for value in policy_ids:
        if value and not re.fullmatch(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}", value):
            raise ValueError("CloudFront policy IDs must be exact IDs")


def generate(account, region, prefix, environment, component, domain, zone_id,
             cache_policy_id="", origin_request_policy_id="", api_entry="load-balancer"):
    validate(account, region, prefix, environment, domain, zone_id, (cache_policy_id, origin_request_policy_id))
    if api_entry not in ENTRIES:
        raise ValueError("api_entry must be one of " + ", ".join(ENTRIES))
    if component not in COMPONENTS:
        raise ValueError("component must be one of " + ", ".join(COMPONENTS))
    name = f"{prefix}-{environment}"
    regions = sorted({region, EDGE_REGION})
    statements = []

    def add(sid, actions, resources, condition, effect="Allow"):
        statement = {"Sid": sid, "Effect": effect, "Action": actions, "Resource": resources}
        if condition:
            statement["Condition"] = condition
        statements.append(statement)

    def request(**extra):
        return dict({f"aws:RequestTag/{OWNER}": name}, **extra)

    def owned(**extra):
        return dict({f"aws:ResourceTag/{OWNER}": name}, **extra)

    def guard_tags(label, tag, untag, resources):
        add(f"Prevent{label}OwnershipReplacement", [tag], resources,
            {"Null": {f"aws:RequestTag/{OWNER}": "false"}, "StringNotEquals": {f"aws:RequestTag/{OWNER}": name}}, "Deny")
        add(f"Prevent{label}OwnershipRemoval", [untag], resources,
            {"ForAnyValue:StringEquals": {"aws:TagKeys": [OWNER]}}, "Deny")

    if component == "certificates-dns":
        # The wildcard app certificate lives in us-east-1 for CloudFront; the
        # API certificate lives in the home Region for the load balancer.
        certificates = [f"arn:aws:acm:{r}:{account}:certificate/*" for r in regions]
        add("RequestPlatformCertificates", ["acm:RequestCertificate"], ["*"],
            {"StringEquals": request(**{"acm:ValidationMethod": "DNS", "aws:RequestedRegion": regions}),
             "ForAllValues:StringLike": {"acm:DomainNames": [f"${{*}}.{domain}", f"api.{domain}"]},
             "Null": {"acm:DomainNames": "false", "acm:CertificateAuthority": "true"}})
        add("TagNewCertificates", ["acm:AddTagsToCertificate"], certificates, {"StringEquals": request()})
        add("ManageOwnedCertificates",
            ["acm:DescribeCertificate", "acm:ListTagsForCertificate", "acm:AddTagsToCertificate",
             "acm:RemoveTagsFromCertificate", "acm:DeleteCertificate"],
            certificates, {"StringEquals": owned()})
        guard_tags("Certificate", "acm:AddTagsToCertificate", "acm:RemoveTagsFromCertificate", certificates)
        zone = [f"arn:aws:route53:::hostedzone/{zone_id}"]
        # One statement per record family pairs each name with its type.
        actions = {"route53:ChangeResourceRecordSetsActions": ["CREATE", "UPSERT", "DELETE"]}
        add("PlatformAliasRecords", ["route53:ChangeResourceRecordSets"], zone,
            {"ForAllValues:StringEquals": dict(actions, **{
                "route53:ChangeResourceRecordSetsNormalizedRecordNames": [f"\\052.{domain}", f"api.{domain}"],
                "route53:ChangeResourceRecordSetsRecordTypes": ["A", "AAAA"]})})
        add("CertificateValidationRecords", ["route53:ChangeResourceRecordSets"], zone,
            {"ForAllValues:StringLike": {
                "route53:ChangeResourceRecordSetsNormalizedRecordNames": [f"{VALIDATION_LABEL}.{domain}",
                                                                          f"{VALIDATION_LABEL}.api.{domain}"]},
             "ForAllValues:StringEquals": dict(actions, **{"route53:ChangeResourceRecordSetsRecordTypes": ["CNAME"]})})
        add("ReadZone", ["route53:GetHostedZone", "route53:ListResourceRecordSets"], zone, {})
        add("ReadChanges", ["route53:GetChange"], ["arn:aws:route53:::change/*"], {})
    elif component == "apps-firewall":
        # CloudFront's firewalls are global resources in us-east-1. Attaching one is an
        # UpdateDistribution, which the cloudfront component limits to owned ones.
        edge = {"aws:RequestedRegion": EDGE_REGION}
        waf = f"arn:aws:wafv2:{EDGE_REGION}:{account}:global/"
        firewall = [waf + f"webacl/{name}-apps/*"]
        add("CreateAppsFirewall", ["wafv2:CreateWebACL", "wafv2:TagResource"], firewall,
            {"StringEquals": dict(edge, **request())})
        add("UseManagedRulesForApps", ["wafv2:CreateWebACL", "wafv2:UpdateWebACL"], [waf + "managedruleset/*"],
            {"StringEquals": edge})
        # By exact name: WAFv2 supplies no aws:ResourceTag for these (see installer-ingress-policy.py).
        add("ManageAppsFirewall",
            ["wafv2:GetWebACL", "wafv2:UpdateWebACL", "wafv2:DeleteWebACL", "wafv2:ListTagsForResource",
             "wafv2:TagResource", "wafv2:UntagResource"], firewall, {"StringEquals": edge})
        guard_tags("AppsFirewall", "wafv2:TagResource", "wafv2:UntagResource", firewall)
    elif component == "api-entry":
        if api_entry == "cloudfront":
            # CloudFront's private connections to the server, the function that answers
            # unknown paths, and the API's optional firewall. The cloudfront component
            # already covers creating functions, and owned distributions.
            edge = {"aws:RequestedRegion": EDGE_REGION}
            base = f"arn:aws:cloudfront::{account}:"
            function, origins = base + f"function/{name}-api-not-found", base + "vpcorigin/*"
            waf = f"arn:aws:wafv2:{EDGE_REGION}:{account}:global/"
            firewall = [waf + f"webacl/{name}-api/*"]
            add("CreateVpcOrigins", ["cloudfront:CreateVpcOrigin"], ["*"], {"StringEquals": dict(edge, **request())})
            add("TagNewApiEdgeResources", ["cloudfront:TagResource"], [function, origins],
                {"StringEquals": dict(edge, **request())})
            add("ManageOwnedVpcOrigins",
                ["cloudfront:GetVpcOrigin", "cloudfront:UpdateVpcOrigin", "cloudfront:DeleteVpcOrigin"], [origins],
                {"StringEquals": dict(edge, **owned())})
            add("ManageOwnedApiFunction",
                ["cloudfront:DescribeFunction", "cloudfront:GetFunction", "cloudfront:UpdateFunction",
                 "cloudfront:PublishFunction", "cloudfront:DeleteFunction"], [function],
                {"StringEquals": dict(edge, **owned())})
            add("UpdateOwnedApiEdgeTags",
                ["cloudfront:ListTagsForResource", "cloudfront:TagResource", "cloudfront:UntagResource"],
                [function, origins], {"StringEquals": dict(edge, **owned())})
            guard_tags("ApiEdge", "cloudfront:TagResource", "cloudfront:UntagResource", [function, origins])
            add("CreateApiFirewall", ["wafv2:CreateWebACL", "wafv2:TagResource"], firewall,
                {"StringEquals": dict(edge, **request())})
            add("UseManagedRulesForApi", ["wafv2:CreateWebACL", "wafv2:UpdateWebACL"], [waf + "managedruleset/*"],
                {"StringEquals": edge})
            # By exact name, as for the apps' firewall.
            add("ManageApiFirewall",
                ["wafv2:GetWebACL", "wafv2:UpdateWebACL", "wafv2:DeleteWebACL", "wafv2:ListTagsForResource",
                 "wafv2:TagResource", "wafv2:UntagResource"], firewall, {"StringEquals": edge})
            guard_tags("ApiFirewall", "wafv2:TagResource", "wafv2:UntagResource", firewall)
    else:
        edge = {"aws:RequestedRegion": EDGE_REGION}
        base = f"arn:aws:cloudfront::{account}:"
        function = base + f"function/{name}-route"
        tagged = [base + "distribution/*", function, base + "key-value-store/*"]
        add("CreateTaggedEdgeResources",
            ["cloudfront:CreateDistribution", "cloudfront:CreateFunction", "cloudfront:CreateKeyValueStore"], ["*"],
            {"StringEquals": dict(edge, **request())})
        add("TagNewEdgeResources", ["cloudfront:TagResource"], tagged, {"StringEquals": dict(edge, **request())})
        add("ManageOwnedDistribution",
            ["cloudfront:GetDistribution", "cloudfront:GetDistributionConfig", "cloudfront:UpdateDistribution",
             "cloudfront:DeleteDistribution"], [base + "distribution/*"], {"StringEquals": dict(edge, **owned())})
        add("ManageOwnedRouteFunction",
            ["cloudfront:DescribeFunction", "cloudfront:GetFunction", "cloudfront:UpdateFunction",
             "cloudfront:PublishFunction", "cloudfront:DeleteFunction"], [function], {"StringEquals": dict(edge, **owned())})
        add("ManageOwnedRouteStore",
            ["cloudfront:DescribeKeyValueStore", "cloudfront:UpdateKeyValueStore", "cloudfront:DeleteKeyValueStore"],
            [base + "key-value-store/*"], {"StringEquals": dict(edge, **owned())})
        add("UpdateOwnedEdgeTags", ["cloudfront:ListTagsForResource", "cloudfront:TagResource", "cloudfront:UntagResource"],
            tagged, {"StringEquals": dict(edge, **owned())})
        # Cache and origin-request policies cannot be tagged and have ID ARNs:
        # creation is unscoped; changes need the reviewed IDs once they exist.
        add("CreateEdgePolicies", ["cloudfront:CreateCachePolicy", "cloudfront:CreateOriginRequestPolicy"], ["*"],
            {"StringEquals": edge})
        add("ReadCachePolicies", ["cloudfront:GetCachePolicy"], [base + "cache-policy/*"], {"StringEquals": edge})
        add("ReadOriginRequestPolicies", ["cloudfront:GetOriginRequestPolicy"], [base + "origin-request-policy/*"],
            {"StringEquals": edge})
        if cache_policy_id:
            add("ManageCachePolicy", ["cloudfront:UpdateCachePolicy", "cloudfront:DeleteCachePolicy"],
                [base + f"cache-policy/{cache_policy_id}"], {"StringEquals": edge})
        if origin_request_policy_id:
            add("ManageOriginRequestPolicy", ["cloudfront:UpdateOriginRequestPolicy", "cloudfront:DeleteOriginRequestPolicy"],
                [base + f"origin-request-policy/{origin_request_policy_id}"], {"StringEquals": edge})
        guard_tags("Edge", "cloudfront:TagResource", "cloudfront:UntagResource", tagged)
    document = {"Version": "2012-10-17", "Statement": statements}
    if len(json.dumps(document, separators=(",", ":"))) > 6144:
        raise ValueError("component exceeds managed-policy size limit")
    return document


def simulate(documents, account, region, prefix, environment, domain, zone_id, cache_policy_id="",
             origin_request_policy_id="", api_entry="load-balancer"):
    name = f"{prefix}-{environment}"
    tagged = {f"aws:RequestTag/{OWNER}": name}
    owned = {f"aws:ResourceTag/{OWNER}": name}
    home_cert = f"arn:aws:acm:{region}:{account}:certificate/00000000-0000-0000-0000-000000000000"
    edge = {"aws:RequestedRegion": EDGE_REGION}
    zone = f"arn:aws:route53:::hostedzone/{zone_id}"
    other_zone = "arn:aws:route53:::hostedzone/ZOTHERZONE0000"
    cf = f"arn:aws:cloudfront::{account}:"
    validation = "_" + "0123456789abcdef" * 2

    def records(names, types, actions=("UPSERT",)):
        return {"route53:ChangeResourceRecordSetsNormalizedRecordNames": list(names),
                "route53:ChangeResourceRecordSetsRecordTypes": list(types),
                "route53:ChangeResourceRecordSetsActions": list(actions)}

    request = dict(tagged, **{"acm:ValidationMethod": "DNS", "aws:RequestedRegion": region})
    cases = [
        ("request-api-certificate", "acm:RequestCertificate", "*", dict(request, **{"acm:DomainNames": [f"api.{domain}"]}), "allowed"),
        ("request-edge-certificate", "acm:RequestCertificate", "*",
         dict(request, **{"acm:DomainNames": [f"*.{domain}"], "aws:RequestedRegion": EDGE_REGION}), "allowed"),
        ("reject-other-domain-certificate", "acm:RequestCertificate", "*",
         dict(request, **{"acm:DomainNames": [f"api.{domain}", "example.org"]}), "implicitDeny"),
        ("reject-concrete-subdomain-certificate", "acm:RequestCertificate", "*",
         dict(request, **{"acm:DomainNames": [f"x.{domain}"]}), "implicitDeny"),
        ("reject-email-validation", "acm:RequestCertificate", "*",
         dict(request, **{"acm:DomainNames": [f"api.{domain}"], "acm:ValidationMethod": "EMAIL"}), "implicitDeny"),
        ("reject-private-ca-certificate", "acm:RequestCertificate", "*",
         dict(request, **{"acm:DomainNames": [f"api.{domain}"],
                          "acm:CertificateAuthority": f"arn:aws:acm-pca:{region}:{account}:certificate-authority/x"}),
         "implicitDeny"),
        ("reject-untagged-certificate", "acm:RequestCertificate", "*",
         {"acm:ValidationMethod": "DNS", "aws:RequestedRegion": region, "acm:DomainNames": [f"api.{domain}"]},
         "implicitDeny"),
        ("tag-new-certificate", "acm:AddTagsToCertificate", home_cert, tagged, "allowed"),
        ("delete-owned-certificate", "acm:DeleteCertificate", home_cert, owned, "allowed"),
        ("reject-unowned-certificate-delete", "acm:DeleteCertificate", home_cert, {}, "implicitDeny"),
        ("reject-certificate-ownership-change", "acm:AddTagsToCertificate", home_cert,
         dict(owned, **{f"aws:RequestTag/{OWNER}": "other"}), "explicitDeny"),
        ("reject-certificate-export", "acm:ExportCertificate", home_cert, owned, "implicitDeny"),
        ("upsert-wildcard-alias", "route53:ChangeResourceRecordSets", zone,
         records([f"\\052.{domain}"], ["A"]), "allowed"),
        ("upsert-api-alias", "route53:ChangeResourceRecordSets", zone, records([f"api.{domain}"], ["AAAA"]), "allowed"),
        ("upsert-validation-record", "route53:ChangeResourceRecordSets", zone,
         records([f"{validation}.api.{domain}"], ["CNAME"], ("CREATE",)), "allowed"),
        ("reject-acme-challenge", "route53:ChangeResourceRecordSets", zone,
         records([f"_acme-challenge.{domain}"], ["CNAME"]), "implicitDeny"),
        ("reject-apex-record", "route53:ChangeResourceRecordSets", zone, records([domain], ["A"]), "implicitDeny"),
        ("reject-mx-record", "route53:ChangeResourceRecordSets", zone, records([f"api.{domain}"], ["MX"]), "implicitDeny"),
        ("reject-alias-as-cname", "route53:ChangeResourceRecordSets", zone,
         records([f"api.{domain}"], ["CNAME"]), "implicitDeny"),
        ("reject-other-zone", "route53:ChangeResourceRecordSets", other_zone,
         records([f"api.{domain}"], ["A"]), "implicitDeny"),
        ("reject-zone-deletion", "route53:DeleteHostedZone", zone, {}, "implicitDeny"),
        ("read-zone", "route53:ListResourceRecordSets", zone, {}, "allowed"),
        ("create-tagged-distribution", "cloudfront:CreateDistribution", "*", dict(edge, **tagged), "allowed"),
        ("reject-untagged-function", "cloudfront:CreateFunction", "*", edge, "implicitDeny"),
        ("update-owned-distribution", "cloudfront:UpdateDistribution", cf + "distribution/E2EXAMPLE",
         dict(edge, **owned), "allowed"),
        ("reject-unowned-distribution", "cloudfront:UpdateDistribution", cf + "distribution/E2EXAMPLE", edge,
         "implicitDeny"),
        ("publish-route-function", "cloudfront:PublishFunction", cf + f"function/{name}-route", dict(edge, **owned),
         "allowed"),
        ("reject-other-function", "cloudfront:UpdateFunction", cf + "function/other", dict(edge, **owned), "implicitDeny"),
        ("create-cache-policy", "cloudfront:CreateCachePolicy", "*", edge, "allowed"),
        ("reject-edge-ownership-removal", "cloudfront:UntagResource", cf + "distribution/E2EXAMPLE",
         dict(edge, **owned, **{"aws:TagKeys": [OWNER]}), "explicitDeny"),
        ("reject-invalidation", "cloudfront:CreateInvalidation", cf + "distribution/E2EXAMPLE", dict(edge, **owned),
         "implicitDeny"),
    ]
    firewall = f"arn:aws:wafv2:{EDGE_REGION}:{account}:global/webacl/{name}-apps/0123456789abcdef"
    cases.extend([
        ("create-apps-firewall", "wafv2:CreateWebACL", firewall, dict(edge, **tagged), "allowed"),
        ("reject-untagged-apps-firewall", "wafv2:CreateWebACL", firewall, edge, "implicitDeny"),
        ("use-managed-rules-for-apps", "wafv2:UpdateWebACL",
         f"arn:aws:wafv2:{EDGE_REGION}:{account}:global/managedruleset/AWSManagedRulesKnownBadInputsRuleSet/abc", edge, "allowed"),
        ("delete-apps-firewall", "wafv2:DeleteWebACL", firewall, edge, "allowed"),
        ("reject-other-global-firewall", "wafv2:UpdateWebACL", firewall.replace(f"{name}-apps", "other"), edge, "implicitDeny"),
        ("reject-apps-firewall-logging", "wafv2:PutLoggingConfiguration", firewall, edge, "implicitDeny"),
        ("reject-apps-firewall-ownership-removal", "wafv2:UntagResource", firewall,
         dict(edge, **{"aws:TagKeys": [OWNER]}), "explicitDeny"),
    ])
    # Allowed only where CloudFront is the API's entry.
    chosen = "allowed" if api_entry == "cloudfront" else "implicitDeny"
    origin, api_firewall = cf + "vpcorigin/vo_EXAMPLE", firewall.replace(f"{name}-apps", f"{name}-api")
    cases.extend([
        ("create-vpc-origin", "cloudfront:CreateVpcOrigin", "*", dict(edge, **tagged), chosen),
        ("reject-untagged-vpc-origin", "cloudfront:CreateVpcOrigin", "*", edge, "implicitDeny"),
        ("tag-new-vpc-origin", "cloudfront:TagResource", origin, dict(edge, **tagged), chosen),
        ("delete-owned-vpc-origin", "cloudfront:DeleteVpcOrigin", origin, dict(edge, **owned), chosen),
        ("reject-unowned-vpc-origin", "cloudfront:UpdateVpcOrigin", origin, edge, "implicitDeny"),
        ("publish-api-function", "cloudfront:PublishFunction", cf + f"function/{name}-api-not-found",
         dict(edge, **owned), chosen),
        ("create-api-firewall", "wafv2:CreateWebACL", api_firewall, dict(edge, **tagged), chosen),
        ("delete-api-firewall", "wafv2:DeleteWebACL", api_firewall, edge, chosen),
        ("reject-api-firewall-logging", "wafv2:PutLoggingConfiguration", api_firewall, edge, "implicitDeny"),
    ])
    if api_entry == "cloudfront":
        cases.append(("reject-vpc-origin-ownership-removal", "cloudfront:UntagResource", origin,
                      dict(edge, **owned, **{"aws:TagKeys": [OWNER]}), "explicitDeny"))
    other_policy = cf + "cache-policy/11111111-1111-1111-1111-111111111111"
    cases.append(("reject-unlisted-cache-policy-update", "cloudfront:UpdateCachePolicy", other_policy, edge, "implicitDeny"))
    if cache_policy_id:
        cases.append(("update-reviewed-cache-policy", "cloudfront:UpdateCachePolicy",
                      cf + f"cache-policy/{cache_policy_id}", edge, "allowed"))
    results = []
    for label, action, resource, context, expected in cases:
        request_json = {"PolicyInputList": [json.dumps(d) for d in documents], "ActionNames": [action],
                        "ResourceArns": [resource], "ContextEntries": [
                            {"ContextKeyName": k, "ContextKeyValues": v if isinstance(v, list) else [v],
                             "ContextKeyType": "stringList" if isinstance(v, list) else "string"}
                            for k, v in context.items()]}
        result = subprocess.run(["aws", "iam", "simulate-custom-policy", "--cli-input-json", json.dumps(request_json),
                                 "--region", "us-east-1", "--output", "json", "--no-cli-pager"],
                                capture_output=True, text=True, timeout=60, check=True)
        evaluations = json.loads(result.stdout)["EvaluationResults"]
        if len(evaluations) != 1:
            raise RuntimeError(f"{label}: unexpected simulator response")
        actual = evaluations[0]["EvalDecision"]
        results.append({"case": label, "expected": expected, "actual": actual})
        if actual != expected:
            raise RuntimeError(f"{label}: expected {expected}, got {actual}")
    return {"scope": "IAM simulation with synthetic context; no certificates, records or distributions created",
            "results": results}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--account-id", required=True)
    parser.add_argument("--region", required=True)
    parser.add_argument("--name-prefix", default="app2it")
    parser.add_argument("--environment", required=True)
    parser.add_argument("--app-domain", required=True, help="Terraform app_domain, lowercase, no trailing dot")
    parser.add_argument("--hosted-zone-id", required=True, help="Terraform app_hosted_zone_id")
    parser.add_argument("--cache-policy-id", default="", help="existing installation cache policy, to allow changes")
    parser.add_argument("--origin-request-policy-id", default="", help="existing origin request policy, to allow changes")
    parser.add_argument("--api-entry", choices=ENTRIES, default="load-balancer", help="Terraform api_entry")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--component", choices=COMPONENTS)
    mode.add_argument("--simulate", action="store_true")
    args = parser.parse_args()
    values = (args.account_id, args.region, args.name_prefix, args.environment)
    extra = (args.app_domain, args.hosted_zone_id, args.cache_policy_id, args.origin_request_policy_id,
             args.api_entry)
    try:
        document = (simulate([generate(*values, c, *extra) for c in COMPONENTS], *values, *extra)
                    if args.simulate else generate(*values, args.component, *extra))
        print(json.dumps(document, indent=2))
    except ValueError as error:
        parser.error(str(error))
    except (subprocess.SubprocessError, RuntimeError) as error:
        parser.exit(1, f"Simulation failed: {error}\n")
