"""Offline Aurora policy guardrails checked against an AWS authorization snapshot."""
import importlib.util
import json
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("installer_database", ROOT / "scripts/installer-database-policy.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
KEY = "arn:aws:kms:us-east-1:123456789012:key/00000000-0000-0000-0000-000000000000"
GLOBAL_KEYS = {"aws:RequestedRegion", "aws:RequestTag/${TagKey}", "aws:TagKeys"}


def generate(component, **overrides):
    args = dict(account="123456789012", region="us-east-1", prefix="app2it", environment="prod",
                component=component, kms_key_arn=KEY)
    args.update(overrides)
    return module.generate(**args)


def statements(**overrides):
    return [s for c in module.COMPONENTS for s in generate(c, **overrides)["Statement"]]


def resource_kind(arn):
    service, rest = arn.split(":")[2], arn.split(":", 5)[5]
    if service == "rds":
        return rest.split(":")[0]
    return {"secretsmanager": "Secret", "kms": "key"}[service]


class DatabasePermissions(unittest.TestCase):
    def test_supported_resource_condition_pairs(self):
        snapshot = json.loads((ROOT / "scripts/testdata/database-authorization.json").read_text())
        for statement in statements() + statements(engine="postgres"):
            for action in statement["Action"]:
                resources = snapshot["actions"][action]
                for arn in statement["Resource"]:
                    if arn == "*":
                        # Only list reads whose provider calls name no resource.
                        self.assertIn(action, ("rds:DescribeGlobalClusters", "rds:DescribeDBEngineVersions"))
                        continue
                    kind = resource_kind(arn)
                    self.assertIn(kind, resources, (action, arn))
                    supported = set(resources[kind] + snapshot["actionConditions"][action]) | GLOBAL_KEYS
                    for condition in statement["Condition"].values():
                        for key in condition:
                            canonical = re.sub(r"^(aws:(?:Request|Resource)Tag)/.*$", r"\1/${TagKey}", key)
                            self.assertIn(canonical, supported, (action, kind, key))

    def test_names_match_terraform(self):
        terraform = (ROOT / "infra/aws/database.tf").read_text()
        arn = module.names("123456789012", "us-east-1", "app2it-prod")
        for declared, generated in [('cluster_identifier              = "${local.name}-aurora"', arn["cluster"]),
                                    ('identifier                 = "${local.name}-aurora-writer"', arn["db"]),
                                    ('name       = "${local.name}-aurora"', arn["subgrp"]),
                                    ('name   = "${local.name}-aurora${split(', arn["cluster-pg"])]:
            self.assertIn(declared, terraform)
            self.assertTrue(generated.split(":")[-1].startswith("app2it-prod-aurora"), generated)
        for resource in ("aws_db_subnet_group", "aws_rds_cluster_parameter_group", "aws_rds_cluster",
                         "aws_rds_cluster_instance"):
            body = terraform.split(f'resource "{resource}" "database"', 1)[1].split("\nresource ", 1)[0]
            self.assertIn("tags", body.split("lifecycle")[0], resource)
            self.assertRegex(body, r"tags\s+= local\.installation_tags", resource)

    def test_creation_requires_tags_and_safe_settings(self):
        create = {s["Sid"]: s for s in generate("database-create")["Statement"]}
        cluster = create["CreateCluster"]
        self.assertEqual(cluster["Resource"], ["arn:aws:rds:us-east-1:123456789012:cluster:app2it-prod-aurora"])
        self.assertEqual(cluster["Condition"]["StringEquals"]["aws:RequestTag/app2it:installation"], "app2it-prod")
        self.assertEqual(cluster["Condition"]["Bool"], {"rds:StorageEncrypted": "true", "rds:ManageMasterUserPassword": "true"})
        self.assertEqual(create["CreateWriter"]["Condition"]["Bool"], {"rds:PubliclyAccessible": "false"})
        for sid in ("UseOwnedSubnetGroup", "UseOwnedParameterGroup", "UseOwnedCluster"):
            self.assertNotIn("aws:RequestTag/app2it:installation", create[sid]["Condition"]["StringEquals"])
            self.assertNotIn("rds:CreateDBCluster" if sid == "UseOwnedCluster" else "rds:DeleteDBCluster", create[sid]["Action"])
        secret = create["CreateClusterMasterSecret"]
        self.assertEqual(secret["Resource"], ["arn:aws:secretsmanager:us-east-1:123456789012:secret:rds!cluster-*"])
        self.assertEqual(secret["Condition"]["StringEquals"]["aws:RequestTag/aws:rds:primaryDBClusterArn"],
                         cluster["Resource"][0])

    def test_postgres_instance_is_as_strict_as_aurora(self):
        terraform = (ROOT / "infra/aws/database.tf").read_text()
        body = terraform.split('resource "aws_db_instance" "database"', 1)[1].split("\nresource ", 1)[0]
        self.assertRegex(body, r'identifier\s+= "\$\{local\.name\}-postgres"')
        self.assertRegex(body, r"tags\s+= local\.installation_tags")
        self.assertNotIn("parameter_group_name", body)  # the policy allows only AWS's defaults
        create = {s["Sid"]: s for s in generate("database-create", engine="postgres")["Statement"]}
        postgres = create["CreatePostgres"]
        self.assertEqual(postgres["Resource"], ["arn:aws:rds:us-east-1:123456789012:db:app2it-prod-postgres"])
        self.assertEqual(postgres["Condition"]["StringEquals"]["aws:RequestTag/app2it:installation"], "app2it-prod")
        self.assertEqual(postgres["Condition"]["StringEquals"]["rds:DatabaseEngine"], "postgres")
        self.assertEqual(postgres["Condition"]["Bool"], {"rds:StorageEncrypted": "true",
                         "rds:ManageMasterUserPassword": "true", "rds:PubliclyAccessible": "false"})
        secret = create["CreateMasterSecret"]
        self.assertEqual(secret["Condition"]["StringEquals"]["aws:RequestTag/aws:rds:primaryDBInstanceArn"],
                         postgres["Resource"][0])
        everything = statements(engine="postgres")
        allowed = {a for s in everything if s["Effect"] == "Allow" for a in s["Action"]}
        for forbidden in ("rds:DeleteDBInstance", "rds:CreateDBCluster", "rds:RestoreDBInstanceFromDBSnapshot",
                          "secretsmanager:GetSecretValue", "kms:Decrypt"):
            self.assertNotIn(forbidden, allowed)
        guards = {s["Sid"]: s for s in everything if s["Effect"] == "Deny"}
        self.assertEqual(set(guards), {"PreventOwnershipReplacement", "PreventOwnershipRemoval", "RequireManagedPassword"})
        self.assertEqual(guards["RequireManagedPassword"]["Action"], ["rds:CreateDBInstance", "rds:ModifyDBInstance"])
        self.assertNotIn("postgres", json.dumps(statements()).replace("aurora-postgresql", ""))
        with self.assertRaises(ValueError):
            generate("database-create", engine="mysql")

    def test_no_data_destruction_or_password_bypass(self):
        actions = {a for s in statements() if s["Effect"] == "Allow" for a in s["Action"]}
        for forbidden in ("rds:DeleteDBCluster", "rds:DeleteDBClusterSnapshot", "rds:RestoreDBClusterFromSnapshot",
                          "rds:ModifyDBClusterSnapshotAttribute", "secretsmanager:GetSecretValue",
                          "secretsmanager:DeleteSecret", "kms:Decrypt"):
            self.assertNotIn(forbidden, actions)
        self.assertFalse([a for a in actions if "*" in a])
        guards = {s["Sid"]: s for s in generate("database-guards")["Statement"] if s["Effect"] == "Deny"}
        self.assertEqual(set(guards), {"PreventOwnershipReplacement", "PreventOwnershipRemoval",
                                       "RequireManagedPasswordCluster"})
        password = guards["RequireManagedPasswordCluster"]
        self.assertEqual(password["Condition"], {"Bool": {"rds:ManageMasterUserPassword": "false"}})
        self.assertEqual(password["Action"], ["rds:CreateDBCluster", "rds:ModifyDBCluster"])
        tags = [s for s in generate("database-guards")["Statement"] if s["Effect"] == "Allow"]
        for statement in tags:
            conditions = statement["Condition"]["StringEquals"]
            self.assertTrue("aws:RequestTag/app2it:installation" in conditions or "aws:ResourceTag/app2it:installation" in conditions)

    def test_key_grant_is_optional_and_bound_to_rds(self):
        self.assertNotIn("UseDatabaseKey", {s["Sid"] for s in generate("database-create", kms_key_arn="")["Statement"]})
        grant = next(s for s in generate("database-create")["Statement"] if s["Sid"] == "UseDatabaseKey")
        self.assertEqual(grant["Resource"], [KEY])
        self.assertEqual(grant["Condition"]["StringEquals"]["kms:ViaService"], "rds.us-east-1.amazonaws.com")
        self.assertEqual(grant["Condition"]["Bool"], {"kms:GrantIsForAWSResource": "true"})

    def test_scope_size_and_invalid_parameters(self):
        for statement in statements() + statements(engine="postgres"):
            if not statement["Sid"].startswith("RequireManagedPassword"):
                self.assertEqual(statement["Condition"]["StringEquals"]["aws:RequestedRegion"], "us-east-1")
            for arn in statement["Resource"]:
                self.assertTrue(arn == "*" or ":us-east-1:123456789012:" in arn, arn)
        for component in module.COMPONENTS:
            self.assertLessEqual(len(json.dumps(generate(component, prefix="abcdefghijklmnopqr"), separators=(",", ":"))), 6144)
        for case in [dict(account="*"), dict(region="us-gov-west-1"), dict(prefix="app2it*"), dict(environment="prod/x"),
                     dict(kms_key_arn="arn:aws:kms:us-east-1:123456789012:key/*"),
                     dict(kms_key_arn="arn:aws:kms:us-west-2:123456789012:key/00000000-0000-0000-0000-000000000000"),
                     dict(component="database")]:
            with self.subTest(case=case), self.assertRaises(ValueError):
                generate(**dict(dict(component="database-create"), **case))
