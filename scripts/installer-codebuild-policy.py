#!/usr/bin/env python3
"""Generate the installer components for CodeBuild builds (infra/aws/codebuild.tf).

Only needed with enable_codebuild_builds; installer-policy.py includes them when
the config sets "codebuild_builds": true. Unlike the rest of the installer grant,
these also allow deletion, so the feature can be turned off again: the two roles,
the log group and the bucket hold nothing but temporary build data.

Generation is offline. --simulate uses only the read-only IAM policy simulator.
"""
import argparse
import importlib.util
import json
from pathlib import Path
import re
import subprocess

COMPONENTS = ("codebuild-roles", "codebuild-storage", "codebuild-project")
OWNER = "app2it:installation"
VIA_STACKS = {"aws:CalledViaFirst": "cloudformation.amazonaws.com"}
ROLE_SUFFIXES = ("build-service", "build-transfer")


# The same settings as the other installation buckets, so the packer can merge them.
_spec = importlib.util.spec_from_file_location("installer_service_policy", Path(__file__).with_name("installer-service-policy.py"))
_service = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_service)
BUCKET_ACTIONS = _service.BUCKET_ACTIONS


def validate(account, region, prefix, environment, platform_boundary):
    if not re.fullmatch(r"[0-9]{12}", account):
        raise ValueError("account must be twelve digits")
    if not re.fullmatch(r"[a-z]{2}-[a-z]+(?:-[a-z]+)?-[0-9]+", region) or region.startswith(("cn-", "us-gov-", "us-iso")):
        raise ValueError("region must be a commercial AWS region name")
    if not all(re.fullmatch(r"[a-z0-9-]+", v) for v in (prefix, environment)):
        raise ValueError("prefix/environment must contain only a-z, 0-9 and -")
    if len(f"{prefix}-{environment}") > 23:
        raise ValueError("combined prefix/environment must be at most 23 characters")
    if not re.fullmatch(rf"arn:aws:iam::{account}:policy/[A-Za-z0-9_+=,.@/-]+", platform_boundary):
        raise ValueError("platform boundary must be an explicit policy ARN in the installation account")


def resources(account, region, name):
    return {
        "service": f"arn:aws:iam::{account}:role/{name}-build-service",
        "transfer": f"arn:aws:iam::{account}:role/{name}-build-transfer",
        "bucket": f"arn:aws:s3:::{name}-builds-*",
        "loggroup": f"arn:aws:logs:{region}:{account}:log-group:/{name}/builds",
        "stack": f"arn:aws:cloudformation:{region}:{account}:stack/{name}-codebuild/*",
        "project": f"arn:aws:codebuild:{region}:{account}:project/{name}-builds",
    }


def generate(account, region, prefix, environment, component, platform_boundary):
    validate(account, region, prefix, environment, platform_boundary)
    if component not in COMPONENTS:
        raise ValueError("component must be one of " + ", ".join(COMPONENTS))
    name = f"{prefix}-{environment}"
    arn = resources(account, region, name)
    regional = {"aws:RequestedRegion": region}
    request = dict(regional, **{f"aws:RequestTag/{OWNER}": name})
    owned = dict(regional, **{f"aws:ResourceTag/{OWNER}": name})
    # CloudWatch Logs does not supply aws:ResourceTag; the exact name scopes the group.
    groups = [arn["loggroup"], arn["loggroup"] + ":*"]
    statements = []

    def add(sid, actions, resource_list, condition=None, effect="Allow"):
        statement = {"Sid": sid, "Effect": effect, "Action": actions, "Resource": resource_list}
        if condition:
            statement["Condition"] = condition
        statements.append(statement)

    def guard_tags(label, service, items):
        add(f"Prevent{label}OwnershipRemoval", [f"{service}:UntagResource"], items,
            {"ForAnyValue:StringEquals": {"aws:TagKeys": [OWNER]}}, "Deny")
        add(f"Prevent{label}OwnershipReplacement", [f"{service}:TagResource"], items,
            {"Null": {f"aws:RequestTag/{OWNER}": "false"}, "StringNotEquals": {f"aws:RequestTag/{OWNER}": name}}, "Deny")

    if component == "codebuild-roles":
        roles = [arn["service"], arn["transfer"]]
        bounded = {"StringEquals": {"iam:PermissionsBoundary": platform_boundary}}
        add("PreventBuildRoleBoundaryReplacement", ["iam:PutRolePermissionsBoundary", "iam:DeleteRolePermissionsBoundary"],
            roles, effect="Deny")
        add("ReadBuildRoles", ["iam:GetRole", "iam:GetRolePolicy", "iam:ListRolePolicies", "iam:ListAttachedRolePolicies",
                               "iam:ListRoleTags", "iam:ListInstanceProfilesForRole"], roles)
        # Action lists match the platform-role statements so the packer can merge them.
        add("CreateBoundedBuildRoles", ["iam:CreateRole"], roles, bounded)
        add("MaintainBoundedBuildRoles", ["iam:UpdateRole", "iam:UpdateRoleDescription", "iam:UpdateAssumeRolePolicy",
                                          "iam:PutRolePolicy", "iam:DeleteRolePolicy"], roles, bounded)
        add("DeleteBoundedBuildRoles", ["iam:DeleteRole"], roles, bounded)
        # No iam:PermissionsBoundary support; scoped by exact ARN, as for the platform roles.
        add("TagBuildRoles", ["iam:TagRole", "iam:UntagRole"], roles)
        add("PassBuildRoleToCodeBuild", ["iam:PassRole"], [arn["service"]],
            {"StringEquals": {"iam:PassedToService": "codebuild.amazonaws.com"}})
    elif component == "codebuild-storage":
        location = {"StringEquals": {"aws:PrincipalAccount": account}}
        if region == "us-east-1":
            location["Null"] = {"s3:LocationConstraint": "true"}
        else:
            location["StringEquals"]["s3:LocationConstraint"] = region
        bucket_owned = {"StringEquals": {"s3:ResourceAccount": account, "aws:RequestedRegion": region}}
        add("CreateTransferBucket", ["s3:CreateBucket"], [arn["bucket"]], location)
        add("ManageTransferBucket", BUCKET_ACTIONS, [arn["bucket"]], bucket_owned)
        # Emptying and removing the bucket when the feature is turned off. No reads.
        add("DeleteTransferBucket", ["s3:ListBucketVersions", "s3:DeleteBucket"], [arn["bucket"]], bucket_owned)
        add("EmptyTransferBucket", ["s3:DeleteObject", "s3:DeleteObjectVersion"], [arn["bucket"] + "/*"], bucket_owned)

        add("CreateBuildLogGroup", ["logs:CreateLogGroup", "logs:TagResource"], groups, {"StringEquals": request})
        add("ManageBuildLogGroup",
            ["logs:PutRetentionPolicy", "logs:DeleteRetentionPolicy", "logs:AssociateKmsKey", "logs:ListTagsForResource",
             "logs:TagResource", "logs:UntagResource"], groups, {"StringEquals": regional})
        add("DeleteBuildLogGroup", ["logs:DeleteLogGroup"], groups, {"StringEquals": regional})
        guard_tags("BuildLogGroup", "logs", groups)
    else:
        # The project exists only through its stack, which has no service role and
        # so acts with this grant (see installer-stacks-policy.py).
        no_role = {"cloudformation:RoleArn": "true"}
        template = dict(no_role, **{"cloudformation:TemplateUrl": "true", "cloudformation:StackPolicyUrl": "true"})
        add("CreateProjectStack", ["cloudformation:CreateStack"], [arn["stack"]], {"StringEquals": request, "Null": template})
        add("TagProjectStackOnCreate", ["cloudformation:TagResource"], [arn["stack"]],
            {"StringEquals": dict(request, **{"cloudformation:CreateAction": "CreateStack"})})
        add("UpdateProjectStack", ["cloudformation:UpdateStack"], [arn["stack"]], {"StringEquals": owned, "Null": template})
        add("ManageProjectStack", ["cloudformation:DescribeStacks", "cloudformation:DescribeStackEvents",
                                   "cloudformation:GetTemplate", "cloudformation:TagResource", "cloudformation:UntagResource"],
            [arn["stack"]], {"StringEquals": owned})
        add("DeleteProjectStack", ["cloudformation:DeleteStack"], [arn["stack"]], {"StringEquals": owned, "Null": no_role})
        add("ProjectThroughStack", ["codebuild:CreateProject", "codebuild:UpdateProject", "codebuild:DeleteProject",
                                    "codebuild:BatchGetProjects"], [arn["project"]],
            {"StringEquals": dict(regional, **VIA_STACKS)})
        guard_tags("ProjectStack", "cloudformation", [arn["stack"]])
    document = {"Version": "2012-10-17", "Statement": statements}
    if len(json.dumps(document, separators=(",", ":"))) > 6144:
        raise ValueError("component exceeds managed-policy size limit")
    return document


def simulation_cases(account, region, prefix, environment, platform_boundary):
    """(label, action, resource, context, expected); also evaluated offline by the tests."""
    name = f"{prefix}-{environment}"
    arn = resources(account, region, name)
    bucket = arn["bucket"].replace("*", "example")
    stack = arn["stack"].replace("/*", "/00000000-0000-0000-0000-000000000000")
    home = {"aws:RequestedRegion": region}
    elsewhere = {"aws:RequestedRegion": "us-west-2" if region != "us-west-2" else "us-east-1"}
    tagged = dict(home, **{f"aws:RequestTag/{OWNER}": name})
    owned = dict(home, **{f"aws:ResourceTag/{OWNER}": name})
    via = dict(home, **VIA_STACKS)
    bounded = {"iam:PermissionsBoundary": platform_boundary}
    in_account = dict(home, **{"s3:ResourceAccount": account})
    creation = {"aws:PrincipalAccount": account}
    if region != "us-east-1":
        creation["s3:LocationConstraint"] = region
    other_role = f"arn:aws:iam::{account}:role/{name}-other"
    to_codebuild = {"iam:PassedToService": "codebuild.amazonaws.com"}
    return [
        ("create-service-role", "iam:CreateRole", arn["service"], bounded, "allowed"),
        ("create-transfer-role", "iam:CreateRole", arn["transfer"], bounded, "allowed"),
        ("reject-unbounded-build-role", "iam:CreateRole", arn["service"], {}, "implicitDeny"),
        ("reject-other-role", "iam:DeleteRole", other_role, bounded, "implicitDeny"),
        ("reject-host-role-deletion", "iam:DeleteRole", f"arn:aws:iam::{account}:role/{name}-control-plane-host", bounded, "implicitDeny"),
        ("delete-build-role", "iam:DeleteRole", arn["transfer"], bounded, "allowed"),
        ("reject-build-boundary-removal", "iam:DeleteRolePermissionsBoundary", arn["service"], bounded, "explicitDeny"),
        ("pass-service-role", "iam:PassRole", arn["service"], to_codebuild, "allowed"),
        ("reject-service-role-to-lambda", "iam:PassRole", arn["service"], {"iam:PassedToService": "lambda.amazonaws.com"}, "implicitDeny"),
        ("reject-transfer-role-to-codebuild", "iam:PassRole", arn["transfer"], to_codebuild, "implicitDeny"),
        ("create-transfer-bucket", "s3:CreateBucket", bucket, creation, "allowed"),
        ("configure-transfer-bucket", "s3:PutLifecycleConfiguration", bucket, in_account, "allowed"),
        ("delete-transfer-bucket", "s3:DeleteBucket", bucket, in_account, "allowed"),
        ("empty-transfer-bucket", "s3:DeleteObject", bucket + "/jobs/dep/x/in", in_account, "allowed"),
        ("reject-reading-jobs", "s3:GetObject", bucket + "/jobs/dep/x/in", in_account, "implicitDeny"),
        ("reject-bundle-bucket-deletion", "s3:DeleteBucket", bucket.replace("-builds-", "-bundles-"), in_account, "implicitDeny"),
        ("create-build-log-group", "logs:CreateLogGroup", arn["loggroup"], tagged, "allowed"),
        ("delete-build-log-group", "logs:DeleteLogGroup", arn["loggroup"], owned, "allowed"),
        ("reject-audit-group-deletion", "logs:DeleteLogGroup", arn["loggroup"].replace("/builds", "/audit"), owned, "implicitDeny"),
        ("reject-reading-build-logs", "logs:GetLogEvents", arn["loggroup"] + ":log-stream:x", owned, "implicitDeny"),
        ("create-project-stack", "cloudformation:CreateStack", stack, tagged, "allowed"),
        ("reject-project-stack-service-role", "cloudformation:CreateStack", stack,
         dict(tagged, **{"cloudformation:RoleArn": f"arn:aws:iam::{account}:role/admin"}), "implicitDeny"),
        ("reject-project-template-url", "cloudformation:UpdateStack", stack,
         dict(owned, **{"cloudformation:TemplateUrl": "https://example.com/t.json"}), "implicitDeny"),
        ("reject-unowned-project-stack", "cloudformation:UpdateStack", stack, home, "implicitDeny"),
        ("delete-project-stack", "cloudformation:DeleteStack", stack, owned, "allowed"),
        ("reject-project-stack-ownership-change", "cloudformation:TagResource", stack,
         dict(owned, **{f"aws:RequestTag/{OWNER}": "other"}), "explicitDeny"),
        ("project-through-stack", "codebuild:CreateProject", arn["project"], via, "allowed"),
        ("reject-direct-project", "codebuild:UpdateProject", arn["project"], home, "implicitDeny"),
        ("reject-other-project", "codebuild:CreateProject", arn["project"].replace("-builds", "-other"), via, "implicitDeny"),
        ("reject-project-other-region", "codebuild:CreateProject", arn["project"], dict(via, **elsewhere), "implicitDeny"),
        ("reject-starting-builds", "codebuild:StartBuild", arn["project"], via, "implicitDeny"),
    ]


def simulate(documents, account, region, prefix, environment, platform_boundary):
    results = []
    for label, action, resource, context, expected in simulation_cases(account, region, prefix, environment, platform_boundary):
        request = {"PolicyInputList": [json.dumps(d) for d in documents], "ActionNames": [action], "ResourceArns": [resource],
                   "ContextEntries": [{"ContextKeyName": k, "ContextKeyValues": [v], "ContextKeyType": "string"}
                                      for k, v in context.items()]}
        response = subprocess.run(["aws", "iam", "simulate-custom-policy", "--cli-input-json", json.dumps(request),
                                   "--region", "us-east-1", "--output", "json", "--no-cli-pager"],
                                  capture_output=True, text=True, timeout=60, check=True)
        evaluations = json.loads(response.stdout)["EvaluationResults"]
        if len(evaluations) != 1:
            raise RuntimeError(f"{label}: unexpected simulator response")
        actual = evaluations[0]["EvalDecision"]
        results.append({"case": label, "expected": expected, "actual": actual})
        if actual != expected:
            raise RuntimeError(f"{label}: expected {expected}, got {actual}")
    return {"scope": "IAM simulation with synthetic context; no roles, buckets or projects created", "results": results}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--account-id", required=True)
    parser.add_argument("--region", required=True)
    parser.add_argument("--name-prefix", default="app2it")
    parser.add_argument("--environment", required=True)
    parser.add_argument("--platform-boundary-arn", required=True)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--component", choices=COMPONENTS)
    mode.add_argument("--simulate", action="store_true")
    args = parser.parse_args()
    values = (args.account_id, args.region, args.name_prefix, args.environment)
    boundary = args.platform_boundary_arn
    try:
        document = (simulate([generate(*values, c, boundary) for c in COMPONENTS], *values, boundary)
                    if args.simulate else generate(*values, args.component, boundary))
        print(json.dumps(document, indent=2))
    except ValueError as error:
        parser.error(str(error))
    except (subprocess.SubprocessError, RuntimeError) as error:
        parser.exit(1, f"Simulation failed: {error}\n")
