#!/usr/bin/env python3
"""Generate the Lambda and CloudFormation components of the installer identity grant.

Generation is offline. --simulate uses only the read-only IAM policy simulator.
The stacks are limited to their single resource type, cannot use a service
role, and are the only route to the resources they manage. This does not
constitute a full installer policy.
"""
import argparse
import json
import re
import subprocess

COMPONENTS = ("functions", "stacks")
OWNER = "app2it:installation"
EDGE_REGION = "us-east-1"  # CloudFront control plane and the edge provider
VIA_STACKS = {"aws:CalledViaFirst": "cloudformation.amazonaws.com"}
CONNECTOR_ACTIONS = ["CreateNetworkConnector", "GetNetworkConnector", "UpdateNetworkConnector",
                     "DeleteNetworkConnector", "ListNetworkConnectorVersions", "ListTags", "TagResource", "UntagResource"]
OAC_ACTIONS = ["GetOriginAccessControl", "GetOriginAccessControlConfig", "UpdateOriginAccessControl",
               "DeleteOriginAccessControl"]


def stacks(account, region, name):
    # Stack ARNs end with a generated ID; the name is fixed by Terraform.
    return {
        "AWS::Lambda::NetworkConnector": [f"arn:aws:cloudformation:{region}:{account}:stack/{name}-web-network/*"],
        "AWS::CloudFront::OriginAccessControl": [f"arn:aws:cloudformation:{EDGE_REGION}:{account}:stack/{name}-{kind}-oac/*"
                                                 for kind in ("web", "pages")],
    }


def validate(account, region, prefix, environment):
    if not re.fullmatch(r"[0-9]{12}", account):
        raise ValueError("account must be twelve digits")
    if not re.fullmatch(r"[a-z]{2}-[a-z]+(?:-[a-z]+)?-[0-9]+", region) or region.startswith(("cn-", "us-gov-", "us-iso")):
        raise ValueError("region must be a commercial AWS region name")
    if not all(re.fullmatch(r"[a-z0-9-]+", v) for v in (prefix, environment)):
        raise ValueError("prefix/environment must contain only a-z, 0-9 and -")
    if len(f"{prefix}-{environment}") > 23:
        raise ValueError("combined prefix/environment must be at most 23 characters")


def generate(account, region, prefix, environment, component):
    validate(account, region, prefix, environment)
    if component not in COMPONENTS:
        raise ValueError("component must be one of " + ", ".join(COMPONENTS))
    name = f"{prefix}-{environment}"
    statements = []

    def add(sid, actions, resources, condition, effect="Allow"):
        statements.append({"Sid": sid, "Effect": effect, "Action": actions, "Resource": resources, "Condition": condition})

    def regional(r, **extra):
        return dict({"aws:RequestedRegion": r}, **extra)

    def guard_tags(label, services, resources):
        add(f"Prevent{label}OwnershipRemoval", [f"{s}:UntagResource" for s in services], resources,
            {"ForAnyValue:StringEquals": {"aws:TagKeys": [OWNER]}}, "Deny")
        add(f"Prevent{label}OwnershipReplacement", [f"{s}:TagResource" for s in services], resources,
            {"Null": {f"aws:RequestTag/{OWNER}": "false"}, "StringNotEquals": {f"aws:RequestTag/{OWNER}": name}}, "Deny")

    if component == "functions":
        # Log forwarder function, outside any VPC and without layers.
        function = f"arn:aws:lambda:{region}:{account}:function:{name}-log-forwarder"
        functions = [function, function + ":*"]
        plain = {"lambda:VpcIds": "true", "lambda:Layer": "true"}
        add("CreateForwarder", ["lambda:CreateFunction"], [function],
            {"StringEquals": regional(region, **{f"aws:RequestTag/{OWNER}": name}), "Null": plain})
        add("TagNewForwarder", ["lambda:TagResource"], [function],
            {"StringEquals": regional(region, **{f"aws:RequestTag/{OWNER}": name})})
        add("ConfigureOwnedForwarder", ["lambda:UpdateFunctionConfiguration"], [function],
            {"StringEquals": regional(region, **{f"aws:ResourceTag/{OWNER}": name}), "Null": plain})
        add("ManageOwnedForwarder",
            ["lambda:GetFunction", "lambda:GetFunctionConfiguration", "lambda:GetFunctionCodeSigningConfig",
             "lambda:GetFunctionConcurrency", "lambda:ListVersionsByFunction", "lambda:GetPolicy", "lambda:ListTags",
             "lambda:UpdateFunctionCode", "lambda:RemovePermission", "lambda:DeleteFunction",
             "lambda:TagResource", "lambda:UntagResource"],
            functions, {"StringEquals": regional(region, **{f"aws:ResourceTag/{OWNER}": name})})
        # Only CloudWatch Logs may invoke it; no function URL.
        add("AllowLogsInvoke", ["lambda:AddPermission"], [function],
            {"StringEquals": regional(region, **{f"aws:ResourceTag/{OWNER}": name,
                                                 "lambda:Principal": f"logs.{region}.amazonaws.com"}),
             "Null": {"lambda:FunctionUrlAuthType": "true"}})
        # Resources behind the stacks, reachable only through CloudFormation.
        add("ConnectorThroughStack", ["lambda:" + a for a in CONNECTOR_ACTIONS],
            [f"arn:aws:lambda:{region}:{account}:network-connector:*"], {"StringEquals": regional(region, **VIA_STACKS)})
        add("ListConnectorsThroughStack", ["lambda:ListNetworkConnectors"], ["*"],
            {"StringEquals": regional(region, **VIA_STACKS)})
        add("CreateOacThroughStack", ["cloudfront:CreateOriginAccessControl", "cloudfront:ListOriginAccessControls"], ["*"],
            {"StringEquals": regional(EDGE_REGION, **VIA_STACKS)})
        add("ManageOacThroughStack", ["cloudfront:" + a for a in OAC_ACTIONS],
            [f"arn:aws:cloudfront::{account}:origin-access-control/*"], {"StringEquals": regional(EDGE_REGION, **VIA_STACKS)})
        guard_tags("Forwarder", ["lambda"], functions)
    else:
        for resource_type, arns in stacks(account, region, name).items():
            stack_region = arns[0].split(":")[3]
            label = resource_type.split("::")[-1]
            template = {"cloudformation:RoleArn": "true", "cloudformation:TemplateUrl": "true",
                        "cloudformation:StackPolicyUrl": "true"}
            # cloudformation:ResourceTypes reflects only an optional request parameter that
            # Terraform never sends (AWS acceptance, Oct 17), so template contents are not
            # IAM-enforceable here. With no service role, a stack acts with the installer's
            # own credentials and cannot exceed the installer's grant.
            add(f"Create{label}Stack", ["cloudformation:CreateStack"], arns,
                {"StringEquals": regional(stack_region, **{f"aws:RequestTag/{OWNER}": name}), "Null": template})
            add(f"Update{label}Stack", ["cloudformation:UpdateStack"], arns,
                {"StringEquals": regional(stack_region, **{f"aws:ResourceTag/{OWNER}": name}), "Null": template})
            add(f"Manage{label}Stack",
                ["cloudformation:DescribeStacks", "cloudformation:DescribeStackEvents", "cloudformation:GetTemplate",
                 "cloudformation:TagResource", "cloudformation:UntagResource"],
                arns, {"StringEquals": regional(stack_region, **{f"aws:ResourceTag/{OWNER}": name})})
            add(f"Delete{label}Stack", ["cloudformation:DeleteStack"], arns,
                {"StringEquals": regional(stack_region, **{f"aws:ResourceTag/{OWNER}": name}),
                 "Null": {"cloudformation:RoleArn": "true"}})
            add(f"Tag{label}StackOnCreate", ["cloudformation:TagResource"], arns,
                {"StringEquals": regional(stack_region, **{f"aws:RequestTag/{OWNER}": name,
                                                           "cloudformation:CreateAction": "CreateStack"})})

        guard_tags("Stack", ["cloudformation"], [arn for arns in stacks(account, region, name).values() for arn in arns])
    document = {"Version": "2012-10-17", "Statement": statements}
    if len(json.dumps(document, separators=(",", ":"))) > 6144:
        raise ValueError("component exceeds managed-policy size limit")
    return document


def simulate(documents, account, region, prefix, environment):
    name = f"{prefix}-{environment}"
    other_region = "us-west-2" if region != "us-west-2" else "us-east-1"
    network, oac, pages_oac = (arn.replace("/*", "/00000000-0000-0000-0000-000000000000")
                               for arns in stacks(account, region, name).values() for arn in arns)
    function = f"arn:aws:lambda:{region}:{account}:function:{name}-log-forwarder"
    connector = f"arn:aws:lambda:{region}:{account}:network-connector:nc-example"
    oac_arn = f"arn:aws:cloudfront::{account}:origin-access-control/E2EXAMPLE"
    home = {"aws:RequestedRegion": region}
    tagged = dict(home, **{f"aws:RequestTag/{OWNER}": name})
    owned = dict(home, **{f"aws:ResourceTag/{OWNER}": name})
    edge_tagged = dict(tagged, **{"aws:RequestedRegion": EDGE_REGION})
    via = dict(home, **VIA_STACKS)
    cases = [
        ("create-forwarder", "lambda:CreateFunction", function, tagged, "allowed"),
        ("reject-untagged-forwarder", "lambda:CreateFunction", function, home, "implicitDeny"),
        ("reject-vpc-forwarder", "lambda:CreateFunction", function, dict(tagged, **{"lambda:VpcIds": ["vpc-1"]}), "implicitDeny"),
        ("reject-layered-forwarder", "lambda:CreateFunction", function,
         dict(tagged, **{"lambda:Layer": [f"arn:aws:lambda:{region}:{account}:layer:x:1"]}), "implicitDeny"),
        ("reject-other-function", "lambda:CreateFunction", function.replace("log-forwarder", "other"), tagged, "implicitDeny"),
        ("update-owned-code", "lambda:UpdateFunctionCode", function, owned, "allowed"),
        ("reject-unowned-code", "lambda:UpdateFunctionCode", function, home, "implicitDeny"),
        ("allow-logs-invoke", "lambda:AddPermission", function,
         dict(owned, **{"lambda:Principal": f"logs.{region}.amazonaws.com"}), "allowed"),
        ("reject-public-invoke", "lambda:AddPermission", function, dict(owned, **{"lambda:Principal": "*"}), "implicitDeny"),
        ("reject-function-url", "lambda:AddPermission", function,
         dict(owned, **{"lambda:Principal": f"logs.{region}.amazonaws.com", "lambda:FunctionUrlAuthType": "NONE"}),
         "implicitDeny"),
        ("reject-invoke", "lambda:InvokeFunction", function, owned, "implicitDeny"),
        ("create-network-stack", "cloudformation:CreateStack", network,
         dict(tagged, **{"cloudformation:ResourceTypes": ["AWS::Lambda::NetworkConnector"]}), "allowed"),
        ("reject-stack-other-region", "cloudformation:CreateStack", network,
         dict(tagged, **{"aws:RequestedRegion": "us-west-2" if region != "us-west-2" else "us-east-1"}), "implicitDeny"),
        ("reject-stack-policy-url", "cloudformation:CreateStack", network,
         dict(tagged, **{"cloudformation:StackPolicyUrl": "https://example.com/policy.json"}), "implicitDeny"),
        ("reject-service-role", "cloudformation:CreateStack", network,
         dict(tagged, **{"cloudformation:ResourceTypes": ["AWS::Lambda::NetworkConnector"],
                         "cloudformation:RoleArn": f"arn:aws:iam::{account}:role/admin"}), "implicitDeny"),
        ("reject-template-url", "cloudformation:CreateStack", network,
         dict(tagged, **{"cloudformation:ResourceTypes": ["AWS::Lambda::NetworkConnector"],
                         "cloudformation:TemplateUrl": "https://example.com/t.json"}), "implicitDeny"),
        ("reject-untagged-stack", "cloudformation:CreateStack", network, home, "implicitDeny"),
        ("reject-other-stack", "cloudformation:CreateStack", network.replace("web-network", "other"),
         dict(tagged, **{"cloudformation:ResourceTypes": ["AWS::Lambda::NetworkConnector"]}), "implicitDeny"),
        ("update-network-stack", "cloudformation:UpdateStack", network,
         dict(owned, **{"cloudformation:ResourceTypes": ["AWS::Lambda::NetworkConnector"]}), "allowed"),
        ("reject-update-with-service-role", "cloudformation:UpdateStack", network,
         dict(owned, **{"cloudformation:RoleArn": f"arn:aws:iam::{account}:role/admin"}), "implicitDeny"),
        ("reject-update-unowned-stack", "cloudformation:UpdateStack", network, home, "implicitDeny"),
        ("create-oac-stack", "cloudformation:CreateStack", oac,
         dict(edge_tagged, **{"cloudformation:ResourceTypes": ["AWS::CloudFront::OriginAccessControl"]}), "allowed"),
        ("create-pages-oac-stack", "cloudformation:CreateStack", pages_oac, edge_tagged, "allowed"),
        ("tag-stack-on-create", "cloudformation:TagResource", network,
         dict(tagged, **{"cloudformation:CreateAction": "CreateStack"}), "allowed"),
        ("reject-stack-tag-adoption", "cloudformation:TagResource", network, tagged, "implicitDeny"),
        ("reject-stack-ownership-change", "cloudformation:TagResource", network,
         dict(owned, **{f"aws:RequestTag/{OWNER}": "other"}), "explicitDeny"),
        ("reject-stack-ownership-removal", "cloudformation:UntagResource", network,
         dict(owned, **{"aws:TagKeys": [OWNER]}), "explicitDeny"),
        ("delete-owned-stack", "cloudformation:DeleteStack", network, owned, "allowed"),
        ("connector-through-stack", "lambda:CreateNetworkConnector", connector, via, "allowed"),
        ("reject-direct-connector", "lambda:CreateNetworkConnector", connector, home, "implicitDeny"),
        ("reject-direct-connector-pass", "lambda:PassNetworkConnector", "*", via, "implicitDeny"),
        ("oac-through-stack", "cloudfront:CreateOriginAccessControl", "*",
         {"aws:RequestedRegion": EDGE_REGION, **VIA_STACKS}, "allowed"),
        ("reject-direct-oac", "cloudfront:CreateOriginAccessControl", "*", {"aws:RequestedRegion": EDGE_REGION}, "implicitDeny"),
        ("delete-oac-through-stack", "cloudfront:DeleteOriginAccessControl", oac_arn,
         {"aws:RequestedRegion": EDGE_REGION, **VIA_STACKS}, "allowed"),
        ("reject-other-region-function", "lambda:CreateFunction", function, dict(tagged, **{"aws:RequestedRegion": other_region}),
         "implicitDeny"),
    ]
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
    return {"scope": "IAM simulation with synthetic context; no functions or stacks created", "results": results}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--account-id", required=True)
    parser.add_argument("--region", required=True)
    parser.add_argument("--name-prefix", default="app2it")
    parser.add_argument("--environment", required=True)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--component", choices=COMPONENTS)
    mode.add_argument("--simulate", action="store_true")
    args = parser.parse_args()
    values = (args.account_id, args.region, args.name_prefix, args.environment)
    try:
        document = (simulate([generate(*values, c) for c in COMPONENTS], *values)
                    if args.simulate else generate(*values, args.component))
        print(json.dumps(document, indent=2))
    except ValueError as error:
        parser.error(str(error))
    except (subprocess.SubprocessError, RuntimeError) as error:
        parser.exit(1, f"Simulation failed: {error}\n")
