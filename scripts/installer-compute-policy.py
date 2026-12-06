#!/usr/bin/env python3
"""Generate approved controller/proxy/NAT EC2 policy components from a reviewed JSON file.

No AWS access unless --simulate is explicitly selected. This is not a complete
installer grant. Approved images/subnets/security groups form a shared allowed
set when several purposes are authorized; IAM does not enforce their pairing.

Every instance is private and can't be reconfigured, except an optional "nat"
profile (a small installation's NAT instance instead of a NAT gateway): it may
get a public IP in its own subnet, and the installer may turn off its
source/destination check. It has no instance role, so neither grants AWS access.
"""
import argparse
import json
import re
import subprocess

PURPOSES = {"controller": "control-plane", "proxy": "build-proxy", "nat": "nat"}
READS = ["DescribeInstances", "DescribeImages", "DescribeInstanceStatus", "DescribeInstanceCreditSpecifications",
         "DescribeIamInstanceProfileAssociations", "DescribeVolumes", "DescribeVolumeStatus",
         "DescribeInstanceTypes"]  # instance refresh (AWS acceptance)


def validate(config):
    required = {"schema_version", "account_id", "region", "name_prefix", "environment", "profiles"}
    if not isinstance(config, dict) or set(config) != required or type(config["schema_version"]) is not int or config["schema_version"] != 1:
        raise ValueError("config requires schema_version=1, account_id, region, name_prefix, environment and profiles only")
    account, region = config["account_id"], config["region"]
    prefix, environment = config["name_prefix"], config["environment"]
    if not isinstance(account, str) or not re.fullmatch(r"[0-9]{12}", account):
        raise ValueError("account_id must be a twelve-digit string")
    if (not isinstance(region, str) or not re.fullmatch(r"[a-z]{2}-[a-z]+(?:-[a-z]+)?-[0-9]+", region)
            or region.startswith(("cn-", "us-gov-", "us-iso"))):
        raise ValueError("region must be a commercial AWS region name")
    if not all(isinstance(v, str) and re.fullmatch(r"[a-z0-9-]+", v) for v in (prefix, environment)):
        raise ValueError("name_prefix/environment must contain only a-z, 0-9 and -")
    name = f"{prefix}-{environment}"
    if len(name) > 23:
        raise ValueError("combined prefix/environment must be at most 23 characters")
    profiles = config["profiles"]
    if not isinstance(profiles, dict) or not profiles or set(profiles) - PURPOSES.keys():
        raise ValueError("profiles must contain controller, proxy and/or nat")
    fields = {"ami_id", "instance_type", "subnet_id", "security_group_ids", "disk_gib"}
    for key, profile in profiles.items():
        if not isinstance(profile, dict) or set(profile) != fields:
            raise ValueError(f"{key} must specify only {sorted(fields)}")
        for field, pattern in [("ami_id", r"ami-(?:[a-f0-9]{8}|[a-f0-9]{17})"),
                               ("subnet_id", r"subnet-(?:[a-f0-9]{8}|[a-f0-9]{17})"),
                               ("instance_type", r"[a-z][a-z0-9-]*\.[a-z0-9]+")]:
            if not isinstance(profile[field], str) or not re.fullmatch(pattern, profile[field]):
                raise ValueError(f"{key}.{field} must be a concrete approved value")
        groups = profile["security_group_ids"]
        if (not isinstance(groups, list) or not 1 <= len(groups) <= 5 or
                any(not isinstance(g, str) or not re.fullmatch(r"sg-(?:[a-f0-9]{8}|[a-f0-9]{17})", g) for g in groups)
                or len(set(groups)) != len(groups)):
            raise ValueError(f"{key}.security_group_ids must contain 1–5 distinct concrete IDs")
        if type(profile["disk_gib"]) is not int or not 1 <= profile["disk_gib"] <= 16384:
            raise ValueError(f"{key}.disk_gib must be a positive whole size, at most 16384")
    return account, region, name, profiles


def generate(config, component):
    account, region, name, profiles = validate(config)
    if component not in ("compute-launch", "compute-manage"):
        raise ValueError("component must be compute-launch or compute-manage")
    base = f"arn:aws:ec2:{region}:{account}:"
    instance, volume, interface = [base + kind + "/*" for kind in ("instance", "volume", "network-interface")]
    purposes = [PURPOSES[key] for key in sorted(profiles)]
    regional = {"aws:RequestedRegion": region}
    requested = dict(regional, **{"aws:RequestTag/app2it:installation": name, "aws:RequestTag/app2it:purpose": purposes})
    owned = dict(regional, **{"ec2:ResourceTag/app2it:installation": name, "ec2:ResourceTag/app2it:purpose": purposes})
    statements = []

    def add(sid, actions, resources, condition, effect="Allow"):
        statements.append({"Sid": sid, "Effect": effect, "Action": actions, "Resource": resources, "Condition": condition})

    if component == "compute-launch":
        inputs = sorted({f"arn:aws:ec2:{region}::image/{p['ami_id']}" for p in profiles.values()} |
                        {base + "subnet/" + p["subnet_id"] for p in profiles.values()} |
                        {base + "security-group/" + g for p in profiles.values() for g in p["security_group_ids"]})
        add("ApprovedComputeInputs", ["ec2:RunInstances"], inputs, {"StringEquals": regional})
        private = sorted({base + "subnet/" + p["subnet_id"] for k, p in profiles.items() if k != "nat"})
        if private:
            add("PrivateComputeNetworking", ["ec2:RunInstances"], [interface],
                {"StringEquals": regional, "Bool": {"ec2:AssociatePublicIpAddress": "false"},
                 "ArnEquals": {"ec2:Subnet": private}})
        if "nat" in profiles:
            add("PublicNatNetworking", ["ec2:RunInstances"], [interface],
                {"StringEquals": regional, "Bool": {"ec2:AssociatePublicIpAddress": "true"},
                 "ArnEquals": {"ec2:Subnet": [base + "subnet/" + profiles["nat"]["subnet_id"]]}})
        for key, profile in sorted(profiles.items()):
            tags = dict(regional, **{"aws:RequestTag/app2it:installation": name, "aws:RequestTag/app2it:purpose": PURPOSES[key]})
            conditions = {"StringEquals": dict(tags, **{"ec2:InstanceType": profile["instance_type"],
                           "ec2:MetadataHttpTokens": "required", "ec2:MetadataHttpEndpoint": "enabled",
                           "ec2:InstanceMetadataTags": "disabled", "ec2:Tenancy": "default"}),
                          "NumericLessThanEquals": {"ec2:MetadataHttpPutResponseHopLimit": 1}}
            if key == "controller":
                conditions["ArnEquals"] = {"ec2:InstanceProfile": f"arn:aws:iam::{account}:instance-profile/{name}-control-plane-host"}
            else:
                conditions["Null"] = {"ec2:InstanceProfile": "true"}
            add("Launch" + key.title(), ["ec2:RunInstances"], [instance], conditions)
            add("Disk" + key.title(), ["ec2:RunInstances"], [volume],
                {"StringEquals": dict(tags, **{"ec2:VolumeType": "gp3"}), "Bool": {"ec2:Encrypted": "true"},
                 "NumericLessThanEquals": {"ec2:VolumeSize": profile["disk_gib"]},
                 "NumericLessThanEqualsIfExists": {"ec2:VolumeIops": 3000, "ec2:VolumeThroughput": 125}})
        add("TagComputeAtLaunch", ["ec2:CreateTags"], [instance, volume],
            {"StringEquals": dict(requested, **{"ec2:CreateAction": "RunInstances"})})
    else:
        add("ReadRegionalComputeInventory", ["ec2:" + a for a in READS], ["*"], {"StringEquals": regional})
        add("ReadOwnedInstanceAttributes", ["ec2:DescribeInstanceAttribute"], [instance], {"StringEquals": owned})
        add("TerminateOwnedPlatformCompute", ["ec2:TerminateInstances"], [instance], {"StringEquals": owned})
        if "nat" in profiles:
            add("ForwardThroughNatInstance", ["ec2:ModifyInstanceAttribute"], [instance],
                {"StringEquals": dict(regional, **{"ec2:ResourceTag/app2it:installation": name,
                                                   "ec2:ResourceTag/app2it:purpose": PURPOSES["nat"],
                                                   "ec2:Attribute": "SourceDestCheck"})})
        add("MaintainOwnedComputeTags", ["ec2:CreateTags", "ec2:DeleteTags"], [instance, volume], {"StringEquals": owned})
        add("ProtectInstallation", ["ec2:CreateTags"], [instance, volume],
            {"StringEquals": owned, "Null": {"aws:RequestTag/app2it:installation": "false"},
             "StringNotEquals": {"aws:RequestTag/app2it:installation": name}}, "Deny")
        for key in sorted(profiles):
            add("ProtectPurpose" + key.title(), ["ec2:CreateTags"], [instance, volume],
                {"StringEquals": dict(owned, **{"ec2:ResourceTag/app2it:purpose": PURPOSES[key]}),
                 "Null": {"aws:RequestTag/app2it:purpose": "false"},
                 "StringNotEquals": {"aws:RequestTag/app2it:purpose": PURPOSES[key]}}, "Deny")
        add("ProtectComputeTagRemoval", ["ec2:DeleteTags"], [instance, volume],
            {"StringEquals": owned, "ForAnyValue:StringEquals": {"aws:TagKeys": ["app2it:installation", "app2it:purpose"]}}, "Deny")
        add("ProtectAllComputeTags", ["ec2:DeleteTags"], [instance, volume],
            {"StringEquals": owned, "Null": {"aws:TagKeys": "true"}}, "Deny")
    document = {"Version": "2012-10-17", "Statement": statements}
    if len(json.dumps(document, separators=(",", ":"))) > 6144:
        raise ValueError("component exceeds managed-policy size limit; reduce approved inputs")
    return document


def read_config(path):
    def unique(pairs):
        result = {}
        for key, value in pairs:
            if key in result:
                raise ValueError("duplicate config key: " + key)
            result[key] = value
        return result
    with open(path) as source:
        return json.load(source, object_pairs_hook=unique)


def simulate(config):
    account, region, name, profiles = validate(config)
    documents = [generate(config, c) for c in ("compute-launch", "compute-manage")]
    base = f"arn:aws:ec2:{region}:{account}:"
    instance, volume = base + "instance/i-example", base + "volume/vol-example"
    cases = []
    for key, profile in sorted(profiles.items()):
        tags = {"aws:RequestedRegion": region, "aws:RequestTag/app2it:installation": name,
                "aws:RequestTag/app2it:purpose": PURPOSES[key]}
        launch = dict(tags, **{"ec2:InstanceType": profile["instance_type"], "ec2:MetadataHttpTokens": "required",
                      "ec2:MetadataHttpEndpoint": "enabled", "ec2:InstanceMetadataTags": "disabled",
                      "ec2:Tenancy": "default", "ec2:MetadataHttpPutResponseHopLimit": 1})
        if key == "controller":
            launch["ec2:InstanceProfile"] = f"arn:aws:iam::{account}:instance-profile/{name}-control-plane-host"
        disk = dict(tags, **{"ec2:Encrypted": True, "ec2:VolumeSize": profile["disk_gib"], "ec2:VolumeType": "gp3"})
        inventory = {"aws:RequestedRegion": region}
        owned = dict(inventory, **{"ec2:ResourceTag/app2it:installation": name, "ec2:ResourceTag/app2it:purpose": PURPOSES[key]})
        cases.extend([
            (key + "-image", "RunInstances", f"arn:aws:ec2:{region}::image/{profile['ami_id']}", inventory, "allowed"),
            (key + "-subnet", "RunInstances", base + "subnet/" + profile["subnet_id"], inventory, "allowed"),
            (key + "-group", "RunInstances", base + "security-group/" + profile["security_group_ids"][0], inventory, "allowed"),
            (key + "-instance", "RunInstances", instance, launch, "allowed"),
            (key + "-disk", "RunInstances", volume, disk, "allowed"),
            (key + "-wrong-type", "RunInstances", instance, dict(launch, **{"ec2:InstanceType": "unapproved.example"}), "implicitDeny"),
            (key + "-wrong-profile", "RunInstances", instance,
             dict(launch, **{"ec2:InstanceProfile": f"arn:aws:iam::{account}:instance-profile/Other"}), "implicitDeny"),
            (key + "-no-ownership", "RunInstances", instance,
             {k: v for k, v in launch.items() if k != "aws:RequestTag/app2it:installation"}, "implicitDeny"),
            (key + "-unencrypted", "RunInstances", volume, dict(disk, **{"ec2:Encrypted": False}), "implicitDeny"),
            (key + "-oversized", "RunInstances", volume, dict(disk, **{"ec2:VolumeSize": profile["disk_gib"] + 1}), "implicitDeny"),
            (key + "-excess-iops", "RunInstances", volume, dict(disk, **{"ec2:VolumeIops": 16000}), "implicitDeny"),
            (key + "-unsafe-metadata", "RunInstances", instance, dict(launch, **{"ec2:MetadataHttpTokens": "optional"}), "implicitDeny"),
            (key + "-terminate", "TerminateInstances", instance, owned, "allowed"),
            (key + "-retag-purpose", "CreateTags", instance,
             dict(owned, **{"aws:RequestTag/app2it:purpose": "other"}), "explicitDeny"),
            (key + "-retag-installation", "CreateTags", instance,
             dict(owned, **{"aws:RequestTag/app2it:installation": "other"}), "explicitDeny"),
            (key + "-delete-ownership", "DeleteTags", instance,
             dict(owned, **{"aws:TagKeys": ["app2it:installation"]}), "explicitDeny"),
            (key + "-delete-all-tags", "DeleteTags", instance, owned, "explicitDeny"),
            (key + "-update-name", "CreateTags", instance, dict(owned, **{"aws:RequestTag/Name": "example"}), "allowed"),
            (key + "-tag-at-launch", "CreateTags", volume, dict(tags, **{"ec2:CreateAction": "RunInstances"}), "allowed"),
            (key + "-tag-adoption", "CreateTags", instance, tags, "implicitDeny"),
        ])
    profile = next((p for k, p in profiles.items() if k != "nat"), None)
    if "nat" in profiles:
        nat_owned = {"aws:RequestedRegion": region, "ec2:ResourceTag/app2it:installation": name,
                     "ec2:ResourceTag/app2it:purpose": "nat"}
        nat_network = {"aws:RequestedRegion": region, "ec2:AssociatePublicIpAddress": True,
                       "ec2:Subnet": base + "subnet/" + profiles["nat"]["subnet_id"]}
        cases.extend([
            ("nat-public-interface", "RunInstances", base + "network-interface/eni-example", nat_network, "allowed"),
            ("nat-source-dest-check", "ModifyInstanceAttribute", instance, dict(nat_owned, **{"ec2:Attribute": "SourceDestCheck"}), "allowed"),
            ("reject-nat-other-attribute", "ModifyInstanceAttribute", instance, dict(nat_owned, **{"ec2:Attribute": "UserData"}), "implicitDeny"),
            ("reject-controller-source-dest-check", "ModifyInstanceAttribute", instance,
             dict(nat_owned, **{"ec2:ResourceTag/app2it:purpose": "control-plane", "ec2:Attribute": "SourceDestCheck"}), "implicitDeny"),
        ])
    if profile is not None:
        network = {"aws:RequestedRegion": region, "ec2:AssociatePublicIpAddress": False,
                   "ec2:Subnet": base + "subnet/" + profile["subnet_id"]}
        cases.extend([
            ("private-interface", "RunInstances", base + "network-interface/eni-example", network, "allowed"),
            ("reject-other-subnet", "RunInstances", base + "network-interface/eni-example",
             dict(network, **{"ec2:Subnet": base + "subnet/subnet-unapproved"}), "implicitDeny"),
        ])
        if profile["subnet_id"] != profiles.get("nat", {}).get("subnet_id"):
            cases.append(("reject-public-ip", "RunInstances", base + "network-interface/eni-example",
                          dict(network, **{"ec2:AssociatePublicIpAddress": True}), "implicitDeny"))
    wrong_ami = next("ami-" + digit * 17 for digit in "fed" if all(p["ami_id"] != "ami-" + digit * 17 for p in profiles.values()))
    cases.extend([
        ("reject-other-image", "RunInstances", f"arn:aws:ec2:{region}::image/{wrong_ami}", {"aws:RequestedRegion": region}, "implicitDeny"),
        ("reject-unowned-termination", "TerminateInstances", instance, {"aws:RequestedRegion": region}, "implicitDeny"),
        ("reject-instance-reconfiguration", "ModifyInstanceAttribute", instance, {"aws:RequestedRegion": region}, "implicitDeny"),
    ])
    results = []
    for label, action, resource, context, expected in cases:
        entries = []
        for key, value in context.items():
            kind = "boolean" if isinstance(value, bool) else "numeric" if isinstance(value, int) else "stringList" if isinstance(value, list) else "string"
            values = value if isinstance(value, list) else [str(value).lower() if isinstance(value, bool) else str(value)]
            entries.append({"ContextKeyName": key, "ContextKeyValues": values, "ContextKeyType": kind})
        request = {"PolicyInputList": [json.dumps(d) for d in documents], "ActionNames": ["ec2:" + action],
                   "ResourceArns": [resource], "ContextEntries": entries}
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
    return {"scope": "Synthetic per-resource IAM simulation only; no instances launched", "results": results}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", required=True)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--component", choices=["compute-launch", "compute-manage"])
    mode.add_argument("--simulate", action="store_true")
    args = parser.parse_args()
    try:
        config = read_config(args.config)
        print(json.dumps(simulate(config) if args.simulate else generate(config, args.component), indent=2))
    except (ValueError, OSError) as error:
        parser.error(str(error))
    except (subprocess.SubprocessError, RuntimeError) as error:
        parser.exit(1, f"Simulation failed: {error}\n")
