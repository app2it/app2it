#!/usr/bin/env python3
"""Generate the load balancer, WAF and audit log components of the installer identity grant.

Generation is offline. --simulate uses only the read-only IAM policy simulator.
Audit log deletion and key removal are intentionally absent. This does not
constitute a full installer policy.
"""
import argparse
import json
import re
import subprocess

COMPONENTS = ("load-balancer-create", "load-balancer-manage", "waf-logs")
ENTRIES = ("load-balancer", "cloudfront")  # Terraform api_entry
OWNER = "app2it:installation"
TARGET_GROUPS = ("api", "git")
TLS_POLICY = "ELBSecurityPolicy-TLS13-1-2-2021-06"
ELB_CREATES = ["CreateLoadBalancer", "CreateTargetGroup", "CreateListener", "CreateRule"]
# Load balancer refresh calls with no resource-level authorization.
ELB_READS = ["DescribeLoadBalancers", "DescribeLoadBalancerAttributes", "DescribeTargetGroups",
             "DescribeTargetGroupAttributes", "DescribeTargetHealth", "DescribeListeners", "DescribeListenerAttributes",
             "DescribeRules", "DescribeTags", "DescribeCapacityReservation"]


def validate(account, region, prefix, environment, data_kms_key_arn="", data_kms_key_alias=""):
    if not re.fullmatch(r"[0-9]{12}", account):
        raise ValueError("account must be twelve digits")
    if not re.fullmatch(r"[a-z]{2}-[a-z]+(?:-[a-z]+)?-[0-9]+", region) or region.startswith(("cn-", "us-gov-", "us-iso")):
        raise ValueError("region must be a commercial AWS region name")
    if not all(re.fullmatch(r"[a-z0-9-]+", v) for v in (prefix, environment)):
        raise ValueError("prefix/environment must contain only a-z, 0-9 and -")
    if len(f"{prefix}-{environment}") > 23:
        raise ValueError("combined prefix/environment must be at most 23 characters")
    if data_kms_key_arn and not re.fullmatch(rf"arn:aws:kms:{re.escape(region)}:[0-9]{{12}}:key/[0-9a-f-]{{36}}", data_kms_key_arn):
        raise ValueError("data KMS key must be an exact key ARN in the installation region")
    if data_kms_key_alias:
        if data_kms_key_arn:
            raise ValueError("set either data_kms_key_arn or data_kms_key_alias, not both")
        if data_kms_key_alias != f"alias/{prefix}-{environment}-data":
            raise ValueError(f"data KMS key alias must be alias/{prefix}-{environment}-data")


def resources(account, region, name):
    elb = f"arn:aws:elasticloadbalancing:{region}:{account}:"
    return {
        "loadbalancer": elb + f"loadbalancer/app/{name}-api/*",
        "targetgroups": [elb + f"targetgroup/{name}-{g}/*" for g in TARGET_GROUPS],
        "listener": elb + f"listener/app/{name}-api/*",
        "rule": elb + f"listener-rule/app/{name}-api/*",
        "webacl": f"arn:aws:wafv2:{region}:{account}:regional/webacl/{name}-api/*",
        "managed": f"arn:aws:wafv2:{region}:{account}:regional/managedruleset/*",
        "loggroup": f"arn:aws:logs:{region}:{account}:log-group:/{name}/audit",
    }


def generate(account, region, prefix, environment, component, data_kms_key_arn="", data_kms_key_alias="",
             api_entry="load-balancer"):
    validate(account, region, prefix, environment, data_kms_key_arn, data_kms_key_alias)
    if api_entry not in ENTRIES:
        raise ValueError("api_entry must be one of " + ", ".join(ENTRIES))
    if component not in COMPONENTS:
        raise ValueError("component must be one of " + ", ".join(COMPONENTS))
    name = f"{prefix}-{environment}"
    arn = resources(account, region, name)
    regional = {"aws:RequestedRegion": region}
    request = dict(regional, **{f"aws:RequestTag/{OWNER}": name})
    owned = dict(regional, **{f"aws:ResourceTag/{OWNER}": name})
    statements = []

    def add(sid, actions, resource_list, condition, effect="Allow"):
        statements.append({"Sid": sid, "Effect": effect, "Action": actions, "Resource": resource_list,
                           "Condition": condition})

    def guard_tags(label, tag, untag, resource_list):
        add(f"Prevent{label}OwnershipReplacement", [tag], resource_list,
            {"Null": {f"aws:RequestTag/{OWNER}": "false"}, "StringNotEquals": {f"aws:RequestTag/{OWNER}": name}}, "Deny")
        add(f"Prevent{label}OwnershipRemoval", [untag], resource_list,
            {"ForAnyValue:StringEquals": {"aws:TagKeys": [OWNER]}}, "Deny")

    everything = [arn["loadbalancer"], *arn["targetgroups"], arn["listener"], arn["rule"]]
    if component != "waf-logs" and api_entry == "cloudfront":
        pass  # no load balancer to manage
    elif component == "load-balancer-create":
        add("CreateLoadBalancer", ["elasticloadbalancing:CreateLoadBalancer"], [arn["loadbalancer"]],
            # Terraform omits Scheme for the internet-facing default (AWS acceptance).
            {"StringEquals": request, "StringEqualsIfExists": {"elasticloadbalancing:Scheme": "internet-facing"}})
        add("CreateTargetGroups", ["elasticloadbalancing:CreateTargetGroup"], arn["targetgroups"], {"StringEquals": request})
        # Listeners are authorized on their owned load balancer; HTTPS uses the reviewed TLS policy.
        # Both listener keys are multi-valued in the AWS reference.
        listener = dict(owned, **{f"aws:RequestTag/{OWNER}": name})
        add("CreateHttpRedirectListener", ["elasticloadbalancing:CreateListener"], [arn["loadbalancer"]],
            {"StringEquals": listener, "ForAllValues:StringEquals": {"elasticloadbalancing:ListenerProtocol": ["HTTP"]},
             "Null": {"elasticloadbalancing:ListenerProtocol": "false"}})
        add("CreateHttpsListener", ["elasticloadbalancing:CreateListener"], [arn["loadbalancer"]],
            {"StringEquals": listener,
             "ForAllValues:StringEquals": {"elasticloadbalancing:ListenerProtocol": ["HTTPS"],
                                           "elasticloadbalancing:SecurityPolicy": [TLS_POLICY]},
             "Null": {"elasticloadbalancing:ListenerProtocol": "false", "elasticloadbalancing:SecurityPolicy": "false"}})
        add("CreateRules", ["elasticloadbalancing:CreateRule"], [arn["listener"]],
            {"StringEquals": dict(owned, **{f"aws:RequestTag/{OWNER}": name})})
        add("TagOnCreate", ["elasticloadbalancing:AddTags"], everything,
            {"StringEquals": dict(request, **{"elasticloadbalancing:CreateAction": ELB_CREATES})})
    elif component == "load-balancer-manage":
        add("ManageOwnedLoadBalancer",
            ["elasticloadbalancing:ModifyLoadBalancerAttributes", "elasticloadbalancing:SetSecurityGroups",
             "elasticloadbalancing:SetSubnets", "elasticloadbalancing:DeleteLoadBalancer"],
            [arn["loadbalancer"]], {"StringEquals": owned})
        add("ManageOwnedTargetGroups",
            ["elasticloadbalancing:ModifyTargetGroup", "elasticloadbalancing:ModifyTargetGroupAttributes",
             "elasticloadbalancing:RegisterTargets", "elasticloadbalancing:DeregisterTargets",
             "elasticloadbalancing:DeleteTargetGroup"], arn["targetgroups"], {"StringEquals": owned})
        add("ManageOwnedListeners",
            ["elasticloadbalancing:ModifyListenerAttributes", "elasticloadbalancing:DeleteListener"],
            [arn["listener"]], {"StringEquals": owned})
        add("ModifyOwnedListeners", ["elasticloadbalancing:ModifyListener"], [arn["listener"]],
            {"StringEquals": owned, "ForAllValues:StringEquals": {"elasticloadbalancing:ListenerProtocol": ["HTTP", "HTTPS"],
                                                                  "elasticloadbalancing:SecurityPolicy": [TLS_POLICY]}})
        add("ManageOwnedRules", ["elasticloadbalancing:ModifyRule", "elasticloadbalancing:DeleteRule"], [arn["rule"]],
            {"StringEquals": owned})
        add("UpdateOwnedTags", ["elasticloadbalancing:AddTags", "elasticloadbalancing:RemoveTags"], everything,
            {"StringEquals": owned})
        add("ReadLoadBalancing", ["elasticloadbalancing:" + a for a in ELB_READS], ["*"], {"StringEquals": regional})
        guard_tags("LoadBalancer", "elasticloadbalancing:AddTags", "elasticloadbalancing:RemoveTags", everything)
    else:
        if api_entry == "load-balancer":
            add("CreateWebAcl", ["wafv2:CreateWebACL", "wafv2:TagResource"], [arn["webacl"]], {"StringEquals": request})
            # AWS managed rule groups are referenced, not owned or tagged.
            add("UseManagedRuleGroups", ["wafv2:CreateWebACL", "wafv2:UpdateWebACL"], [arn["managed"]],
                {"StringEquals": regional})
            # WAFv2 does not supply aws:ResourceTag for these calls on a tagged ACL (AWS
            # acceptance); the exact installation ACL name scopes them instead.
            add("ManageWebAcl",
                ["wafv2:GetWebACL", "wafv2:UpdateWebACL", "wafv2:DeleteWebACL", "wafv2:ListTagsForResource",
                 "wafv2:TagResource", "wafv2:UntagResource", "wafv2:AssociateWebACL", "wafv2:GetWebACLForResource"],
                [arn["webacl"]], {"StringEquals": regional})
            add("AssociateApiLoadBalancer",
                ["wafv2:AssociateWebACL", "wafv2:DisassociateWebACL", "wafv2:GetWebACLForResource"],
                [arn["loadbalancer"]], {"StringEquals": regional})
            # The association refresh is authorized against an unspecified ACL as well (AWS acceptance).
            add("ReadLoadBalancerWebAcl", ["wafv2:GetWebACLForResource"],
                [f"arn:aws:wafv2:{region}:{account}:regional/webacl/*/*"], {"StringEquals": regional})
            add("SetLoadBalancerWebAcl", ["elasticloadbalancing:SetWebAcl", "wafv2:ListWebACLs"], ["*"],
                {"StringEquals": regional})
            guard_tags("WebAcl", "wafv2:TagResource", "wafv2:UntagResource", [arn["webacl"]])
        groups = [arn["loggroup"], arn["loggroup"] + ":*"]
        add("CreateAuditLogGroup", ["logs:CreateLogGroup", "logs:TagResource"], groups, {"StringEquals": request})
        if data_kms_key_arn or data_kms_key_alias:
            # CloudWatch Logs requires the caller to describe a log group's key (AWS acceptance).
            via = dict(regional, **{"kms:ViaService": f"logs.{region}.amazonaws.com"})
            if data_kms_key_arn:
                add("DescribeAuditLogKey", ["kms:DescribeKey"], [data_kms_key_arn], {"StringEquals": via})
            else:
                # The bootstrap creates the key with this fixed alias; kms:DescribeKey
                # supports kms:ResourceAliases, so the grant can name the key before it exists.
                add("DescribeAuditLogKey", ["kms:DescribeKey"], [f"arn:aws:kms:{region}:{account}:key/*"],
                    {"StringEquals": via, "ForAnyValue:StringEquals": {"kms:ResourceAliases": data_kms_key_alias}})
        # CloudWatch Logs does not supply aws:ResourceTag for these calls (AWS
        # acceptance); the exact installation log-group name scopes them.
        add("ManageAuditLogGroup",
            ["logs:PutRetentionPolicy", "logs:DeleteRetentionPolicy", "logs:AssociateKmsKey", "logs:ListTagsForResource",
             "logs:TagResource", "logs:UntagResource"], groups, {"StringEquals": regional})
        add("DescribeLogGroups", ["logs:DescribeLogGroups"], ["*"], {"StringEquals": regional})
        guard_tags("LogGroup", "logs:TagResource", "logs:UntagResource", groups)
    document = {"Version": "2012-10-17", "Statement": statements}
    if len(json.dumps(document, separators=(",", ":"))) > 6144:
        raise ValueError("component exceeds managed-policy size limit")
    return document


def simulate(documents, account, region, prefix, environment, data_kms_key_arn="", data_kms_key_alias="",
             api_entry="load-balancer"):
    name = f"{prefix}-{environment}"
    arn = {k: v if isinstance(v, str) else v[0] for k, v in resources(account, region, name).items()}
    concrete = {k: v.replace("/*", "/0123456789abcdef") for k, v in arn.items()}
    concrete["listener"] = arn["listener"].replace("/*", "/0123456789abcdef/fedcba9876543210")
    concrete["rule"] = arn["rule"].replace("/*", "/0123456789abcdef/fedcba9876543210/0011223344556677")
    concrete["managed"] = arn["managed"].replace("/*", "/AWSManagedRulesAmazonIpReputationList/abc")
    regional = {"aws:RequestedRegion": region}
    tagged = dict(regional, **{f"aws:RequestTag/{OWNER}": name})
    owned = dict(regional, **{f"aws:ResourceTag/{OWNER}": name})
    both = dict(owned, **{f"aws:RequestTag/{OWNER}": name})
    other_lb = concrete["loadbalancer"].replace(f"{name}-api", "other")
    elb = "elasticloadbalancing:"
    cases = [
        ("create-lb", elb + "CreateLoadBalancer", concrete["loadbalancer"],
         dict(tagged, **{"elasticloadbalancing:Scheme": "internet-facing"}), "allowed"),
        ("create-lb-default-scheme", elb + "CreateLoadBalancer", concrete["loadbalancer"], tagged, "allowed"),
        ("reject-internal-lb", elb + "CreateLoadBalancer", concrete["loadbalancer"],
         dict(tagged, **{"elasticloadbalancing:Scheme": "internal"}), "implicitDeny"),
        ("reject-untagged-lb", elb + "CreateLoadBalancer", concrete["loadbalancer"],
         dict(regional, **{"elasticloadbalancing:Scheme": "internet-facing"}), "implicitDeny"),
        ("reject-other-lb", elb + "CreateLoadBalancer", other_lb,
         dict(tagged, **{"elasticloadbalancing:Scheme": "internet-facing"}), "implicitDeny"),
        ("create-target-group", elb + "CreateTargetGroup", concrete["targetgroups"], tagged, "allowed"),
        ("create-https-listener", elb + "CreateListener", concrete["loadbalancer"],
         dict(both, **{"elasticloadbalancing:ListenerProtocol": ["HTTPS"], "elasticloadbalancing:SecurityPolicy": [TLS_POLICY]}),
         "allowed"),
        ("reject-weak-tls-listener", elb + "CreateListener", concrete["loadbalancer"],
         dict(both, **{"elasticloadbalancing:ListenerProtocol": ["HTTPS"],
                       "elasticloadbalancing:SecurityPolicy": ["ELBSecurityPolicy-2016-08"]}), "implicitDeny"),
        ("reject-https-without-policy", elb + "CreateListener", concrete["loadbalancer"],
         dict(both, **{"elasticloadbalancing:ListenerProtocol": ["HTTPS"]}), "implicitDeny"),
        ("create-http-listener", elb + "CreateListener", concrete["loadbalancer"],
         dict(both, **{"elasticloadbalancing:ListenerProtocol": ["HTTP"]}), "allowed"),
        ("reject-listener-on-unowned-lb", elb + "CreateListener", concrete["loadbalancer"],
         dict(tagged, **{"elasticloadbalancing:ListenerProtocol": ["HTTP"]}), "implicitDeny"),
        ("create-rule", elb + "CreateRule", concrete["listener"], both, "allowed"),
        ("tag-on-create", elb + "AddTags", concrete["targetgroups"],
         dict(tagged, **{"elasticloadbalancing:CreateAction": "CreateTargetGroup"}), "allowed"),
        ("reject-tag-adoption", elb + "AddTags", concrete["targetgroups"], tagged, "implicitDeny"),
        ("reject-elb-ownership-removal", elb + "RemoveTags", concrete["loadbalancer"],
         dict(owned, **{"aws:TagKeys": [OWNER]}), "explicitDeny"),
        ("register-owned-targets", elb + "RegisterTargets", concrete["targetgroups"], owned, "allowed"),
        ("reject-unowned-targets", elb + "RegisterTargets", concrete["targetgroups"], regional, "implicitDeny"),
        ("modify-rule", elb + "ModifyRule", concrete["rule"], owned, "allowed"),
        ("reject-weak-listener-change", elb + "ModifyListener", concrete["listener"],
         dict(owned, **{"elasticloadbalancing:SecurityPolicy": ["ELBSecurityPolicy-2016-08"]}), "implicitDeny"),
        ("modify-listener-default-action", elb + "ModifyListener", concrete["listener"], owned, "allowed"),
        ("read-load-balancers", elb + "DescribeLoadBalancers", "*", regional, "allowed"),
        ("create-web-acl", "wafv2:CreateWebACL", concrete["webacl"], tagged, "allowed"),
        ("reference-managed-rules", "wafv2:CreateWebACL", concrete["managed"], regional, "allowed"),
        ("reject-untagged-web-acl", "wafv2:CreateWebACL", concrete["webacl"], regional, "implicitDeny"),
        ("associate-owned-acl", "wafv2:AssociateWebACL", concrete["webacl"], owned, "allowed"),
        ("associate-api-lb", "wafv2:AssociateWebACL", concrete["loadbalancer"], regional, "allowed"),
        ("reject-other-lb-association", "wafv2:DisassociateWebACL", other_lb, regional, "implicitDeny"),
        ("reject-waf-logging", "wafv2:PutLoggingConfiguration", concrete["webacl"], owned, "implicitDeny"),
        ("create-audit-log-group", "logs:CreateLogGroup", arn["loggroup"], tagged, "allowed"),
        ("reject-other-log-group", "logs:CreateLogGroup", arn["loggroup"].replace("/audit", "/other"), tagged, "implicitDeny"),
        ("set-audit-retention", "logs:PutRetentionPolicy", arn["loggroup"], owned, "allowed"),
        ("reject-audit-deletion", "logs:DeleteLogGroup", arn["loggroup"], owned, "implicitDeny"),
        ("reject-audit-key-removal", "logs:DisassociateKmsKey", arn["loggroup"], owned, "implicitDeny"),
        ("reject-audit-reads", "logs:GetLogEvents", arn["loggroup"] + ":log-stream:x", owned, "implicitDeny"),
        ("reject-log-ownership-change", "logs:TagResource", arn["loggroup"],
         dict(owned, **{f"aws:RequestTag/{OWNER}": "other"}), "explicitDeny"),
    ]
    if api_entry == "cloudfront":
        # The same requests must all fail, but for the audit log's.
        cases = [(label, action, resource, context, expected if action.startswith("logs:") else "implicitDeny")
                 for label, action, resource, context, expected in cases]
    if data_kms_key_arn:
        via = dict(regional, **{"kms:ViaService": f"logs.{region}.amazonaws.com"})
        cases.extend([
            ("describe-log-key-via-logs", "kms:DescribeKey", data_kms_key_arn, via, "allowed"),
            ("reject-direct-log-key-describe", "kms:DescribeKey", data_kms_key_arn, regional, "implicitDeny"),
            ("reject-log-key-decrypt", "kms:Decrypt", data_kms_key_arn, via, "implicitDeny"),
        ])
    if data_kms_key_alias:
        key = f"arn:aws:kms:{region}:{account}:key/00000000-0000-0000-0000-00000000da7a"
        via = dict(regional, **{"kms:ViaService": f"logs.{region}.amazonaws.com", "kms:ResourceAliases": [data_kms_key_alias]})
        other = dict(via, **{"kms:ResourceAliases": ["alias/other"]})
        cases.extend([
            ("describe-aliased-log-key-via-logs", "kms:DescribeKey", key, via, "allowed"),
            ("reject-other-key-describe", "kms:DescribeKey", key, other, "implicitDeny"),
            ("reject-aliased-key-decrypt", "kms:Decrypt", key, via, "implicitDeny"),
            ("reject-direct-aliased-key-describe", "kms:DescribeKey", key,
             dict(regional, **{"kms:ResourceAliases": [data_kms_key_alias]}), "implicitDeny"),
            ("reject-unaliased-key-describe", "kms:DescribeKey", key,
             dict(regional, **{"kms:ViaService": f"logs.{region}.amazonaws.com"}), "implicitDeny"),
        ])
    results = []
    for label, action, resource, context, expected in cases:
        request = {"PolicyInputList": [json.dumps(d) for d in documents], "ActionNames": [action],
                   "ResourceArns": [resource], "ContextEntries": [
                       {"ContextKeyName": k, "ContextKeyValues": v if isinstance(v, list) else [v],
                        "ContextKeyType": "stringList" if isinstance(v, list) else "string"}
                       for k, v in context.items()]}
        result = subprocess.run(["aws", "iam", "simulate-custom-policy", "--cli-input-json", json.dumps(request),
                                 "--region", "us-east-1", "--output", "json", "--no-cli-pager"],
                                capture_output=True, text=True, timeout=60, check=True)
        evaluations = json.loads(result.stdout)["EvaluationResults"]
        if len(evaluations) != 1:
            raise RuntimeError(f"{label}: unexpected simulator response")
        actual = evaluations[0]["EvalDecision"]
        results.append({"case": label, "expected": expected, "actual": actual})
        if actual != expected:
            raise RuntimeError(f"{label}: expected {expected}, got {actual}")
    return {"scope": "IAM simulation with synthetic context; no load balancers, ACLs or log groups created",
            "results": results}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--account-id", required=True)
    parser.add_argument("--region", required=True)
    parser.add_argument("--name-prefix", default="app2it")
    parser.add_argument("--environment", required=True)
    parser.add_argument("--data-kms-key-arn", default="", help="customer data key (Terraform data_kms_key_arn), if set")
    parser.add_argument("--data-kms-key-alias", default="", help="customer data key alias (Terraform bootstrap), if set")
    parser.add_argument("--api-entry", choices=ENTRIES, default="load-balancer", help="Terraform api_entry")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--component", choices=COMPONENTS)
    mode.add_argument("--simulate", action="store_true")
    args = parser.parse_args()
    values = (args.account_id, args.region, args.name_prefix, args.environment)
    try:
        key, alias = args.data_kms_key_arn, args.data_kms_key_alias
        extra = (key, alias, args.api_entry)
        document = (simulate([generate(*values, c, *extra) for c in COMPONENTS], *values, *extra)
                    if args.simulate else generate(*values, args.component, *extra))
        print(json.dumps(document, indent=2))
    except ValueError as error:
        parser.error(str(error))
    except (subprocess.SubprocessError, RuntimeError) as error:
        parser.exit(1, f"Simulation failed: {error}\n")
