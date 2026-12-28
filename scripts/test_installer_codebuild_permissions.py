"""Offline checks of the CodeBuild installer grant, its boundary and the Terraform they match."""
import importlib.util
import json
from pathlib import Path
import re
import sys
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts"))
import policy_eval  # noqa: E402


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), ROOT / f"scripts/{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


module, assembly, boundary = load("installer-codebuild-policy"), load("installer-policy"), load("boundary-policy")
EXAMPLE = json.loads((ROOT / "docs/operators/examples/installer.json").read_text())
CONFIG = {k: v for k, v in EXAMPLE.items() if k != "codebuild_builds"}
ENABLED = dict(CONFIG, codebuild_builds=True)
VALUES = tuple(CONFIG[k] for k in ("account_id", "region", "name_prefix", "environment"))
NAME = f"{CONFIG['name_prefix']}-{CONFIG['environment']}"
TERRAFORM = (ROOT / "infra/aws/codebuild.tf").read_text()
GLOBAL_KEYS = {"aws:RequestedRegion", "aws:RequestTag/${TagKey}", "aws:TagKeys", "aws:CalledViaFirst"}
KINDS = {"role": "role", "project": "project", "log-group": "log-group", "stack": "stack"}


def statements():
    return [s for c in module.COMPONENTS for s in module.generate(*VALUES, c, CONFIG["platform_boundary_arn"])["Statement"]]


class CodeBuildPermissions(unittest.TestCase):
    def test_off_by_default_changes_nothing(self):
        off, manifest = assembly.assemble(CONFIG)
        self.assertEqual(off, assembly.assemble(dict(CONFIG, codebuild_builds=False))[0])
        self.assertFalse([c for c in manifest["components"] if c.startswith("codebuild")])
        self.assertNotIn("codebuild", json.dumps(off))
        self.assertNotRegex(json.dumps(boundary.platform(CONFIG)), "codebuild|sts:")

    def test_new_installations_choose_codebuild_in_both_examples(self):
        self.assertIs(EXAMPLE["codebuild_builds"], True)
        self.assertRegex((ROOT / "infra/aws/example.tfvars").read_text(), r"(?m)^enable_codebuild_builds = true$")

    def test_config_flag_must_be_boolean(self):
        with self.assertRaises(ValueError):
            assembly.validate(dict(CONFIG, codebuild_builds="yes"))

    def test_decisions_alone_and_packed_with_the_whole_grant(self):
        alone = [module.generate(*VALUES, c, CONFIG["platform_boundary_arn"]) for c in module.COMPONENTS]
        packed = list(assembly.assemble(ENABLED)[0].values())
        for documents in (alone, packed):
            for label, action, resource, context, expected in module.simulation_cases(*VALUES, CONFIG["platform_boundary_arn"]):
                with self.subTest(label, packed=documents is packed):
                    self.assertEqual(policy_eval.decide(documents, action, resource, context), expected)

    def test_other_regions_name_their_location(self):
        create = next(s for s in module.generate(VALUES[0], "eu-west-1", *VALUES[2:], "codebuild-storage",
                                                 CONFIG["platform_boundary_arn"])["Statement"] if s["Sid"] == "CreateTransferBucket")
        self.assertEqual(create["Condition"]["StringEquals"]["s3:LocationConstraint"], "eu-west-1")

    def test_supported_resource_condition_pairs(self):
        snapshot = json.loads((ROOT / "scripts/testdata/codebuild-authorization.json").read_text())
        for statement in statements():
            for action in statement["Action"]:
                if action.startswith("s3:"):
                    continue  # the same actions and conditions as installer-service-policy.py
                for arn in statement["Resource"]:
                    kind = KINDS[re.split(r"[:/]", arn.split(":", 5)[5])[0]]
                    self.assertIn(kind, snapshot["actions"][action], (action, arn))
                    supported = set(snapshot["actions"][action][kind] + snapshot["actionConditions"][action]) | GLOBAL_KEYS
                    for condition in statement.get("Condition", {}).values():
                        for key in condition:
                            canonical = re.sub(r"^(aws:(?:Request|Resource)Tag)/.*$", r"\1/${TagKey}", key)
                            self.assertIn(canonical, supported, (action, arn, key))

    def test_names_match_terraform(self):
        self.assertEqual(set(re.findall(r'name\s*=\s*"\$\{local\.name\}-(build-[a-z]+)"', TERRAFORM)), set(module.ROLE_SUFFIXES))
        for expected in ('bucket_prefix = "${local.name}-builds-"', '= "/${local.name}/builds"', '"${local.name}-codebuild"',
                         '= "${local.name}-builds"', 'Type = "AWS::CodeBuild::Project"'):
            self.assertIn(expected, TERRAFORM)
        arn = module.resources(*VALUES[:2], NAME)
        self.assertEqual(arn["project"].rsplit("/", 1)[1], f"{NAME}-builds")
        self.assertIn(f":stack/{NAME}-codebuild/", arn["stack"])
        for resource in ('"aws_iam_role" "codebuild"', '"aws_iam_role" "codebuild_transfer"', '"aws_cloudwatch_log_group" "codebuild"',
                         '"aws_cloudformation_stack" "codebuild"'):
            body = TERRAFORM.split(f"resource {resource}", 1)[1].split("\nresource ", 1)[0]
            self.assertRegex(body, r"\n  tags\s+= local\.installation_tags\n", resource)
            self.assertNotRegex(body, r"iam_role_arn|template_url")

    def test_boundary_covers_what_the_controller_needs_and_no_more(self):
        document = [boundary.platform(ENABLED)]
        account, region = VALUES[:2]
        project = f"arn:aws:codebuild:{region}:{account}:project/{NAME}-builds"
        transfer = f"arn:aws:iam::{account}:role/{NAME}-build-transfer"
        cases = [("codebuild:StartBuild", project, "allowed"), ("codebuild:StopBuild", project, "allowed"),
                 ("codebuild:BatchGetBuilds", project, "allowed"), ("codebuild:BatchGetProjects", project, "allowed"),
                 ("codebuild:StartBuild", project.replace("-builds", "-other"), "implicitDeny"),
                 ("codebuild:UpdateProject", project, "implicitDeny"),
                 ("sts:AssumeRole", transfer, "allowed"),
                 ("sts:AssumeRole", f"arn:aws:iam::{account}:role/Admin", "implicitDeny"),
                 ("sts:AssumeRole", f"arn:aws:iam::{account}:role/{NAME}-build-service", "implicitDeny")]
        for action, resource, expected in cases:
            with self.subTest(action, resource=resource):
                self.assertEqual(policy_eval.decide(document, action, resource, {}), expected)
        self.assertEqual(policy_eval.decide(document, "iam:PassRole", f"arn:aws:iam::{account}:role/{NAME}-build-service",
                                            {"iam:PassedToService": "codebuild.amazonaws.com"}), "implicitDeny")
        self.assertLessEqual(len(json.dumps(document[0], separators=(",", ":"))), 6144)

    def test_unsafe_inputs_fail(self):
        for index, value in ((0, "*"), (1, "us-gov-west-1"), (2, "app2it*"), (3, "x" * 23)):
            values = list(VALUES)
            values[index] = value
            with self.subTest(value), self.assertRaises(ValueError):
                module.generate(*values, "codebuild-roles", CONFIG["platform_boundary_arn"])
        for arn in ("arn:aws:iam::999999999999:policy/x", f"arn:aws:iam::{VALUES[0]}:policy/*"):
            with self.subTest(arn), self.assertRaises(ValueError):
                module.generate(*VALUES, "codebuild-roles", arn)


if __name__ == "__main__":
    unittest.main()
