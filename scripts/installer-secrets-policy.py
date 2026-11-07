#!/usr/bin/env python3
"""Generate the KMS key and named-secret components of the installer identity grant.

Generation is offline. --simulate uses only the read-only IAM policy simulator.
Key deletion/disable, key-policy changes, secret deletion and resource policies
are intentionally absent. This does not constitute a full installer policy.
"""
import argparse
import json
import re
import subprocess

COMPONENTS = ("keys-secrets",)
OWNER = "app2it:installation"
ALIASES = ("secrets", "data")
SECRETS = ("host-config", "log-ingest")
# Terraform creates symmetric, single-Region keys with AWS key material.
KEY_SHAPE = {"kms:KeySpec": "SYMMETRIC_DEFAULT", "kms:KeyUsage": "ENCRYPT_DECRYPT", "kms:KeyOrigin": "AWS_KMS"}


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
    regional = {"aws:RequestedRegion": region}
    request = dict(regional, **{f"aws:RequestTag/{OWNER}": name})
    owned = dict(regional, **{f"aws:ResourceTag/{OWNER}": name})
    statements = []

    def add(sid, actions, resources, condition, effect="Allow"):
        statements.append({"Sid": sid, "Effect": effect, "Action": actions, "Resource": resources, "Condition": condition})

    def guard_tags(service, label, resources):
        add(f"Prevent{label}OwnershipReplacement", [f"{service}:TagResource"], resources,
            {"StringEquals": regional, "Null": {f"aws:RequestTag/{OWNER}": "false"},
             "StringNotEquals": {f"aws:RequestTag/{OWNER}": name}}, "Deny")
        add(f"Prevent{label}OwnershipRemoval", [f"{service}:UntagResource"], resources,
            {"StringEquals": regional, "ForAnyValue:StringEquals": {"aws:TagKeys": [OWNER]}}, "Deny")

    # KMS keys and aliases.
    keys = [f"arn:aws:kms:{region}:{account}:key/*"]
    aliases = [f"arn:aws:kms:{region}:{account}:alias/{name}-{a}" for a in ALIASES]
    # CreateKey has no resource. The lockout check stays on, so the key
    # policy must keep allowing account administration.
    add("CreateOwnedKey", ["kms:CreateKey"], ["*"],
        {"StringEquals": dict(request, **KEY_SHAPE),
         "Bool": {"kms:MultiRegion": "false", "kms:BypassPolicyLockoutSafetyCheck": "false"}})
    # AWS requires creation-time tagging on key/*, not a particular key, so this
    # grant alone would also let the installer tag an existing key. The two
    # denies below confine the owner tag to creation (docs/design/installer-permissions.md).
    add("TagNewKeys", ["kms:TagResource"], keys, {"StringEquals": request})
    add("ManageOwnedKeys",
        ["kms:DescribeKey", "kms:GetKeyPolicy", "kms:GetKeyRotationStatus", "kms:ListResourceTags",
         "kms:EnableKeyRotation", "kms:EnableKey", "kms:UpdateKeyDescription",
         "kms:TagResource", "kms:UntagResource", "kms:CreateAlias", "kms:UpdateAlias", "kms:DeleteAlias"],
        keys, {"StringEquals": owned})
    add("ManageInstallationAliases", ["kms:CreateAlias", "kms:UpdateAlias", "kms:DeleteAlias"], aliases,
        {"StringEquals": regional})
    # Alias refresh lists every alias in the Region; it has no resource scope.
    add("ListAliases", ["kms:ListAliases"], ["*"], {"StringEquals": regional})
    guard_tags("kms", "Key", keys)
    # No owner tag on a key that lacks one. A CreateKey request with tags carries
    # them as aws:ResourceTag (IAM global condition keys), so creation is unaffected;
    # an existing key without the owner tag has none, so adopting it is denied.
    # Denies need no Region narrowing.
    add("PreventKeyOwnershipAdoption", ["kms:TagResource"], keys,
        {"Null": {f"aws:RequestTag/{OWNER}": "false", f"aws:ResourceTag/{OWNER}": "true"}}, "Deny")
    # No tag changes on another installation's key (TagNewKeys would otherwise let the
    # installer overwrite its owner tag with this installation's name).
    add("PreventKeyOwnershipTakeover", ["kms:TagResource", "kms:UntagResource"], keys,
        {"Null": {f"aws:ResourceTag/{OWNER}": "false"}, "StringNotEquals": {f"aws:ResourceTag/{OWNER}": name}}, "Deny")
    # Named secrets; the operations component writes their values.
    secrets = [f"arn:aws:secretsmanager:{region}:{account}:secret:{name}-{s}-??????" for s in SECRETS]
    add("CreateNamedSecrets", ["secretsmanager:CreateSecret"], secrets,
        {"StringEquals": request, "Null": {"secretsmanager:AddReplicaRegions": "true"}})
    add("TagNewSecrets", ["secretsmanager:TagResource"], secrets, {"StringEquals": request})
    add("ManageOwnedSecrets",
        ["secretsmanager:DescribeSecret", "secretsmanager:GetResourcePolicy", "secretsmanager:UpdateSecret",
         "secretsmanager:TagResource", "secretsmanager:UntagResource"],
        secrets, {"StringEquals": owned})
    guard_tags("secretsmanager", "Secret", secrets)
    document = {"Version": "2012-10-17", "Statement": statements}
    if len(json.dumps(document, separators=(",", ":"))) > 6144:
        raise ValueError("component exceeds managed-policy size limit")
    return document


def simulate(documents, account, region, prefix, environment):
    name = f"{prefix}-{environment}"
    regional = {"aws:RequestedRegion": region}
    tagged = dict(regional, **{f"aws:RequestTag/{OWNER}": name})
    owned = dict(regional, **{f"aws:ResourceTag/{OWNER}": name})
    shape = dict(tagged, **KEY_SHAPE, **{"kms:MultiRegion": "false", "kms:BypassPolicyLockoutSafetyCheck": "false"})
    key = f"arn:aws:kms:{region}:{account}:key/22222222-2222-2222-2222-222222222222"
    alias = f"arn:aws:kms:{region}:{account}:alias/{name}-secrets"
    secret = f"arn:aws:secretsmanager:{region}:{account}:secret:{name}-host-config-AbCdEf"
    other_region = "us-west-2" if region != "us-west-2" else "us-east-1"
    cases = [
        ("create-key", "kms:CreateKey", "*", shape, "allowed"),
        ("reject-untagged-key", "kms:CreateKey", "*",
         {k: v for k, v in shape.items() if not k.startswith("aws:RequestTag")}, "implicitDeny"),
        ("reject-lockout-bypass", "kms:CreateKey", "*", dict(shape, **{"kms:BypassPolicyLockoutSafetyCheck": "true"}),
         "implicitDeny"),
        ("reject-multi-region-key", "kms:CreateKey", "*", dict(shape, **{"kms:MultiRegion": "true"}), "implicitDeny"),
        ("reject-imported-key", "kms:CreateKey", "*", dict(shape, **{"kms:KeyOrigin": "EXTERNAL"}), "implicitDeny"),
        ("reject-other-region-key", "kms:CreateKey", "*", dict(shape, **{"aws:RequestedRegion": other_region}),
         "implicitDeny"),
        # CreateKey with Tags: the new key's tags are its aws:ResourceTag (IAM global
        # condition keys). Live acceptance confirms creation still succeeds. This context
        # is identical to re-sending the owner tag to an owned key; IAM cannot tell the
        # two apart, which is why creation passes, so there is no separate retag case.
        ("tag-key-at-create", "kms:TagResource", key, dict(tagged, **{f"aws:ResourceTag/{OWNER}": name}), "allowed"),
        ("reject-adopt-untagged-key", "kms:TagResource", key, tagged, "explicitDeny"),
        ("reject-adopt-key-without-owner-tag", "kms:TagResource", key, dict(tagged, **{"aws:ResourceTag/Name": "x"}),
         "explicitDeny"),
        ("reject-take-other-installation-key", "kms:TagResource", key,
         dict(tagged, **{f"aws:ResourceTag/{OWNER}": "other"}), "explicitDeny"),
        ("reject-untag-other-installation-key", "kms:UntagResource", key,
         dict(regional, **{f"aws:ResourceTag/{OWNER}": "other", "aws:TagKeys": ["Name"]}), "explicitDeny"),
        ("describe-owned-key", "kms:DescribeKey", key, owned, "allowed"),
        ("reject-unowned-key", "kms:DescribeKey", key, regional, "implicitDeny"),
        ("enable-rotation", "kms:EnableKeyRotation", key, owned, "allowed"),
        ("reject-disable-rotation", "kms:DisableKeyRotation", key, owned, "implicitDeny"),
        ("reject-key-policy-change", "kms:PutKeyPolicy", key, owned, "implicitDeny"),
        ("reject-key-deletion", "kms:ScheduleKeyDeletion", key, owned, "implicitDeny"),
        ("reject-key-disable", "kms:DisableKey", key, owned, "implicitDeny"),
        ("reject-decrypt", "kms:Decrypt", key, owned, "implicitDeny"),
        ("alias-installation-name", "kms:CreateAlias", alias, regional, "allowed"),
        ("alias-owned-key", "kms:CreateAlias", key, owned, "allowed"),
        ("reject-alias-unowned-key", "kms:CreateAlias", key, regional, "implicitDeny"),
        ("reject-other-alias", "kms:CreateAlias", alias.replace(f"{name}-secrets", "other-secrets"), regional,
         "implicitDeny"),
        ("list-aliases", "kms:ListAliases", "*", regional, "allowed"),
        ("reject-key-ownership-change", "kms:TagResource", key, dict(owned, **{f"aws:RequestTag/{OWNER}": "other"}),
         "explicitDeny"),
        ("reject-key-ownership-removal", "kms:UntagResource", key, dict(owned, **{"aws:TagKeys": [OWNER]}),
         "explicitDeny"),
        ("create-secret", "secretsmanager:CreateSecret", secret, tagged, "allowed"),
        ("reject-untagged-secret", "secretsmanager:CreateSecret", secret, regional, "implicitDeny"),
        ("reject-replicated-secret", "secretsmanager:CreateSecret", secret,
         dict(tagged, **{"secretsmanager:AddReplicaRegions": [other_region]}), "implicitDeny"),
        ("reject-other-secret", "secretsmanager:CreateSecret", secret.replace("host-config", "other"), tagged,
         "implicitDeny"),
        ("reject-similar-secret", "secretsmanager:CreateSecret", secret.replace("host-config-", "host-config-x-"),
         tagged, "implicitDeny"),
        ("describe-owned-secret", "secretsmanager:DescribeSecret", secret, owned, "allowed"),
        ("reject-unowned-secret", "secretsmanager:UpdateSecret", secret, regional, "implicitDeny"),
        ("reject-secret-deletion", "secretsmanager:DeleteSecret", secret, owned, "implicitDeny"),
        ("reject-secret-policy", "secretsmanager:PutResourcePolicy", secret, owned, "implicitDeny"),
        # The D47 operations component reads/writes these two values; no other secret's.
        ("reject-other-secret-read", "secretsmanager:GetSecretValue", secret.replace("host-config", "other"), owned,
         "implicitDeny"),
        ("reject-secret-ownership-change", "secretsmanager:TagResource", secret,
         dict(owned, **{f"aws:RequestTag/{OWNER}": "other"}), "explicitDeny"),
        ("remove-other-secret-tag", "secretsmanager:UntagResource", secret, dict(owned, **{"aws:TagKeys": ["Name"]}),
         "allowed"),
    ]
    bools = {"kms:MultiRegion", "kms:BypassPolicyLockoutSafetyCheck"}
    results = []
    for label, action, resource, context, expected in cases:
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
    return {"scope": "IAM simulation with synthetic context; no keys or secrets created", "results": results}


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
