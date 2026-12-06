"""Offline checks for approved compute policy scope and AWS condition support."""
import copy
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("installer_compute", ROOT / "scripts/installer-compute-policy.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
EXAMPLE = ROOT / "docs/operators/examples/installer-compute.json"


class ComputePermissions(unittest.TestCase):
    def setUp(self):
        self.config = module.read_config(EXAMPLE)

    def test_supported_action_resource_condition_pairs(self):
        reference = json.loads((ROOT / "scripts/testdata/ec2-compute-authorization.json").read_text())
        for component in ("compute-launch", "compute-manage"):
            for statement in module.generate(self.config, component)["Statement"]:
                for action in statement["Action"]:
                    self.assertNotIn("*", action)
                    action = action.removeprefix("ec2:")
                    resources = reference["actions"][action]
                    for arn in statement["Resource"]:
                        if arn == "*":
                            self.assertTrue(action.startswith("Describe"))
                            self.assertFalse(resources)
                            continue
                        kind = arn.split(":", 5)[5].split("/")[0]
                        self.assertIn(kind, resources)
                        supported = resources[kind] + reference["actionConditions"][action]
                        for conditions in statement["Condition"].values():
                            for key in conditions:
                                if key == "aws:RequestedRegion":
                                    continue
                                canonical = key.split("/", 1)[0] + "/${TagKey}" if "/" in key else key
                                self.assertIn(canonical, supported, (action, kind, key))

    def test_role_and_disk_separation(self):
        statements = {s["Sid"]: s for s in module.generate(self.config, "compute-launch")["Statement"]}
        self.assertEqual(statements["LaunchController"]["Condition"]["ArnEquals"]["ec2:InstanceProfile"],
                         "arn:aws:iam::123456789012:instance-profile/app2it-prod-control-plane-host")
        self.assertEqual(statements["LaunchProxy"]["Condition"]["Null"], {"ec2:InstanceProfile": "true"})
        for key, purpose in (("Controller", "control-plane"), ("Proxy", "build-proxy")):
            disk = statements["Disk" + key]["Condition"]
            self.assertEqual(disk["StringEquals"]["aws:RequestTag/app2it:purpose"], purpose)
            self.assertEqual(disk["Bool"]["ec2:Encrypted"], "true")
            self.assertEqual(disk["StringEquals"]["ec2:VolumeType"], "gp3")
            self.assertEqual(disk["NumericLessThanEquals"]["ec2:VolumeSize"], 100 if key == "Controller" else 8)
        self.assertEqual(statements["PrivateComputeNetworking"]["Condition"]["Bool"], {"ec2:AssociatePublicIpAddress": "false"})

    def test_no_profile_or_mutable_instance_escape(self):
        actions = {a for component in ("compute-launch", "compute-manage")
                   for s in module.generate(self.config, component)["Statement"] for a in s["Action"]}
        self.assertFalse(actions & {"iam:PassRole", "ec2:AssociateIamInstanceProfile", "ec2:ModifyInstanceAttribute",
                                   "ec2:AttachVolume", "ec2:CreateImage", "ec2:StartInstances"})
        statements = module.generate(self.config, "compute-manage")["Statement"]
        tag = next(s for s in statements if s["Sid"] == "MaintainOwnedComputeTags")
        self.assertEqual(tag["Condition"]["StringEquals"]["ec2:ResourceTag/app2it:installation"], "app2it-prod")
        self.assertTrue(any(s["Effect"] == "Deny" and "ec2:DeleteTags" in s["Action"] and
                            "Null" in s["Condition"] for s in statements))

    def test_single_profile_does_not_authorize_other_profile(self):
        for keep, exclude in (("controller", "build-proxy"), ("proxy", "control-plane")):
            config = copy.deepcopy(self.config)
            config["profiles"] = {keep: config["profiles"][keep]}
            for component in ("compute-launch", "compute-manage"):
                policy = module.generate(config, component)
                self.assertNotIn('"' + exclude + '"', json.dumps(policy))
                self.assertLessEqual(len(json.dumps(policy, separators=(",", ":"))), 6144)

    def nat_config(self):
        config = copy.deepcopy(self.config)
        config["profiles"]["nat"] = {"ami_id": "ami-0123456789abcdef0", "instance_type": "t4g.nano",
                                     "subnet_id": "subnet-0123456789abcdef2",
                                     "security_group_ids": ["sg-0123456789abcdef2"], "disk_gib": 8}
        return config

    # A NAT instance is the only one that may get a public IP or have an
    # attribute changed: its source/destination check, on itself.
    def test_nat_profile_exceptions_are_scoped(self):
        config = self.nat_config()
        launch = {s["Sid"]: s for s in module.generate(config, "compute-launch")["Statement"]}
        public = launch["PublicNatNetworking"]["Condition"]
        self.assertEqual(public["Bool"], {"ec2:AssociatePublicIpAddress": "true"})
        self.assertEqual(public["ArnEquals"]["ec2:Subnet"], ["arn:aws:ec2:us-east-1:123456789012:subnet/subnet-0123456789abcdef2"])
        private = launch["PrivateComputeNetworking"]["Condition"]
        self.assertEqual(private["Bool"], {"ec2:AssociatePublicIpAddress": "false"})
        self.assertNotIn("arn:aws:ec2:us-east-1:123456789012:subnet/subnet-0123456789abcdef2", private["ArnEquals"]["ec2:Subnet"])
        self.assertEqual(launch["LaunchNat"]["Condition"]["Null"], {"ec2:InstanceProfile": "true"})
        self.assertEqual(launch["LaunchNat"]["Condition"]["StringEquals"]["ec2:InstanceType"], "t4g.nano")
        manage = [s for s in module.generate(config, "compute-manage")["Statement"] if "ec2:ModifyInstanceAttribute" in s["Action"]]
        self.assertEqual(len(manage), 1)
        condition = manage[0]["Condition"]["StringEquals"]
        self.assertEqual(condition["ec2:ResourceTag/app2it:purpose"], "nat")
        self.assertEqual(condition["ec2:ResourceTag/app2it:installation"], "app2it-prod")
        self.assertEqual(condition["ec2:Attribute"], "SourceDestCheck")
        self.assertEqual(manage[0]["Action"], ["ec2:ModifyInstanceAttribute"])
        for component in ("compute-launch", "compute-manage"):
            self.assertLessEqual(len(json.dumps(module.generate(config, component), separators=(",", ":"))), 6144)

    def test_nat_profile_passes_the_authorization_reference(self):
        self.config = self.nat_config()
        self.test_supported_action_resource_condition_pairs()

    def test_invalid_config_fails_closed(self):
        for patch in [{"schema_version": True}, {"extra": "ignored?"}, {"account_id": "*"},
                      {"region": "us-gov-west-1"}, {"profiles": {}}, {"profiles": {"build": {}}}]:
            with self.subTest(patch=patch), self.assertRaises(ValueError):
                module.generate(dict(self.config, **patch), "compute-launch")
        for key, value in [("ami_id", "ami-*"), ("subnet_id", "subnet-*"), ("security_group_ids", ["sg-*"]),
                           ("disk_gib", True), ("disk_gib", 0), ("disk_gib", 24.5), ("unexpected", "ignored?")]:
            config = copy.deepcopy(self.config)
            config["profiles"]["controller"][key] = value
            with self.subTest(key=key, value=value), self.assertRaises(ValueError):
                module.generate(config, "compute-launch")
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "duplicate.json"
            path.write_text('{"account_id":"123456789012","account_id":"999999999999"}')
            with self.assertRaises(ValueError):
                module.read_config(path)

    def test_size_limits(self):
        self.config.update(name_prefix="abcdefghijklmnopqr", environment="prod")
        for component in ("compute-launch", "compute-manage"):
            self.assertLessEqual(len(json.dumps(module.generate(self.config, component), separators=(",", ":"))), 6144)
