#!/usr/bin/env python3
"""Generate the platform and project permissions boundaries for one installation.

A permissions boundary is a ceiling, not a grant: a role can do only what both its
own policies and its boundary allow. Each role's own policies stay narrower.

The platform boundary caps app2it's platform roles: the controller host, log
forwarder, database connector, database test function, the shared Web Function
execution role and, with CodeBuild builds, the build service and transfer roles. It allows:
  * the non-IAM services those roles use, service-wide: CloudFront KeyValueStore,
    CloudWatch, EC2, EC2 Messages, KMS, Lambda, CloudWatch Logs, S3, Secrets
    Manager, SSM and SSM Messages;
  * IAM only on this installation's roles: create, tag, read, set the inline
    policy of, delete, and pass to Lambda the project runtime roles
    (role/app2it/<name>-runtime-*), and pass a role that apps share to Lambda;
  * only with "codebuild_builds": true in the config, run builds in this
    installation's CodeBuild project and assume its build transfer role.
It denies, whatever a role's own policies say:
  * changing, deleting or retagging either boundary policy;
  * removing a boundary from any role;
  * creating a role, or setting a boundary, with anything but the project boundary;
  * creating a role without all three project-role tags (app2it:role-prefix,
    app2it:project, app2it:function), or creating or tagging a role with any other
    tag key (including a case variant of these);
  * changing or removing those tags on an existing role. The denies guarantee that
    an existing role's tags can't be mutated; they don't decide which values a new
    role gets (see PROJECT_ROLE_TAGS for what this does and doesn't protect);
  * creating long-lived credentials: IAM users, access keys, console passwords,
    service-specific credentials, SSH keys, signing certificates, and OIDC or
    SAML identity providers;
  * rewriting S3 bucket policies and ACLs, and changing, disabling or deleting
    KMS keys;
  * AWS Organizations and account changes.

The project boundary caps tenant runtime roles to their own Web Function logs,
exactly as infra/aws/project-roles.tf does. Review both with your security team;
the bootstrap module only uses them after accept_default_boundaries = true.
"""
import argparse, hashlib, json, re, subprocess, sys
from pathlib import Path

# Services the main stack's platform roles are granted (identity policies in
# infra/aws/*.tf) plus the services of the AWS managed policies below. The tests
# test_platform_covers_every_service_the_main_stack_grants and
# test_platform_allows_no_unused_service keep this list exact in both directions.
# IAM is not here: it is allowed only on app2it's own roles (see platform()), and the
# test test_platform_iam_covers_every_iam_grant checks those resources.
PLATFORM_SERVICES = ["cloudfront-keyvaluestore", "cloudwatch", "ec2", "ec2messages", "kms", "lambda", "logs",
                     "s3", "secretsmanager", "ssm", "ssmmessages"]
# AWS managed policies the main stack attaches to platform roles, and the services they use.
PLATFORM_MANAGED_POLICIES = {
    "AmazonSSMManagedInstanceCore": ["ssm", "ssmmessages", "ec2messages"],  # controller host (hosting.tf)
    "AWSLambdaBasicExecutionRole": ["logs"],                                 # role apps share when they have none of their own (main.tf)
    "AWSLambdaVPCAccessExecutionRole": ["ec2", "logs"],                      # database test function (database.tf)
    "AWSLambdaNetworkConnectorOperatorPolicy": ["ec2"],                      # database connector (database.tf)
}
# None of these managed policies grants iam: actions (AWS managed policy reference,
# checked Nov 5 2026: the connector policy is ec2:CreateNetworkInterface and
# ec2:CreateTags only; SSM core is ssm, ssmmessages and ec2messages).
# Namespaces that appear in infra/aws only as condition keys or principals, never as
# granted actions. Empty: the coverage test reads only actions/Action lists in
# identity policies, so condition keys (aws:SourceAccount, kms:ViaService,
# iam:PermissionsBoundary), tag keys (app2it:installation) and ARN fragments are
# never mistaken for services.
CONDITION_ONLY_NAMESPACES = frozenset()

PARTITIONS = ("aws", "aws-us-gov", "aws-cn")
# IAM's endpoint Region in each partition, for the read-only simulator.
IAM_REGIONS = {"aws": "us-east-1", "aws-us-gov": "us-gov-west-1", "aws-cn": "cn-north-1"}
# Resource-policy and key changes no platform role needs: no platform identity
# policy grants them and no platform Go code calls them (test
# test_resource_policy_denies_are_unused). lambda:AddPermission is left alone.
RESOURCE_POLICY_DENIES = ["s3:PutBucketPolicy", "s3:DeleteBucketPolicy", "s3:PutBucketAcl", "s3:PutObjectAcl",
                          "kms:PutKeyPolicy", "kms:ScheduleKeyDeletion", "kms:DisableKey"]
NAME = r"[A-Za-z0-9+=,.@_-]+"  # IAM name characters: no wildcards or path separators
# Exactly the tags pkg/deployer/roles.go passes to CreateRole; it never calls TagRole
# or UntagRole (test test_platform_code_never_retags_roles).
#
# Threat model. The project boundary scopes a tenant runtime's logs by
# ${aws:PrincipalTag/app2it:function}. Tenant runtimes run under that boundary and
# can't call TagRole at all; the tag denies constrain platform principals: the
# controller if a customer broadens its identity policy, or any other platform role
# given TagRole. For them, an EXISTING project role's tags can't be mutated after
# creation, so no role can be retargeted at another project's logs. The denies do not
# confine creation: the controller may still CreateRole /app2it/<name>-runtime-* with
# any app2it:function value, including another project's. That residual is accepted
# because the controller already deploys every project's function code and passes
# that project's role to Lambda (PassApp2itRolesToLambda), so it can already write any
# project's logs through that project's own role. (The boundary only caps
# permissions; the controller's identity policy, infra/aws/main.tf, grants no
# PutLogEvents.) The boundary does require all three tags on CreateRole and no other
# tag keys, so it stands even if a customer broadens the controller's identity policy.
#
# Why a comparison rather than "deny TagRole when the role already has the tag":
#   * AWS: CreateRole with tags needs the tag action too ("grants iam:CreateUser and
#     iam:TagUser to allow creating and tagging IAM users",
#     https://aws.amazon.com/blogs/security/add-tags-to-manage-your-aws-iam-users-and-roles/).
#   * aws:ResourceTag "is included in the request context when the requested resource
#     already has attached tags or in requests that create a resource with an attached
#     tag" (https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_condition-keys.html#condition-keys-resourcetag),
#     and the Service Authorization Reference lists aws:ResourceTag for CreateRole and
#     TagRole on the role resource (https://servicereference.us-east-1.amazonaws.com/v1/iam/iam.json).
#   So at creation the role's resource tags may equal the requested ones. Denying only
#   when both are present and differ blocks a change on an existing role either way.
#   A policy variable "${aws:ResourceTag/...}" is allowed in String condition values
#   (https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_variables.html).
#   aws:TagKeys keeps the caller's case while IAM role tag keys are case-insensitive,
#   so OnlyProjectRoleTagKeys denies any key other than the three canonical spellings;
#   the per-key comparisons then see every changed value.
#   Residuals: (1) the controller can mint a role with another project's function tag
#   (above); (2) a role at the project-role path that has no tags at all (only an
#   administrator could create one; the controller refuses such roles) could gain them,
#   since that request looks like creation.
PROJECT_ROLE_TAGS = ("app2it:role-prefix", "app2it:project", "app2it:function")


def _label(key):
    return "".join(p.title() for p in re.split(r"[:-]", key)[1:])


def partition(c):
    return c.get("partition") or "aws"


def installation(c):
    return f"{c['name_prefix']}-{c['environment']}"


def check(c):
    for key in ("account_id", "region", "name_prefix", "environment", "platform_boundary_arn", "project_boundary_arn"):
        if not c.get(key):
            raise ValueError(f"{key} is required")
    if not re.fullmatch(r"[0-9]{12}", c["account_id"]):
        raise ValueError("account_id must be twelve digits")
    if partition(c) not in PARTITIONS:
        raise ValueError(f"partition must be one of {', '.join(PARTITIONS)}")
    if not re.fullmatch(r"[a-z]{2}(-[a-z]+)+-[0-9]+", c["region"]):
        raise ValueError("region must be an AWS region name")
    for key in ("name_prefix", "environment"):
        if not re.fullmatch(NAME, c[key]):
            raise ValueError(f"{key} may contain only IAM name characters")
    arn = rf"arn:{re.escape(partition(c))}:iam::{c['account_id']}:policy/[A-Za-z0-9+=,.@_/-]+"
    for key in ("platform_boundary_arn", "project_boundary_arn"):
        if not re.fullmatch(arn, c[key]) or "*" in c[key]:
            raise ValueError(f"{key} must be an exact IAM policy ARN in partition {partition(c)} and account {c['account_id']}")
    if c["platform_boundary_arn"] == c["project_boundary_arn"]:
        raise ValueError("platform_boundary_arn and project_boundary_arn must differ")


def platform(c):
    check(c)
    boundaries = [c["platform_boundary_arn"], c["project_boundary_arn"]]
    roles = f"arn:{partition(c)}:iam::{c['account_id']}:role"
    name = installation(c)
    # The same ARNs infra/aws uses: project-roles.tf local.project_role_arn
    # (path /app2it/, prefix "${local.name}-runtime-") and main.tf's
    # aws_iam_role.execution ("${local.name}-webfunction-execution").
    project_roles = f"{roles}/app2it/{name}-runtime-*"
    to_lambda = {"StringEquals": {"iam:PassedToService": "lambda.amazonaws.com"}}
    # One statement per tag: a condition block ANDs its keys. Resource "*" because a
    # role that does not exist yet can be evaluated without its path.
    keep_tags = [{"Sid": f"KeepProjectRole{_label(k)}Tag",
                  "Effect": "Deny", "Action": ["iam:TagRole"], "Resource": "*",
                  "Condition": {"Null": {f"aws:RequestTag/{k}": "false", f"aws:ResourceTag/{k}": "false"},
                                "StringNotEquals": {f"aws:RequestTag/{k}": f"${{aws:ResourceTag/{k}}}"}}}
                 for k in PROJECT_ROLE_TAGS]
    require_tags = [{"Sid": f"RequireProjectRole{_label(k)}Tag", "Effect": "Deny", "Action": ["iam:CreateRole"],
                     "Resource": "*", "Condition": {"Null": {f"aws:RequestTag/{k}": "true"}}}
                    for k in PROJECT_ROLE_TAGS]
    # infra/aws/codebuild.tf. Named resources, not whole services: sts:AssumeRole on
    # "*" would let the controller into any role that trusts the account.
    codebuild = [
        {"Sid": "RunCodeBuildBuilds", "Effect": "Allow",
         "Action": ["codebuild:StartBuild", "codebuild:StopBuild", "codebuild:BatchGetBuilds", "codebuild:BatchGetProjects"],
         "Resource": f"arn:{partition(c)}:codebuild:{c['region']}:{c['account_id']}:project/{name}-builds"},
        {"Sid": "AssumeBuildTransferRole", "Effect": "Allow", "Action": ["sts:AssumeRole"],
         "Resource": f"{roles}/{name}-build-transfer"},
    ] if c.get("codebuild_builds") else []
    return {"Version": "2012-10-17", "Statement": [
        {"Sid": "PlatformServices", "Effect": "Allow", "Action": [f"{s}:*" for s in PLATFORM_SERVICES], "Resource": "*"},
        {"Sid": "ManageProjectRoles", "Effect": "Allow",
         "Action": ["iam:CreateRole", "iam:TagRole", "iam:GetRole", "iam:PutRolePolicy", "iam:DeleteRolePolicy", "iam:DeleteRole"],
         "Resource": project_roles},
        # GetRole on a role that does not exist yet is evaluated without its path.
        {"Sid": "LookUpProjectRoles", "Effect": "Allow", "Action": ["iam:GetRole"], "Resource": f"{roles}/{name}-runtime-*"},
        {"Sid": "PassApp2itRolesToLambda", "Effect": "Allow", "Action": ["iam:PassRole"],
         "Resource": [project_roles, f"{roles}/{name}-webfunction-execution"], "Condition": to_lambda},
        *codebuild,
        # No platform role edits policies; the controller only creates, tags, reads,
        # sets the inline policy of, and deletes project roles (pkg/deployer/roles.go).
        {"Sid": "ProtectBoundaries", "Effect": "Deny",
         "Action": ["iam:CreatePolicyVersion", "iam:DeletePolicy", "iam:DeletePolicyVersion", "iam:SetDefaultPolicyVersion",
                    "iam:TagPolicy", "iam:UntagPolicy"],
         "Resource": boundaries},
        # DeleteRole does not require removing the boundary first, so project
        # deletion still works.
        {"Sid": "KeepBoundariesAttached", "Effect": "Deny", "Action": ["iam:DeleteRolePermissionsBoundary"], "Resource": "*"},
        # Every platform role (controller host, log forwarder, connector, database
        # test, shared execution role) is created by the installer with the platform
        # boundary (permissions_boundary in hosting.tf, logging.tf, database.tf,
        # main.tf). The only platform role that creates roles is the controller host,
        # and only project roles with the project boundary (project-roles.tf
        # CreateBoundedProjectRoles). So platform roles may create roles only with
        # the project boundary; a CreateRole without a boundary is denied too, since
        # StringNotEquals matches when the key is absent.
        {"Sid": "OnlyProjectBoundaryOnNewRoles", "Effect": "Deny",
         "Action": ["iam:PutRolePermissionsBoundary", "iam:CreateRole"], "Resource": "*",
         "Condition": {"StringNotEquals": {"iam:PermissionsBoundary": c["project_boundary_arn"]}}},
        *require_tags,
        {"Sid": "OnlyProjectRoleTagKeys", "Effect": "Deny", "Action": ["iam:CreateRole", "iam:TagRole"], "Resource": "*",
         "Condition": {"ForAnyValue:StringNotEquals": {"aws:TagKeys": list(PROJECT_ROLE_TAGS)}}},
        *keep_tags,
        # UntagRole is not allowed above; this keeps it denied if that ever changes.
        {"Sid": "KeepProjectRoleTags", "Effect": "Deny", "Action": ["iam:UntagRole"], "Resource": "*",
         "Condition": {"ForAnyValue:StringEqualsIgnoreCase": {"aws:TagKeys": list(PROJECT_ROLE_TAGS)}}},
        {"Sid": "NoLongLivedCredentials", "Effect": "Deny",
         "Action": ["iam:CreateUser", "iam:CreateAccessKey", "iam:UpdateAccessKey", "iam:CreateLoginProfile",
                    "iam:UpdateLoginProfile", "iam:CreateServiceSpecificCredential", "iam:UploadSSHPublicKey",
                    "iam:UploadSigningCertificate", "iam:CreateOpenIDConnectProvider",
                    "iam:UpdateOpenIDConnectProviderThumbprint", "iam:CreateSAMLProvider", "iam:UpdateSAMLProvider"],
         "Resource": "*"},
        {"Sid": "NoResourcePolicyChanges", "Effect": "Deny", "Action": RESOURCE_POLICY_DENIES, "Resource": "*"},
        {"Sid": "NoAccountChanges", "Effect": "Deny", "Action": ["organizations:*", "account:*"], "Resource": "*"},
    ]}


def project(c):
    # Statement-for-statement the policy infra/aws/project-roles.tf renders
    # (aws_iam_policy.project_execution_boundary); the test compares them.
    check(c)
    region, account = c["region"], c["account_id"]
    base = f"arn:{partition(c)}:logs:{region}:{account}:log-group:/aws/lambda/web/${{aws:PrincipalTag/app2it:function}}"
    return {"Version": "2012-10-17", "Statement": [
        {"Effect": "Allow",
         "Action": ["logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"],
         "Resource": [f"{base}:*", f"{base}.local:*"]},
    ]}


def simulation_cases(c):
    """(label, action, resource, context, expected) for the platform boundary alone.

    The boundary is simulated as the only policy: these cases check the ceiling, not
    the controller's grant. Contexts are synthetic.
    """
    check(c)
    role = f"arn:{partition(c)}:iam::{c['account_id']}:role/app2it/{installation(c)}-runtime-p1"
    tags = {"app2it:role-prefix": f"{installation(c)}-runtime-", "app2it:project": "p1", "app2it:function": "p1"}
    request = {f"aws:RequestTag/{k}": v for k, v in tags.items()}
    existing = {f"aws:ResourceTag/{k}": v for k, v in tags.items()}
    keys = {"aws:TagKeys": list(PROJECT_ROLE_TAGS)}
    create = dict(request, **keys, **{"iam:PermissionsBoundary": c["project_boundary_arn"]})
    return [
        ("create-role", "iam:CreateRole", role, create, "allowed"),
        ("create-role-with-resource-tags", "iam:CreateRole", role, dict(create, **existing), "allowed"),
        ("tag-role-at-create", "iam:TagRole", role, dict(request, **keys), "allowed"),
        # Same values as the role already has: the variable comparison finds no change.
        ("tag-role-same-values", "iam:TagRole", role, dict(request, **existing, **keys), "allowed"),
        ("reject-create-role-missing-function", "iam:CreateRole", role,
         {k: v for k, v in create.items() if k != "aws:RequestTag/app2it:function"}
         | {"aws:TagKeys": ["app2it:role-prefix", "app2it:project"]}, "explicitDeny"),
        ("reject-create-role-extra-key", "iam:CreateRole", role,
         dict(create, **{"aws:RequestTag/Name": "x", "aws:TagKeys": [*PROJECT_ROLE_TAGS, "Name"]}), "explicitDeny"),
        ("reject-create-role-other-boundary", "iam:CreateRole", role,
         dict(create, **{"iam:PermissionsBoundary": c["platform_boundary_arn"]}), "explicitDeny"),
        ("reject-change-function", "iam:TagRole", role,
         dict(existing, **{"aws:RequestTag/app2it:function": "p2", "aws:TagKeys": ["app2it:function"]}), "explicitDeny"),
        # Several tags in one request: project unchanged, function changed.
        ("reject-multi-tag-function-changed", "iam:TagRole", role,
         dict(existing, **{"aws:RequestTag/app2it:project": "p1", "aws:RequestTag/app2it:function": "p2",
                           "aws:TagKeys": ["app2it:project", "app2it:function"]}), "explicitDeny"),
        # A case-variant key: IAM role tag keys are case-insensitive, aws:TagKeys keeps case.
        ("reject-case-variant-key", "iam:TagRole", role,
         dict(existing, **{"aws:RequestTag/APP2IT:FUNCTION": "p2", "aws:TagKeys": ["APP2IT:FUNCTION"]}), "explicitDeny"),
        ("reject-other-tag-key", "iam:TagRole", role,
         dict(existing, **{"aws:RequestTag/Name": "x", "aws:TagKeys": ["Name"]}), "explicitDeny"),
        ("reject-untag-function", "iam:UntagRole", role, dict(existing, **{"aws:TagKeys": ["app2it:function"]}),
         "explicitDeny"),
    ]


def simulate(c):
    """Read-only: runs each case through iam simulate-custom-policy. Creates nothing."""
    doc = json.dumps(platform(c))
    results = []
    for label, action, resource, context, expected in simulation_cases(c):
        request = {"PolicyInputList": [doc], "ActionNames": [action], "ResourceArns": [resource], "ContextEntries": [
            {"ContextKeyName": k, "ContextKeyValues": v if isinstance(v, list) else [v],
             "ContextKeyType": "stringList" if isinstance(v, list) else "string"} for k, v in context.items()]}
        result = subprocess.run(["aws", "iam", "simulate-custom-policy", "--cli-input-json", json.dumps(request),
                                 "--region", IAM_REGIONS[partition(c)], "--output", "json", "--no-cli-pager"],
                                capture_output=True, text=True, timeout=60, check=True)
        evaluations = json.loads(result.stdout)["EvaluationResults"]
        if len(evaluations) != 1:
            raise RuntimeError(f"{label}: unexpected simulator response")
        actual = evaluations[0]["EvalDecision"]
        results.append({"case": label, "expected": expected, "actual": actual})
        if actual != expected:
            raise RuntimeError(f"{label}: expected {expected}, got {actual}")
    return {"scope": "IAM simulation of the platform boundary with synthetic context; no roles created",
            "results": results}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--config", required=True, help="infra/aws/<env>.installer.json")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--out-dir")
    mode.add_argument("--simulate", action="store_true", help="read-only IAM policy simulation of the platform boundary")
    args = parser.parse_args()
    try:
        config = json.loads(Path(args.config).read_text())
        if args.simulate:
            print(json.dumps(simulate(config), indent=2))
            sys.exit(0)
        out = Path(args.out_dir); out.mkdir(parents=True, exist_ok=True)
        manifest_path = out / "manifest.json"
        if not manifest_path.is_file():
            raise ValueError("manifest.json is required; run installer-policy.py --out-dir first")
        manifest = json.loads(manifest_path.read_text())
        if not isinstance(manifest, dict):
            raise ValueError("manifest.json must contain a JSON object")
        # Hashing these boundaries into another config's manifest would make
        # mixed generator output pass the module's hash check.
        for key in ("account_id", "region", "name_prefix", "environment", "platform_boundary_arn", "project_boundary_arn"):
            if (manifest.get("inputs") or {}).get(key) != config.get(key):
                raise ValueError(f"manifest.json has a different {key} from this config; rerun installer-policy.py with it first")
        documents ={"platform-boundary": platform(config), "project-boundary": project(config)}
        hashes = {}
        for name, document in documents.items():
            data = (json.dumps(document, indent=2) + "\n").encode()
            (out / f"{name}.json").write_bytes(data)
            hashes[name] = {"sha256": hashlib.sha256(data).hexdigest()}
        manifest["boundaries"] = hashes
        manifest_path.write_text(json.dumps(manifest, indent=2) + "\n")
    except (ValueError, OSError, json.JSONDecodeError) as error:
        print(f"boundary-policy: {error}", file=sys.stderr)
        sys.exit(1)
    except (subprocess.SubprocessError, RuntimeError) as error:
        print(f"boundary-policy: simulation failed: {error}", file=sys.stderr)
        sys.exit(1)
