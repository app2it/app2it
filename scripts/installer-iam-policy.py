#!/usr/bin/env python3
"""Emit the IAM component of a customer installation-role policy (not a full installer policy).

Offline only. Customer owns the installer identity and both boundaries. Platform
roles must be created with their boundary; attaching one to an existing unbounded
role and IAM teardown require customer security administration.
"""
import argparse
import json
import re
import subprocess


ROLE_SUFFIXES = (
    "webfunction-execution", "control-plane-host", "network-connector",
    "aurora-test", "log-forwarder",
)
POLICY_WRITES = [
    "iam:CreatePolicy", "iam:CreatePolicyVersion", "iam:SetDefaultPolicyVersion",
    "iam:DeletePolicyVersion", "iam:DeletePolicy", "iam:TagPolicy", "iam:UntagPolicy",
]


def generate(account, prefix, environment, platform_boundary, project_boundary, installer_role, component):
    if component not in ("roles", "policies"):
        raise ValueError("component must be roles or policies")
    if not re.fullmatch(r"[0-9]{12}", account):
        raise ValueError("account must be twelve digits")
    if not all(re.fullmatch(r"[a-z0-9-]+", v) for v in (prefix, environment)):
        raise ValueError("prefix and environment must contain only a-z, 0-9 and -")
    name = f"{prefix}-{environment}"
    # Matches the current runtime-role prefix limit, including '-runtime-'.
    if len(name) > 23:
        raise ValueError("combined prefix/environment must be at most 23 characters for project roles")
    base = f"arn:aws:iam::{account}:"
    for value, kind in [(platform_boundary, "policy"), (project_boundary, "policy"),
                        (installer_role, "role")]:
        if not re.fullmatch(re.escape(base + kind + "/") + r"[A-Za-z0-9_+=,.@/-]+", value):
            raise ValueError(f"{kind} must be an explicit ARN in the specified commercial-partition account")
    operator = base + f"policy/{name}-control-plane"
    roles = {suffix: base + f"role/{name}-{suffix}" for suffix in ROLE_SUFFIXES}
    runtime = base + f"role/app2it/{name}-runtime-*"
    profile = base + f"instance-profile/{name}-control-plane-host"
    if platform_boundary == project_boundary:
        raise ValueError("platform and project boundaries must be separate policies")
    if operator in (platform_boundary, project_boundary):
        raise ValueError("customer boundaries must not be the Terraform-managed operator policy")
    if installer_role in roles.values() or installer_role.startswith(runtime[:-1]):
        raise ValueError("installer identity must be separate from all platform and project roles")

    statements = []

    def add(sid, actions, resources, condition=None, effect="Allow"):
        statement = {"Sid": sid, "Effect": effect, "Action": actions, "Resource": resources}
        if condition:
            statement["Condition"] = condition
        statements.append(statement)

    bounded = {"StringEquals": {"iam:PermissionsBoundary": platform_boundary}}
    add("ProtectCustomerBoundaries", POLICY_WRITES, [platform_boundary, project_boundary], effect="Deny")
    add("ProtectInstallerIdentity", ["iam:*"], [installer_role], effect="Deny")
    add("PreventBoundaryReplacement", ["iam:PutRolePermissionsBoundary", "iam:DeleteRolePermissionsBoundary"],
        list(roles.values()) + [runtime], effect="Deny")
    add("ReadPlatformRoles", ["iam:GetRole", "iam:GetRolePolicy", "iam:ListRolePolicies",
                             "iam:ListAttachedRolePolicies", "iam:ListRoleTags",
                             "iam:ListInstanceProfilesForRole"], list(roles.values()))
    add("CreateBoundedPlatformRoles", ["iam:CreateRole"], list(roles.values()), bounded)
    add("MaintainBoundedPlatformRoles", ["iam:UpdateRole", "iam:UpdateRoleDescription",
                                         "iam:UpdateAssumeRolePolicy", "iam:PutRolePolicy",
                                         "iam:DeleteRolePolicy"], list(roles.values()), bounded)
    # TagRole is also authorized as a dependency of CreateRole with tags. It has
    # no iam:PermissionsBoundary condition support; scope it by exact role ARN.
    add("TagPlatformRoles", ["iam:TagRole", "iam:UntagRole"], list(roles.values()))
    add("ManageControllerPolicy", POLICY_WRITES + ["iam:GetPolicy", "iam:GetPolicyVersion",
                                                   "iam:ListPolicyVersions", "iam:ListPolicyTags",
                                                   "iam:ListEntitiesForPolicy"], [operator])
    attachments = {
        "webfunction-execution": ["arn:aws:iam::aws:policy/service-role/AWSLambdaBasicExecutionRole"],
        "control-plane-host": ["arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore", operator],
        "network-connector": ["arn:aws:iam::aws:policy/AWSLambdaNetworkConnectorOperatorPolicy"],
        "aurora-test": ["arn:aws:iam::aws:policy/service-role/AWSLambdaVPCAccessExecutionRole"],
    }
    for suffix, policies in attachments.items():
        add("Attach" + suffix.title().replace("-", ""), ["iam:AttachRolePolicy", "iam:DetachRolePolicy"],
            [roles[suffix]], {"StringEquals": {"iam:PermissionsBoundary": platform_boundary},
                              "ArnEquals": {"iam:PolicyARN": policies}})
    add("ManageControllerInstanceProfile", ["iam:CreateInstanceProfile", "iam:GetInstanceProfile",
                                            "iam:TagInstanceProfile", "iam:UntagInstanceProfile",
                                            "iam:AddRoleToInstanceProfile", "iam:RemoveRoleFromInstanceProfile"], [profile])
    add("PassControllerToEC2", ["iam:PassRole"], [roles["control-plane-host"]],
        {"StringEquals": {"iam:PassedToService": "ec2.amazonaws.com"}})
    add("PassServiceRolesToLambda", ["iam:PassRole"],
        [roles[suffix] for suffix in ROLE_SUFFIXES if suffix != "control-plane-host"],
        {"StringEquals": {"iam:PassedToService": "lambda.amazonaws.com"}})
    # No role deletion or service-linked role creation. Customer security owns
    # IAM teardown and first-account service-linked-role bootstrap.
    # Separate attachments keep each managed policy below AWS's size limit.
    shared = {"ProtectCustomerBoundaries", "ProtectInstallerIdentity"}
    statements = [s for s in statements if s["Sid"] in shared or
                  ((s["Sid"] == "ManageControllerPolicy" or s["Sid"].startswith("Attach"))
                   == (component == "policies"))]
    document = {"Version": "2012-10-17", "Statement": statements}
    if len(json.dumps(document, separators=(",", ":"))) > 6144:
        raise ValueError("component exceeds the IAM managed-policy size limit; use shorter customer ARN paths")
    return document


def simulate(documents, account, prefix, environment, platform_boundary, project_boundary, installer_role):
    """Check identity-policy decisions only; IAM resources are never created."""
    base = f"arn:aws:iam::{account}:"
    name = f"{prefix}-{environment}"
    host = base + f"role/{name}-control-plane-host"
    execution = base + f"role/{name}-webfunction-execution"
    context = {"iam:PermissionsBoundary": platform_boundary}
    cases = [
        ("create-bounded-role", "iam:CreateRole", host, context, "allowed"),
        ("create-without-boundary", "iam:CreateRole", host, {}, "implicitDeny"),
        ("create-with-wrong-boundary", "iam:CreateRole", host,
         {"iam:PermissionsBoundary": project_boundary}, "implicitDeny"),
        ("create-unrelated-role", "iam:CreateRole", base + "role/OtherApplication", context, "implicitDeny"),
        ("write-bounded-inline-policy", "iam:PutRolePolicy", host, context, "allowed"),
        ("write-unbounded-inline-policy", "iam:PutRolePolicy", host, {}, "implicitDeny"),
        ("attach-controller-policy", "iam:AttachRolePolicy", host,
         dict(context, **{"iam:PolicyARN": base + f"policy/{name}-control-plane"}), "allowed"),
        ("attach-administrator-policy", "iam:AttachRolePolicy", host,
         dict(context, **{"iam:PolicyARN": "arn:aws:iam::aws:policy/AdministratorAccess"}), "implicitDeny"),
        ("pass-host-to-ec2", "iam:PassRole", host,
         {"iam:PassedToService": "ec2.amazonaws.com"}, "allowed"),
        ("pass-host-to-lambda", "iam:PassRole", host,
         {"iam:PassedToService": "lambda.amazonaws.com"}, "implicitDeny"),
        ("pass-execution-to-ec2", "iam:PassRole", execution,
         {"iam:PassedToService": "ec2.amazonaws.com"}, "implicitDeny"),
        ("remove-platform-boundary", "iam:DeleteRolePermissionsBoundary", host, context, "explicitDeny"),
        ("replace-platform-boundary", "iam:PutRolePermissionsBoundary", host, context, "explicitDeny"),
        ("edit-platform-boundary-policy", "iam:CreatePolicyVersion", platform_boundary, {}, "explicitDeny"),
        ("edit-project-boundary-policy", "iam:CreatePolicyVersion", project_boundary, {}, "explicitDeny"),
        ("edit-installer-identity", "iam:PutRolePolicy", installer_role, context, "explicitDeny"),
    ]
    results = []
    for label, action, resource, conditions, expected in cases:
        request = {
            "PolicyInputList": [json.dumps(document) for document in documents],
            "ActionNames": [action], "ResourceArns": [resource],
            "ContextEntries": [{"ContextKeyName": key, "ContextKeyValues": [value],
                                "ContextKeyType": "string"} for key, value in conditions.items()],
        }
        response = subprocess.run(
            ["aws", "iam", "simulate-custom-policy", "--cli-input-json", json.dumps(request),
             "--region", "us-east-1", "--output", "json", "--no-cli-pager"],
            capture_output=True, text=True, timeout=60, check=True)
        evaluations = json.loads(response.stdout)["EvaluationResults"]
        if len(evaluations) != 1:
            raise RuntimeError(f"{label}: unexpected simulator response")
        actual = evaluations[0]["EvalDecision"]
        results.append({"case": label, "expected": expected, "actual": actual})
        if actual != expected:
            raise RuntimeError(f"{label}: expected {expected}, got {actual}")
    return {"scope": "IAM identity-policy simulation only; no resources created", "results": results}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--account-id", required=True)
    parser.add_argument("--name-prefix", default="app2it")
    parser.add_argument("--environment", required=True)
    parser.add_argument("--platform-boundary-arn", required=True)
    parser.add_argument("--project-boundary-arn", required=True)
    parser.add_argument("--installer-role-arn", required=True)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--component", choices=["roles", "policies"])
    mode.add_argument("--simulate", action="store_true", help="call AWS's read-only IAM policy simulator for both components")
    args = parser.parse_args()
    try:
        values = (args.account_id, args.name_prefix, args.environment,
                  args.platform_boundary_arn, args.project_boundary_arn, args.installer_role_arn)
        if args.simulate:
            document = simulate([generate(*values, component) for component in ("roles", "policies")], *values)
        else:
            document = generate(*values, args.component)
        print(json.dumps(document, indent=2))
    except ValueError as error:
        parser.error(str(error))
    except (subprocess.SubprocessError, RuntimeError) as error:
        parser.exit(1, f"Simulation failed: {error}\n")
