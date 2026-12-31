#!/usr/bin/env python3
"""Generate storage or upgrade policy components, not a complete installer grant.

Generation is offline. --simulate calls only AWS's read-only IAM simulator.
"""
import argparse
import json
import re
import subprocess

BUCKET_ACTIONS = [
    "s3:ListBucket", "s3:GetBucketLocation", "s3:GetBucketAcl", "s3:GetBucketPolicy",
    "s3:GetBucketPolicyStatus", "s3:PutBucketPolicy", "s3:DeleteBucketPolicy",
    "s3:GetBucketVersioning", "s3:PutBucketVersioning",
    "s3:GetEncryptionConfiguration", "s3:PutEncryptionConfiguration",
    "s3:GetBucketPublicAccessBlock", "s3:PutBucketPublicAccessBlock",
    "s3:GetBucketOwnershipControls", "s3:PutBucketOwnershipControls",
    "s3:GetLifecycleConfiguration", "s3:PutLifecycleConfiguration",
    "s3:GetBucketTagging", "s3:PutBucketTagging",
    # aws_s3_bucket refresh also reads its deprecated computed attributes,
    # even when dedicated Terraform resources manage the bucket settings.
    "s3:GetBucketCORS", "s3:GetBucketWebsite", "s3:GetBucketLogging",
    "s3:GetAccelerateConfiguration", "s3:GetBucketRequestPayment",
    "s3:GetReplicationConfiguration", "s3:GetBucketObjectLockConfiguration",
]


def generate(account, region, prefix, environment, component, artifact_bucket=None,
             backup_bucket=None, controller_instance=None, pages_bucket=None):
    if not re.fullmatch(r"[0-9]{12}", account):
        raise ValueError("account must be twelve digits")
    if not re.fullmatch(r"[a-z]{2}-[a-z]+(?:-[a-z]+)?-[0-9]+", region) or region.startswith(("cn-", "us-gov-", "us-iso")):
        raise ValueError("region must be a commercial AWS region name")
    if not all(re.fullmatch(r"[a-z0-9-]+", value) for value in (prefix, environment)):
        raise ValueError("prefix and environment must contain only a-z, 0-9 and -")
    name = f"{prefix}-{environment}"
    if len(name) > 23:
        raise ValueError("combined prefix/environment must be at most 23 characters")

    def bucket_resource(value, kind):
        required_prefix = f"{name}-{kind}-"
        if value is not None:
            if (not re.fullmatch(r"[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]", value)
                    or not value.startswith(required_prefix) or len(value) <= len(required_prefix)
                    or ".." in value):
                raise ValueError(f"bucket must be a concrete installation bucket beginning {required_prefix}")
            return "arn:aws:s3:::" + value
        return "arn:aws:s3:::" + required_prefix + "*"

    artifact = bucket_resource(artifact_bucket, "bundles")
    backup = bucket_resource(backup_bucket, "repos")
    pages = bucket_resource(pages_bucket, "pages")
    regional = {"StringEquals": {"aws:RequestedRegion": region}}
    owned = {"StringEquals": {"s3:ResourceAccount": account, "aws:RequestedRegion": region}}
    statements = []

    def add(sid, actions, resources, condition):
        statements.append({"Sid": sid, "Effect": "Allow", "Action": actions,
                           "Resource": resources, "Condition": condition})

    if component == "storage":
        # LocationConstraint is absent for us-east-1. A regional endpoint alone
        # does not constrain where a CreateBucket request places its bucket.
        location = {"StringEquals": {"aws:PrincipalAccount": account}}
        if region == "us-east-1":
            location["Null"] = {"s3:LocationConstraint": "true"}
        else:
            location["StringEquals"]["s3:LocationConstraint"] = region
        add("CreateInstallationBuckets", ["s3:CreateBucket"], [artifact, backup, pages], location)
        add("ManageOwnedInstallationBuckets", BUCKET_ACTIONS, [artifact, backup, pages], owned)
        add("UploadControlPlaneReleases", ["s3:GetObject", "s3:PutObject", "s3:AbortMultipartUpload",
                                            "s3:ListMultipartUploadParts"],
            [artifact + "/releases/control-plane/*.tar.gz", artifact + "/releases/installer/*.sh"], owned)
    elif component == "operations":
        if not controller_instance or not re.fullmatch(r"i-(?:[a-f0-9]{8}|[a-f0-9]{17})", controller_instance):
            raise ValueError("operations requires an exact controller EC2 instance ID")
        add("WriteHostConfiguration", ["secretsmanager:GetSecretValue", "secretsmanager:PutSecretValue"],
            [f"arn:aws:secretsmanager:{region}:{account}:secret:{name}-{suffix}-??????"
             for suffix in ("host-config", "log-ingest")], regional)
        add("UpgradeController", ["ssm:SendCommand"],
            [f"arn:aws:ec2:{region}:{account}:instance/{controller_instance}",
             f"arn:aws:ssm:{region}::document/AWS-RunShellScript"], regional)
        # Security alarms on the exported audit log (infra/aws/security-alarms.tf).
        # The exact log group and alarm names scope them. The grant can't read
        # events, and it can't silence other alarms.
        group = f"arn:aws:logs:{region}:{account}:log-group:/{name}/audit"
        add("ManageAuditMetricFilters", ["logs:PutMetricFilter", "logs:DeleteMetricFilter", "logs:DescribeMetricFilters"],
            [group, group + ":*"], regional)
        add("ManageSecurityAlarms",
            ["cloudwatch:PutMetricAlarm", "cloudwatch:DeleteAlarms", "cloudwatch:ListTagsForResource",
             "cloudwatch:TagResource", "cloudwatch:UntagResource"],
            [f"arn:aws:cloudwatch:{region}:{account}:alarm:{name}-security-*"], regional)
        add("DescribeAlarms", ["cloudwatch:DescribeAlarms"], [f"arn:aws:cloudwatch:{region}:{account}:alarm:*"], regional)
        # GetCommandInvocation has no resource-level authorization. It can
        # expose other command outputs in this account/region; disclose this.
        add("ReadCommandResults", ["ssm:GetCommandInvocation"], ["*"], regional)
    else:
        raise ValueError("component must be storage or operations")
    document = {"Version": "2012-10-17", "Statement": statements}
    if len(json.dumps(document, separators=(",", ":"))) > 6144:
        raise ValueError("component exceeds managed-policy size limit")
    return document


def simulation_cases(account, region, prefix, environment, component,
                     artifact_bucket=None, backup_bucket=None, controller_instance=None, pages_bucket=None):
    name = f"{prefix}-{environment}"
    artifact = "arn:aws:s3:::" + (artifact_bucket or f"{name}-bundles-example")
    backup = "arn:aws:s3:::" + (backup_bucket or f"{name}-repos-example")
    pages = "arn:aws:s3:::" + (pages_bucket or f"{name}-pages-example")
    context = {"s3:ResourceAccount": account, "aws:RequestedRegion": region}
    wrong_region = "us-west-2" if region != "us-west-2" else "us-east-1"
    if component == "storage":
        creation = {"aws:PrincipalAccount": account}
        if region != "us-east-1":
            creation["s3:LocationConstraint"] = region
        return [
            ("create-installation-bucket", "s3:CreateBucket", artifact, creation, "allowed"),
            ("create-other-region", "s3:CreateBucket", artifact,
             dict(creation, **{"s3:LocationConstraint": wrong_region}), "implicitDeny"),
            ("create-from-other-account", "s3:CreateBucket", artifact,
             dict(creation, **{"aws:PrincipalAccount": "999999999999" if account != "999999999999" else "888888888888"}), "implicitDeny"),
            ("create-unrelated-bucket", "s3:CreateBucket", "arn:aws:s3:::other-application", creation, "implicitDeny"),
            ("configure-artifacts", "s3:PutBucketVersioning", artifact, context, "allowed"),
            ("configure-backups", "s3:PutEncryptionConfiguration", backup, context, "allowed"),
            ("create-pages-bucket", "s3:CreateBucket", pages, creation, "allowed"),
            ("set-pages-bucket-policy", "s3:PutBucketPolicy", pages, context, "allowed"),
            ("read-page", "s3:GetObject", pages + "/prj_example/live.html", context, "implicitDeny"),
            ("replace-page", "s3:PutObject", pages + "/prj_example/live.html", context, "implicitDeny"),
            ("configure-foreign-bucket", "s3:PutBucketPolicy", artifact,
             dict(context, **{"s3:ResourceAccount": "999999999999" if account != "999999999999" else "888888888888"}), "implicitDeny"),
            ("configure-bucket-without-owner", "s3:PutBucketPolicy", artifact,
             {"aws:RequestedRegion": region}, "implicitDeny"),
            ("upload-release", "s3:PutObject", artifact + "/releases/control-plane/example.tar.gz", context, "allowed"),
            ("upload-installer", "s3:PutObject", artifact + "/releases/installer/example.sh", context, "allowed"),
            ("upload-project-bundle", "s3:PutObject", artifact + "/prj_example/deploy.zip", context, "implicitDeny"),
            ("read-backup-data", "s3:GetObject", backup + "/repos/prj_example.tar.gz", context, "implicitDeny"),
            ("delete-release-version", "s3:DeleteObjectVersion", artifact + "/releases/installer/example.sh", context, "implicitDeny"),
            ("delete-bucket", "s3:DeleteBucket", artifact, context, "implicitDeny"),
            ("configure-bucket-other-region", "s3:PutBucketPolicy", artifact,
             dict(context, **{"aws:RequestedRegion": wrong_region}), "implicitDeny"),
        ]
    context = {"aws:RequestedRegion": region}
    secret = f"arn:aws:secretsmanager:{region}:{account}:secret:{name}-host-config-ABC123"
    instance = f"arn:aws:ec2:{region}:{account}:instance/{controller_instance}"
    other_instance = "i-fffffffffffffffff" if controller_instance != "i-fffffffffffffffff" else "i-eeeeeeeeeeeeeeeee"
    document = f"arn:aws:ssm:{region}::document/AWS-RunShellScript"
    audit = f"arn:aws:logs:{region}:{account}:log-group:/{name}/audit"
    alarm = f"arn:aws:cloudwatch:{region}:{account}:alarm:{name}-security-new-administrator"
    return [
        ("write-host-config", "secretsmanager:PutSecretValue", secret, context, "allowed"),
        ("read-log-ingest", "secretsmanager:GetSecretValue", secret.replace("host-config", "log-ingest"), context, "allowed"),
        ("read-similarly-named-secret", "secretsmanager:GetSecretValue", secret.replace("host-config-", "host-config-other-"), context, "implicitDeny"),
        ("delete-config", "secretsmanager:DeleteSecret", secret, context, "implicitDeny"),
        ("command-controller", "ssm:SendCommand", instance, context, "allowed"),
        ("command-other-instance", "ssm:SendCommand", instance.rsplit("/", 1)[0] + "/" + other_instance, context, "implicitDeny"),
        ("use-shell-document", "ssm:SendCommand", document, context, "allowed"),
        ("use-other-document", "ssm:SendCommand", document.replace("AWS-RunShellScript", "AWS-RunPowerShellScript"), context, "implicitDeny"),
        ("command-other-region", "ssm:SendCommand", instance, {"aws:RequestedRegion": wrong_region}, "implicitDeny"),
        ("read-command-result", "ssm:GetCommandInvocation", "*", context, "allowed"),
        ("set-audit-metric-filter", "logs:PutMetricFilter", audit, context, "allowed"),
        ("filter-other-log-group", "logs:PutMetricFilter", audit.replace("/audit", "/other"), context, "implicitDeny"),
        ("read-audit-events", "logs:GetLogEvents", audit + ":log-stream:x", context, "implicitDeny"),
        ("set-security-alarm", "cloudwatch:PutMetricAlarm", alarm, context, "allowed"),
        ("change-other-alarm", "cloudwatch:PutMetricAlarm", alarm.replace(f"{name}-security", "other"), context, "implicitDeny"),
        ("read-alarms", "cloudwatch:DescribeAlarms", alarm, context, "allowed"),
        ("start-interactive-session", "ssm:StartSession", instance, context, "implicitDeny"),
    ]


def simulate(document, cases):
    results = []
    for label, action, resource, context, expected in cases:
        request = {"PolicyInputList": [json.dumps(document)], "ActionNames": [action], "ResourceArns": [resource],
                   "ContextEntries": [{"ContextKeyName": key, "ContextKeyValues": [value], "ContextKeyType": "string"}
                                      for key, value in context.items()]}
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
    return {"scope": "Identity-policy simulation only; no resources created", "results": results}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--account-id", required=True)
    parser.add_argument("--region", required=True)
    parser.add_argument("--environment", required=True)
    parser.add_argument("--name-prefix", default="app2it")
    parser.add_argument("--component", required=True, choices=["storage", "operations"])
    parser.add_argument("--artifact-bucket")
    parser.add_argument("--backup-bucket")
    parser.add_argument("--pages-bucket")
    parser.add_argument("--controller-instance-id")
    parser.add_argument("--simulate", action="store_true")
    args = parser.parse_args()
    values = (args.account_id, args.region, args.name_prefix, args.environment, args.component,
              args.artifact_bucket, args.backup_bucket, args.controller_instance_id, args.pages_bucket)
    try:
        policy = generate(*values)
        print(json.dumps(simulate(policy, simulation_cases(*values)) if args.simulate else policy, indent=2))
    except ValueError as error:
        parser.error(str(error))
    except (subprocess.SubprocessError, RuntimeError) as error:
        parser.exit(1, f"Simulation failed: {error}\n")
