#!/usr/bin/env python3
"""Generate the database (Aurora or RDS for PostgreSQL) components of the installer identity grant.

Generation is offline. --simulate uses only the read-only IAM policy simulator.
Deleting a cluster or a postgres instance is intentionally absent: uninstall needs a separate customer grant.
This does not constitute a full installer policy.
"""
import argparse
import json
import re
import subprocess

ENGINES = ("aurora", "postgres")  # database_engine in infra/aws/variables.tf
COMPONENTS = ("database-create", "database-manage", "database-guards")
OWNER = "app2it:installation"
# Name-scoped refresh reads, paired with the resource each action supports.
READS = {
    "cluster": ["DescribeDBClusters", "DescribeDBClusterSnapshots", "ListTagsForResource"],
    "db": ["DescribeDBInstances", "ListTagsForResource"],
    "subgrp": ["DescribeDBSubnetGroups", "ListTagsForResource"],
    "cluster-pg": ["DescribeDBClusterParameterGroups", "DescribeDBClusterParameters", "ListTagsForResource"],
    "cluster-snapshot": ["DescribeDBClusterSnapshots", "ListTagsForResource"],
}


def names(account, region, name):
    base = f"arn:aws:rds:{region}:{account}:"
    return {
        "cluster": base + f"cluster:{name}-aurora",
        "db": base + f"db:{name}-aurora-writer",
        # The one instance of an installation with database_engine = "postgres".
        "postgres": base + f"db:{name}-postgres",
        "any-db": base + "db:*",
        "subgrp": base + f"subgrp:{name}-aurora",
        # The family suffix changes on a major upgrade (create-before-destroy).
        "cluster-pg": base + f"cluster-pg:{name}-aurora*",
        "cluster-snapshot": base + f"cluster-snapshot:{name}-aurora-*",
        # AWS-owned defaults the writer uses; they cannot be modified or tagged.
        "pg": base + "pg:default.aurora-postgresql*",
        "og": base + "og:default:aurora-postgresql-*",
        "postgres-pg": base + "pg:default.postgres*",
        "postgres-og": base + "og:default:postgres-*",
    }


def validate(account, region, prefix, environment, kms_key_arn):
    if not re.fullmatch(r"[0-9]{12}", account):
        raise ValueError("account must be twelve digits")
    if not re.fullmatch(r"[a-z]{2}-[a-z]+(?:-[a-z]+)?-[0-9]+", region) or region.startswith(("cn-", "us-gov-", "us-iso")):
        raise ValueError("region must be a commercial AWS region name")
    if not all(re.fullmatch(r"[a-z0-9-]+", v) for v in (prefix, environment)):
        raise ValueError("prefix/environment must contain only a-z, 0-9 and -")
    if len(f"{prefix}-{environment}") > 23:
        raise ValueError("combined prefix/environment must be at most 23 characters")
    if kms_key_arn and not re.fullmatch(rf"arn:aws:kms:{re.escape(region)}:[0-9]{{12}}:key/[0-9a-f-]{{36}}", kms_key_arn):
        raise ValueError("database KMS key must be an exact key ARN in the installation region")


def generate_postgres(add, arn, component, account, region, name, add_keys):
    """The grant for one RDS for PostgreSQL instance. It uses AWS's default groups."""
    regional = {"aws:RequestedRegion": region}
    request = dict(regional, **{f"aws:RequestTag/{OWNER}": name})
    owned = dict(regional, **{f"aws:ResourceTag/{OWNER}": name})
    both = [arn["postgres"], arn["subgrp"]]
    if component == "database-create":
        add("CreatePostgres", "rds", ["CreateDBInstance"], [arn["postgres"]],
            {"StringEquals": dict(request, **{"rds:DatabaseEngine": "postgres"}),
             "Bool": {"rds:StorageEncrypted": "true", "rds:ManageMasterUserPassword": "true",
                      "rds:PubliclyAccessible": "false"}})
        add("CreateSubnetGroup", "rds", ["CreateDBSubnetGroup"], [arn["subgrp"]], {"StringEquals": request})
        add("UseOwnedSubnetGroup", "rds", ["CreateDBInstance", "ModifyDBInstance"], [arn["subgrp"]], {"StringEquals": owned})
        add("UseDefaultGroups", "rds", ["CreateDBInstance", "ModifyDBInstance"],
            [arn["postgres-pg"], arn["postgres-og"]], {"StringEquals": regional})
        # Only RDS can set aws:-prefixed tags, so this is the RDS-created secret.
        add("CreateMasterSecret", "secretsmanager", ["CreateSecret", "TagResource"],
            [f"arn:aws:secretsmanager:{region}:{account}:secret:rds!db-*"],
            {"StringEquals": dict(regional, **{"aws:RequestTag/aws:rds:primaryDBInstanceArn": arn["postgres"]})})
        add_keys()
    elif component == "database-manage":
        # Unlike the Aurora writer, this instance holds the data: no deletion.
        add("ManageOwnedPostgres", "rds", ["ModifyDBInstance", "RebootDBInstance", "StartDBInstance", "StopDBInstance"],
            [arn["postgres"]], {"StringEquals": owned})
        add("ManageOwnedSubnetGroup", "rds", ["ModifyDBSubnetGroup", "DeleteDBSubnetGroup"],
            [arn["subgrp"]], {"StringEquals": owned})
        # The provider looks the instance up by its AWS-assigned ID, which RDS
        # authorizes as a list of every instance (AWS test, December 29, 2026).
        add("ReadPostgres", "rds", ["DescribeDBInstances"], [arn["any-db"]], {"StringEquals": regional})
        add("ReadPostgresTags", "rds", ["ListTagsForResource"], [arn["postgres"]], {"StringEquals": regional})
        add("ReadSubgrp", "rds", READS["subgrp"], [arn["subgrp"]], {"StringEquals": regional})
        # Terraform looks up the newest minor version.
        add("ReadEngineVersions", "rds", ["DescribeDBEngineVersions"], ["*"], {"StringEquals": regional})
    elif component == "database-guards":
        add("TagNewResources", "rds", ["AddTagsToResource"], both, {"StringEquals": request})
        add("UpdateOwnedTags", "rds", ["AddTagsToResource", "RemoveTagsFromResource"], both, {"StringEquals": owned})
        add("PreventOwnershipReplacement", "rds", ["AddTagsToResource"], both,
            {"StringEquals": regional, "Null": {f"aws:RequestTag/{OWNER}": "false"},
             "StringNotEquals": {f"aws:RequestTag/{OWNER}": name}}, "Deny")
        add("PreventOwnershipRemoval", "rds", ["RemoveTagsFromResource"], both,
            {"StringEquals": regional, "ForAnyValue:StringEquals": {"aws:TagKeys": [OWNER]}}, "Deny")
        # An ordinary change passes this, and taking over the password doesn't
        # (AWS test, December 29, 2026).
        add("RequireManagedPassword", "rds", ["CreateDBInstance", "ModifyDBInstance"], [arn["postgres"]],
            {"Bool": {"rds:ManageMasterUserPassword": "false"}}, "Deny")


def generate(account, region, prefix, environment, component, kms_key_arn="", engine="aurora"):
    validate(account, region, prefix, environment, kms_key_arn)
    if engine not in ENGINES:
        raise ValueError("database engine must be one of " + ", ".join(ENGINES))
    if component not in COMPONENTS:
        raise ValueError("component must be one of " + ", ".join(COMPONENTS))
    name = f"{prefix}-{environment}"
    arn = names(account, region, name)
    owned_kinds = ("cluster", "db", "subgrp", "cluster-pg", "cluster-snapshot")
    regional = {"aws:RequestedRegion": region}
    request = dict(regional, **{f"aws:RequestTag/{OWNER}": name})
    owned = dict(regional, **{f"aws:ResourceTag/{OWNER}": name})
    statements = []

    def add(sid, service, actions, resources, condition, effect="Allow"):
        statements.append({"Sid": sid, "Effect": effect, "Action": [f"{service}:{a}" for a in actions],
                           "Resource": resources, "Condition": condition})

    def add_keys():
        keys = f"arn:aws:kms:{region}:{account}:key/*"
        add("DescribeAwsManagedKeys", "kms", ["DescribeKey"], [keys],
            {"StringEquals": regional,
             "ForAnyValue:StringEquals": {"kms:ResourceAliases": ["alias/aws/rds", "alias/aws/secretsmanager"]}})
        if kms_key_arn:
            add("DescribeDatabaseKey", "kms", ["DescribeKey"], [kms_key_arn], {"StringEquals": regional})
            add("UseDatabaseKey", "kms", ["CreateGrant"], [kms_key_arn],
                {"StringEquals": dict(regional, **{"kms:ViaService": f"rds.{region}.amazonaws.com"}),
                 "Bool": {"kms:GrantIsForAWSResource": "true"}})

    if engine == "postgres":
        generate_postgres(add, arn, component, account, region, name, add_keys)
    elif component == "database-create":
        # New resources carry the ownership tag; RDS also authorizes those tags
        # as AddTagsToResource. Existing dependencies need the ownership tag.
        add("CreateCluster", "rds", ["CreateDBCluster"], [arn["cluster"]],
            {"StringEquals": dict(request, **{"rds:DatabaseEngine": "aurora-postgresql"}),
             "Bool": {"rds:StorageEncrypted": "true", "rds:ManageMasterUserPassword": "true"}})
        add("CreateWriter", "rds", ["CreateDBInstance"], [arn["db"]],
            {"StringEquals": request, "Bool": {"rds:PubliclyAccessible": "false"}})
        add("CreateSubnetGroup", "rds", ["CreateDBSubnetGroup"], [arn["subgrp"]], {"StringEquals": request})
        add("CreateParameterGroup", "rds", ["CreateDBClusterParameterGroup"], [arn["cluster-pg"]], {"StringEquals": request})
        add("CreateSnapshot", "rds", ["CreateDBClusterSnapshot"], [arn["cluster-snapshot"]], {"StringEquals": request})
        add("UseOwnedSubnetGroup", "rds", ["CreateDBCluster", "CreateDBInstance", "ModifyDBInstance"],
            [arn["subgrp"]], {"StringEquals": owned})
        add("UseOwnedParameterGroup", "rds", ["CreateDBCluster", "ModifyDBCluster"], [arn["cluster-pg"]], {"StringEquals": owned})
        add("UseOwnedCluster", "rds", ["CreateDBInstance", "CreateDBClusterSnapshot"],
            [arn["cluster"]], {"StringEquals": owned})
        add("UseDefaultInstanceGroups", "rds", ["CreateDBInstance", "ModifyDBCluster", "ModifyDBInstance"],
            [arn["pg"], arn["og"]], {"StringEquals": regional})
        add("UseDefaultOptionGroup", "rds", ["CreateDBCluster"], [arn["og"]], {"StringEquals": regional})
        # RDS creates the managed master secret with the caller's permissions.
        secret = f"arn:aws:secretsmanager:{region}:{account}:secret:rds!cluster-*"
        # Only RDS can set aws:-prefixed tags, so this is the RDS-created secret.
        add("CreateClusterMasterSecret", "secretsmanager", ["CreateSecret", "TagResource"], [secret],
            {"StringEquals": dict(regional, **{"aws:RequestTag/aws:rds:primaryDBClusterArn": arn["cluster"]})})
        add_keys()
    elif component == "database-manage":
        add("ManageOwnedCluster", "rds", ["ModifyDBCluster", "StartDBCluster", "StopDBCluster"],
            [arn["cluster"]], {"StringEquals": owned})
        add("ManageOwnedWriter", "rds", ["ModifyDBInstance", "RebootDBInstance", "DeleteDBInstance"],
            [arn["db"]], {"StringEquals": owned})
        add("ManageOwnedSubnetGroup", "rds", ["ModifyDBSubnetGroup", "DeleteDBSubnetGroup"],
            [arn["subgrp"]], {"StringEquals": owned})
        add("ManageOwnedParameterGroup", "rds",
            ["ModifyDBClusterParameterGroup", "ResetDBClusterParameterGroup", "DeleteDBClusterParameterGroup"],
            [arn["cluster-pg"]], {"StringEquals": owned})
        for kind, actions in READS.items():
            add("Read" + kind.title().replace("-", ""), "rds", actions, [arn[kind]], {"StringEquals": regional})
        # The provider's cluster refresh lists global clusters by member ARN.
        add("ReadGlobalClusterMembership", "rds", ["DescribeGlobalClusters"], ["*"], {"StringEquals": regional})
    elif component == "database-guards":
        add("TagNewResources", "rds", ["AddTagsToResource"], [arn[k] for k in owned_kinds], {"StringEquals": request})
        add("UpdateOwnedTags", "rds", ["AddTagsToResource", "RemoveTagsFromResource"],
            [arn[k] for k in owned_kinds], {"StringEquals": owned})
        add("PreventOwnershipReplacement", "rds", ["AddTagsToResource"], [arn[k] for k in owned_kinds],
            {"StringEquals": regional, "Null": {f"aws:RequestTag/{OWNER}": "false"},
             "StringNotEquals": {f"aws:RequestTag/{OWNER}": name}}, "Deny")
        add("PreventOwnershipRemoval", "rds", ["RemoveTagsFromResource"], [arn[k] for k in owned_kinds],
            {"StringEquals": regional, "ForAnyValue:StringEquals": {"aws:TagKeys": [OWNER]}}, "Deny")
        # A known master password would bypass the managed-secret boundary. Aurora
        # member instances report the key as false (AWS acceptance, Oct 17), and only
        # the cluster owns the master password, so the cluster is what is guarded.
        add("RequireManagedPasswordCluster", "rds", ["CreateDBCluster", "ModifyDBCluster"], [arn["cluster"]],
            {"Bool": {"rds:ManageMasterUserPassword": "false"}}, "Deny")
    document = {"Version": "2012-10-17", "Statement": statements}
    if len(json.dumps(document, separators=(",", ":"))) > 6144:
        raise ValueError("component exceeds managed-policy size limit")
    return document


def simulate(documents, account, region, prefix, environment, kms_key_arn="", engine="aurora"):
    name = f"{prefix}-{environment}"
    arn = names(account, region, name)
    concrete = dict(arn, **{"cluster-pg": arn["cluster-pg"].replace("*", "18"),
                            "cluster-snapshot": arn["cluster-snapshot"].replace("*", "pre-upgrade"),
                            "pg": arn["pg"].replace("*", "18"), "og": arn["og"].replace("*", "18"),
                            "postgres-pg": arn["postgres-pg"].replace("*", "18"),
                            "postgres-og": arn["postgres-og"].replace("*", "18")})
    other = f"arn:aws:rds:{region}:{account}:cluster:other-aurora"
    regional = {"aws:RequestedRegion": region}
    tagged = dict(regional, **{f"aws:RequestTag/{OWNER}": name})
    owned = dict(regional, **{f"aws:ResourceTag/{OWNER}": name})
    create = dict(tagged, **{"rds:DatabaseEngine": "aurora-postgresql", "rds:StorageEncrypted": "true",
                             "rds:ManageMasterUserPassword": "true"})
    secret = f"arn:aws:secretsmanager:{region}:{account}:secret:rds!cluster-example-AbCdEf"
    postgres_secret = f"arn:aws:secretsmanager:{region}:{account}:secret:rds!db-example-AbCdEf"
    postgres = dict(create, **{"rds:DatabaseEngine": "postgres", "rds:PubliclyAccessible": "false"})
    key = f"arn:aws:kms:{region}:{account}:key/11111111-1111-1111-1111-111111111111"
    cases = [
        ("create-cluster", "rds:CreateDBCluster", concrete["cluster"], create, "allowed"),
        ("reject-untagged-cluster", "rds:CreateDBCluster", concrete["cluster"],
         {k: v for k, v in create.items() if not k.startswith("aws:RequestTag")}, "implicitDeny"),
        ("reject-unencrypted-cluster", "rds:CreateDBCluster", concrete["cluster"],
         dict(create, **{"rds:StorageEncrypted": "false"}), "implicitDeny"),
        ("reject-mysql-cluster", "rds:CreateDBCluster", concrete["cluster"],
         dict(create, **{"rds:DatabaseEngine": "aurora-mysql"}), "implicitDeny"),
        ("reject-unmanaged-password", "rds:CreateDBCluster", concrete["cluster"],
         dict(create, **{"rds:ManageMasterUserPassword": "false"}), "explicitDeny"),
        ("reject-other-cluster", "rds:CreateDBCluster", other, create, "implicitDeny"),
        ("use-owned-subnet-group", "rds:CreateDBCluster", concrete["subgrp"], owned, "allowed"),
        ("reject-unowned-subnet-group", "rds:CreateDBCluster", concrete["subgrp"], tagged, "implicitDeny"),
        ("use-default-option-group", "rds:CreateDBInstance", concrete["og"], regional, "allowed"),
        ("create-writer", "rds:CreateDBInstance", concrete["db"],
         dict(tagged, **{"rds:PubliclyAccessible": "false"}), "allowed"),
        ("reject-public-writer", "rds:CreateDBInstance", concrete["db"],
         dict(tagged, **{"rds:PubliclyAccessible": "true"}), "implicitDeny"),
        ("create-parameter-group", "rds:CreateDBClusterParameterGroup", concrete["cluster-pg"], tagged, "allowed"),
        ("tag-new-parameter-group", "rds:AddTagsToResource", concrete["cluster-pg"], tagged, "allowed"),
        ("modify-owned-cluster", "rds:ModifyDBCluster", concrete["cluster"], owned, "allowed"),
        ("reject-unowned-cluster-modify", "rds:ModifyDBCluster", concrete["cluster"], regional, "implicitDeny"),
        ("reject-password-unmanage", "rds:ModifyDBCluster", concrete["cluster"],
         dict(owned, **{"rds:ManageMasterUserPassword": "false"}), "explicitDeny"),
        ("stop-owned-cluster", "rds:StopDBCluster", concrete["cluster"], owned, "allowed"),
        ("reject-cluster-delete", "rds:DeleteDBCluster", concrete["cluster"], owned, "implicitDeny"),
        ("reject-snapshot-delete", "rds:DeleteDBClusterSnapshot", concrete["cluster-snapshot"], owned, "implicitDeny"),
        ("delete-owned-writer", "rds:DeleteDBInstance", concrete["db"], owned, "allowed"),
        ("delete-owned-parameter-group", "rds:DeleteDBClusterParameterGroup", concrete["cluster-pg"], owned, "allowed"),
        ("snapshot-owned-cluster", "rds:CreateDBClusterSnapshot", concrete["cluster"], owned, "allowed"),
        ("create-tagged-snapshot", "rds:CreateDBClusterSnapshot", concrete["cluster-snapshot"], tagged, "allowed"),
        ("reject-ownership-change", "rds:AddTagsToResource", concrete["cluster"],
         dict(owned, **{f"aws:RequestTag/{OWNER}": "other"}), "explicitDeny"),
        ("reject-ownership-removal", "rds:RemoveTagsFromResource", concrete["cluster"],
         dict(owned, **{"aws:TagKeys": [OWNER]}), "explicitDeny"),
        ("remove-other-tag", "rds:RemoveTagsFromResource", concrete["cluster"],
         dict(owned, **{"aws:TagKeys": ["Name"]}), "allowed"),
        ("read-cluster", "rds:DescribeDBClusters", concrete["cluster"], regional, "allowed"),
        ("reject-other-region", "rds:DescribeDBClusters", concrete["cluster"],
         {"aws:RequestedRegion": "us-west-2" if region != "us-west-2" else "us-east-1"}, "implicitDeny"),
        ("read-global-membership", "rds:DescribeGlobalClusters", "*", regional, "allowed"),
        ("create-master-secret", "secretsmanager:CreateSecret", secret,
         dict(regional, **{"aws:RequestTag/aws:rds:primaryDBClusterArn": arn["cluster"]}), "allowed"),
        ("reject-other-cluster-secret", "secretsmanager:CreateSecret", secret,
         dict(regional, **{"aws:RequestTag/aws:rds:primaryDBClusterArn": other}), "implicitDeny"),
        ("reject-plain-secret", "secretsmanager:CreateSecret",
         f"arn:aws:secretsmanager:{region}:{account}:secret:{name}-other-AbCdEf", regional, "implicitDeny"),
        ("describe-rds-managed-key", "kms:DescribeKey", key,
         dict(regional, **{"kms:ResourceAliases": ["alias/aws/rds"]}), "allowed"),
        ("reject-other-key", "kms:DescribeKey", key,
         dict(regional, **{"kms:ResourceAliases": ["alias/other"]}), "implicitDeny"),
    ]
    if kms_key_arn:
        via = dict(regional, **{"kms:ViaService": f"rds.{region}.amazonaws.com", "kms:GrantIsForAWSResource": "true"})
        cases.extend([
            ("grant-database-key-to-rds", "kms:CreateGrant", kms_key_arn, via, "allowed"),
            ("reject-direct-key-grant", "kms:CreateGrant", kms_key_arn,
             dict(via, **{"kms:GrantIsForAWSResource": "false"}), "implicitDeny"),
        ])
    if engine == "postgres":
        shared = {"describe-rds-managed-key", "reject-other-key", "reject-plain-secret", "grant-database-key-to-rds",
                  "reject-direct-key-grant"}
        cases = [case for case in cases if case[0] in shared] + [
            ("create-postgres", "rds:CreateDBInstance", concrete["postgres"], postgres, "allowed"),
            ("reject-public-postgres", "rds:CreateDBInstance", concrete["postgres"],
             dict(postgres, **{"rds:PubliclyAccessible": "true"}), "implicitDeny"),
            ("reject-unencrypted-postgres", "rds:CreateDBInstance", concrete["postgres"],
             dict(postgres, **{"rds:StorageEncrypted": "false"}), "implicitDeny"),
            ("reject-mysql-postgres", "rds:CreateDBInstance", concrete["postgres"],
             dict(postgres, **{"rds:DatabaseEngine": "mysql"}), "implicitDeny"),
            ("reject-postgres-password", "rds:ModifyDBInstance", concrete["postgres"],
             dict(owned, **{"rds:ManageMasterUserPassword": "false"}), "explicitDeny"),
            ("use-default-postgres-parameters", "rds:CreateDBInstance", concrete["postgres-pg"], regional, "allowed"),
            ("use-default-postgres-options", "rds:CreateDBInstance", concrete["postgres-og"], regional, "allowed"),
            ("modify-owned-postgres", "rds:ModifyDBInstance", concrete["postgres"],
             dict(owned, **{"rds:ManageMasterUserPassword": "true"}), "allowed"),
            ("stop-owned-postgres", "rds:StopDBInstance", concrete["postgres"], owned, "allowed"),
            ("reject-postgres-delete", "rds:DeleteDBInstance", concrete["postgres"], owned, "implicitDeny"),
            ("create-postgres-secret", "secretsmanager:CreateSecret", postgres_secret,
             dict(regional, **{"aws:RequestTag/aws:rds:primaryDBInstanceArn": arn["postgres"]}), "allowed"),
            ("reject-other-postgres-secret", "secretsmanager:CreateSecret", postgres_secret,
             dict(regional, **{"aws:RequestTag/aws:rds:primaryDBInstanceArn": arn["postgres"] + "-other"}), "implicitDeny"),
            ("tag-new-postgres", "rds:AddTagsToResource", concrete["postgres"], tagged, "allowed"),
            ("reject-ownership-removal", "rds:RemoveTagsFromResource", concrete["postgres"],
             dict(owned, **{"aws:TagKeys": [OWNER]}), "explicitDeny"),
            ("list-postgres", "rds:DescribeDBInstances", arn["any-db"], regional, "allowed"),
            ("reject-other-postgres-change", "rds:ModifyDBInstance", arn["postgres"] + "-other", owned, "implicitDeny"),
            ("read-engine-versions", "rds:DescribeDBEngineVersions", "*", regional, "allowed"),
            ("reject-aurora", "rds:CreateDBCluster", concrete["cluster"], create, "implicitDeny"),
        ]
    results = []
    for label, action, resource, context, expected in cases:
        bools = {"rds:StorageEncrypted", "rds:ManageMasterUserPassword", "rds:PubliclyAccessible", "kms:GrantIsForAWSResource"}
        request = {"PolicyInputList": [json.dumps(d) for d in documents], "ActionNames": [action],
                   "ResourceArns": [resource], "ContextEntries": [
                       {"ContextKeyName": k, "ContextKeyValues": v if isinstance(v, list) else [v],
                        "ContextKeyType": "boolean" if k in bools else ("stringList" if isinstance(v, list) else "string")}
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
    return {"scope": "IAM simulation with synthetic context; no database resources created", "results": results}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--account-id", required=True)
    parser.add_argument("--region", required=True)
    parser.add_argument("--name-prefix", default="app2it")
    parser.add_argument("--environment", required=True)
    parser.add_argument("--database-kms-key-arn", default="", help="exact customer key from database_kms_key_arn, if set")
    parser.add_argument("--database-engine", choices=ENGINES, default="aurora", help="database_engine in the installation's tfvars")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--component", choices=COMPONENTS)
    mode.add_argument("--simulate", action="store_true")
    args = parser.parse_args()
    values = (args.account_id, args.region, args.name_prefix, args.environment)
    try:
        document = (simulate([generate(*values, c, args.database_kms_key_arn, args.database_engine) for c in COMPONENTS], *values,
                             args.database_kms_key_arn, args.database_engine)
                    if args.simulate else generate(*values, args.component, args.database_kms_key_arn, args.database_engine))
        print(json.dumps(document, indent=2))
    except ValueError as error:
        parser.error(str(error))
    except (subprocess.SubprocessError, RuntimeError) as error:
        parser.exit(1, f"Simulation failed: {error}\n")
