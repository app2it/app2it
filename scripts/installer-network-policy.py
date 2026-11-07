#!/usr/bin/env python3
"""Generate the EC2 network components of the installer identity grant.

Generation is offline. --simulate uses only the read-only IAM policy simulator.
This does not authorize EC2 instance launches or constitute a full installer policy.
"""
import argparse
import json
import re
import subprocess

# Pair each creation action ONLY with its new resource. Existing dependencies
# are authorized separately by their ownership tags, not by request tags.
CREATIONS = {
    "vpc": ["CreateVpc"], "subnet": ["CreateSubnet"],
    "security-group": ["CreateSecurityGroup"], "route-table": ["CreateRouteTable"],
    "internet-gateway": ["CreateInternetGateway"], "elastic-ip": ["AllocateAddress"],
    "natgateway": ["CreateNatGateway"], "vpc-endpoint": ["CreateVpcEndpoint"],
    "security-group-rule": ["AuthorizeSecurityGroupIngress", "AuthorizeSecurityGroupEgress"],
}
DEPENDENCIES = {
    "vpc": ["CreateSubnet", "CreateSecurityGroup", "CreateRouteTable", "CreateVpcEndpoint", "CreateNatGateway"],
    "subnet": ["CreateNatGateway", "CreateVpcEndpoint"],
    "elastic-ip": ["CreateNatGateway"],
    "security-group": ["CreateVpcEndpoint", "AuthorizeSecurityGroupIngress", "AuthorizeSecurityGroupEgress"],
    "route-table": ["CreateVpcEndpoint"],
}
MUTATIONS = {
    "vpc": ["DescribeVpcAttribute", "ModifyVpcAttribute", "AttachInternetGateway", "DetachInternetGateway", "DeleteVpc"],
    "subnet": ["ModifySubnetAttribute", "AssociateRouteTable", "DisassociateRouteTable",
               "ReplaceRouteTableAssociation", "ModifyVpcEndpoint", "DeleteSubnet"],
    "internet-gateway": ["AttachInternetGateway", "DetachInternetGateway", "DeleteInternetGateway"],
    "route-table": ["CreateRoute", "ReplaceRoute", "DeleteRoute", "AssociateRouteTable",
                    "DisassociateRouteTable", "ReplaceRouteTableAssociation", "ModifyVpcEndpoint", "DeleteRouteTable"],
    "security-group": ["RevokeSecurityGroupIngress", "RevokeSecurityGroupEgress", "ModifySecurityGroupRules",
                       "ModifyVpcEndpoint", "DeleteSecurityGroup"],
    "security-group-rule": ["ModifySecurityGroupRules"],
    "elastic-ip": ["ReleaseAddress"], "natgateway": ["DeleteNatGateway"],
    "vpc-endpoint": ["ModifyVpcEndpoint", "DeleteVpcEndpoints"],
}
READS = [
    "DescribeAvailabilityZones", "DescribeVpcs", "DescribeSubnets",
    "DescribeSecurityGroups", "DescribeSecurityGroupRules", "DescribeRouteTables",
    "DescribeInternetGateways", "DescribeAddresses", "DescribeAddressesAttribute",
    "DescribeNatGateways", "DescribeVpcEndpoints", "DescribeVpcEndpointServices",
    "DescribeNetworkInterfaces", "DescribeTags", "DescribeAccountAttributes",
    "DescribePrefixLists", "DescribeNetworkAcls", "DescribeDhcpOptions",
]


def generate(account, region, prefix, environment, component):
    if not re.fullmatch(r"[0-9]{12}", account):
        raise ValueError("account must be twelve digits")
    if not re.fullmatch(r"[a-z]{2}-[a-z]+(?:-[a-z]+)?-[0-9]+", region) or region.startswith(("cn-", "us-gov-", "us-iso")):
        raise ValueError("region must be a commercial AWS region name")
    if not all(re.fullmatch(r"[a-z0-9-]+", v) for v in (prefix, environment)):
        raise ValueError("prefix/environment must contain only a-z, 0-9 and -")
    name = f"{prefix}-{environment}"
    if len(name) > 23:
        raise ValueError("combined prefix/environment must be at most 23 characters")
    if component not in ("network-create", "network-manage", "network-tags"):
        raise ValueError("component must be network-create, network-manage or network-tags")
    base = f"arn:aws:ec2:{region}:{account}:"
    resources = [base + kind + "/*" for kind in CREATIONS]
    regional = {"aws:RequestedRegion": region}
    request = dict(regional, **{"aws:RequestTag/app2it:installation": name})
    owned = dict(regional, **{"ec2:ResourceTag/app2it:installation": name})
    statements = []

    def add(sid, actions, arns, condition, effect="Allow"):
        statements.append({"Sid": sid, "Effect": effect,
                           "Action": ["ec2:" + action for action in actions],
                           "Resource": arns, "Condition": condition})

    if component == "network-tags":
        # Keep the ownership key stable even when other installer grants are added.
        add("PreventOwnershipReplacement", ["CreateTags"], resources,
            {"StringEquals": regional, "Null": {"aws:RequestTag/app2it:installation": "false"},
             "StringNotEquals": {"aws:RequestTag/app2it:installation": name}}, "Deny")
        add("PreventOwnershipRemoval", ["DeleteTags"], resources,
            {"StringEquals": regional, "ForAnyValue:StringEquals": {"aws:TagKeys": ["app2it:installation"]}}, "Deny")
        add("PreventDeletingAllTags", ["DeleteTags"], resources,
            {"StringEquals": regional, "Null": {"aws:TagKeys": "true"}}, "Deny")

    if component == "network-create":
        for kind, actions in CREATIONS.items():
            conditions = {"StringEquals": dict(request)}
            if kind == "vpc-endpoint":
                conditions["StringEquals"]["ec2:VpceServiceName"] = f"com.amazonaws.{region}.secretsmanager"
            add("Create" + kind.title().replace("-", ""), actions, [base + kind + "/*"], conditions)
        for kind, actions in DEPENDENCIES.items():
            add("UseOwned" + kind.title().replace("-", ""), actions, [base + kind + "/*"], {"StringEquals": owned})
    elif component == "network-manage":
        add("ReadRegionalNetworkInventory", READS, ["*"], {"StringEquals": regional})
        for kind, actions in MUTATIONS.items():
            add("ManageOwned" + kind.title().replace("-", ""), actions, [base + kind + "/*"], {"StringEquals": owned})
    else:
        add("TagNewNetworkResources", ["CreateTags"], resources,
            {"StringEquals": dict(request, **{"ec2:CreateAction": sorted({a for v in CREATIONS.values() for a in v})})})
        add("UpdateOwnedTags", ["CreateTags", "DeleteTags"], resources, {"StringEquals": owned})
    document = {"Version": "2012-10-17", "Statement": statements}
    if len(json.dumps(document, separators=(",", ":"))) > 6144:
        raise ValueError("component exceeds managed-policy size limit")
    return document


def simulate(documents, account, region, prefix, environment):
    base = f"arn:aws:ec2:{region}:{account}:"
    name = f"{prefix}-{environment}"
    tagged = {"aws:RequestedRegion": region, "aws:RequestTag/app2it:installation": name}
    owned = {"aws:RequestedRegion": region, "ec2:ResourceTag/app2it:installation": name}
    cases = []
    for kind, actions in CREATIONS.items():
        for action in actions:
            context = dict(tagged)
            if kind == "vpc-endpoint":
                context["ec2:VpceServiceName"] = f"com.amazonaws.{region}.secretsmanager"
            cases.extend([
                ("create-tagged-" + action, action, base + kind + "/example", context, "allowed"),
                ("reject-untagged-" + action, action, base + kind + "/example",
                 {k: v for k, v in context.items() if k != "aws:RequestTag/app2it:installation"}, "implicitDeny"),
            ])
    cases.extend([
        ("use-owned-parent", "CreateSubnet", base + "vpc/vpc-example", owned, "allowed"),
        ("reject-unowned-parent", "CreateSubnet", base + "vpc/vpc-example", tagged, "implicitDeny"),
        ("reject-other-parent", "CreateSubnet", base + "vpc/vpc-example",
         dict(owned, **{"ec2:ResourceTag/app2it:installation": "other"}), "implicitDeny"),
        ("manage-owned-route", "CreateRoute", base + "route-table/rtb-example", owned, "allowed"),
        ("reject-unowned-route", "CreateRoute", base + "route-table/rtb-example", tagged, "implicitDeny"),
        ("tag-at-creation", "CreateTags", base + "subnet/subnet-example",
         dict(tagged, **{"ec2:CreateAction": "CreateSubnet"}), "allowed"),
        ("reject-tag-adoption", "CreateTags", base + "subnet/subnet-example", tagged, "implicitDeny"),
        ("reject-ownership-change", "CreateTags", base + "subnet/subnet-example",
         dict(owned, **{"aws:RequestTag/app2it:installation": "other"}), "explicitDeny"),
        ("reject-ownership-removal", "DeleteTags", base + "subnet/subnet-example",
         dict(owned, **{"aws:TagKeys": ["app2it:installation"]}), "explicitDeny"),
        ("reject-delete-all-tags", "DeleteTags", base + "subnet/subnet-example", owned, "explicitDeny"),
        ("update-other-tag", "CreateTags", base + "subnet/subnet-example",
         dict(owned, **{"aws:RequestTag/Name": "example"}), "allowed"),
        ("remove-other-tag", "DeleteTags", base + "subnet/subnet-example",
         dict(owned, **{"aws:TagKeys": ["Name"]}), "allowed"),
        ("reject-other-endpoint-service", "CreateVpcEndpoint", base + "vpc-endpoint/vpce-example",
         dict(tagged, **{"ec2:VpceServiceName": f"com.amazonaws.{region}.s3"}), "implicitDeny"),
        ("reject-instance-launch", "RunInstances", base + "instance/i-example", tagged, "implicitDeny"),
        ("reject-other-region", "CreateVpc", base + "vpc/vpc-example",
         dict(tagged, **{"aws:RequestedRegion": "us-west-2" if region != "us-west-2" else "us-east-1"}), "implicitDeny"),
        ("read-network-inventory", "DescribeVpcs", "*", {"aws:RequestedRegion": region}, "allowed"),
    ])
    results = []
    for label, action, resource, context, expected in cases:
        request = {"PolicyInputList": [json.dumps(d) for d in documents], "ActionNames": ["ec2:" + action],
                   "ResourceArns": [resource], "ContextEntries": [
                       {"ContextKeyName": key, "ContextKeyValues": value if isinstance(value, list) else [value],
                        "ContextKeyType": "stringList" if isinstance(value, list) else "string"}
                       for key, value in context.items()]}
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
    return {"scope": "IAM simulation with synthetic context; no network resources created", "results": results}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--account-id", required=True)
    parser.add_argument("--region", required=True)
    parser.add_argument("--name-prefix", default="app2it")
    parser.add_argument("--environment", required=True)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--component", choices=["network-create", "network-manage", "network-tags"])
    mode.add_argument("--simulate", action="store_true")
    args = parser.parse_args()
    values = (args.account_id, args.region, args.name_prefix, args.environment)
    try:
        document = (simulate([generate(*values, c) for c in ("network-create", "network-manage", "network-tags")], *values)
                    if args.simulate else generate(*values, args.component))
        print(json.dumps(document, indent=2))
    except ValueError as error:
        parser.error(str(error))
    except (subprocess.SubprocessError, RuntimeError) as error:
        parser.exit(1, f"Simulation failed: {error}\n")
