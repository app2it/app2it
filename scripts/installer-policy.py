#!/usr/bin/env python3
"""Assemble every installer component into attachable IAM policies.

Reads one strict, reviewed JSON file (see docs/operators/examples/installer.json),
generates all components, merges statements without changing their meaning and
packs them into managed policies plus, if needed, one inline policy.

Generation is offline. --simulate reruns every component's simulator cases against
the packed policies and --validate runs Access Analyzer on them; both are read-only.
"""
import argparse
import contextlib
import hashlib
import importlib.util
import json
from pathlib import Path
import subprocess

SCRIPTS = Path(__file__).resolve().parent
MANAGED_LIMIT = 6144
INLINE_LIMIT = 10240  # aggregate inline-policy characters per role
REQUIRED = {"schema_version", "account_id", "region", "name_prefix", "environment", "platform_boundary_arn",
            "project_boundary_arn", "installer_role_arn", "state_bucket", "controller_instance_id", "app_domain",
            "hosted_zone_id"}
OPTIONAL = {"state_kms_key_arn", "artifact_bucket", "backup_bucket", "pages_bucket", "database_kms_key_arn", "data_kms_key_arn", "data_kms_key_alias", "cache_policy_id",
            "origin_request_policy_id", "compute_profiles", "codebuild_builds", "database_engine", "api_entry", "max_managed_policies", "use_inline_policy"}


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), SCRIPTS / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def read_config(path):
    def unique(pairs):
        result = {}
        for key, value in pairs:
            if key in result:
                raise ValueError("duplicate config key: " + key)
            result[key] = value
        return result
    with open(path) as source:
        config = json.load(source, object_pairs_hook=unique)
    validate(config)
    return config


def validate(config):
    if not isinstance(config, dict):
        raise ValueError("config must be a JSON object")
    missing, unknown = REQUIRED - config.keys(), config.keys() - REQUIRED - OPTIONAL
    if missing or unknown:
        raise ValueError(f"missing keys {sorted(missing)}; unknown keys {sorted(unknown)}")
    if config["schema_version"] != 1:
        raise ValueError("schema_version must be 1")
    for key in config.keys() - {"schema_version", "compute_profiles", "codebuild_builds", "max_managed_policies", "use_inline_policy"}:
        if not isinstance(config[key], str) or not config[key] or "*" in config[key] or "?" in config[key]:
            raise ValueError(f"{key} must be a non-empty exact string")
    if config.get("database_engine", "aurora") not in ("aurora", "postgres"):
        raise ValueError("database_engine must be aurora or postgres")
    if config.get("api_entry", "load-balancer") not in ("load-balancer", "cloudfront"):
        raise ValueError("api_entry must be load-balancer or cloudfront")
    limit = config.get("max_managed_policies", 10)
    if isinstance(limit, bool) or not isinstance(limit, int) or not 1 <= limit <= 20:
        raise ValueError("max_managed_policies must be an integer from 1 to 20")
    for key in ("use_inline_policy", "codebuild_builds"):
        if not isinstance(config.get(key, True), bool):
            raise ValueError(f"{key} must be true or false")


def components(config):
    """Return (modules, {component: document}) generated from one config."""
    c = config
    values = (c["account_id"], c["region"], c["name_prefix"], c["environment"])
    m = {name: load(name) for name in ("state-policy", "installer-iam-policy", "installer-service-policy",
                                       "installer-network-policy", "installer-compute-policy",
                                       "installer-database-policy", "installer-secrets-policy",
                                       "installer-stacks-policy", "installer-edge-policy", "installer-ingress-policy",
                                       "installer-codebuild-policy")}
    iam = (c["platform_boundary_arn"], c["project_boundary_arn"], c["installer_role_arn"])
    entry = c.get("api_entry", "load-balancer")
    edge = (c["app_domain"], c["hosted_zone_id"], c.get("cache_policy_id", ""), c.get("origin_request_policy_id", ""), entry)
    buckets = (c.get("artifact_bucket"), c.get("backup_bucket"))
    docs = {"state": m["state-policy"].policy(c["state_bucket"], c["name_prefix"], c["environment"],
                                              c.get("state_kms_key_arn"))}
    for part in ("roles", "policies"):
        docs["iam-" + part] = m["installer-iam-policy"].generate(c["account_id"], c["name_prefix"], c["environment"], *iam, part)
    for part in ("storage", "operations"):
        docs[part] = m["installer-service-policy"].generate(*values, part, *buckets, c["controller_instance_id"], c.get("pages_bucket"))
    for part in ("network-create", "network-manage", "network-tags"):
        docs[part] = m["installer-network-policy"].generate(*values, part)
    if c.get("compute_profiles"):
        compute = dict(schema_version=1, account_id=c["account_id"], region=c["region"], name_prefix=c["name_prefix"],
                       environment=c["environment"], profiles=c["compute_profiles"])
        for part in ("compute-launch", "compute-manage"):
            docs[part] = m["installer-compute-policy"].generate(compute, part)
    for part in m["installer-database-policy"].COMPONENTS:
        docs[part] = m["installer-database-policy"].generate(*values, part, c.get("database_kms_key_arn", ""),
                                                                 c.get("database_engine", "aurora"))
    for name in ("installer-secrets-policy", "installer-stacks-policy"):
        for part in m[name].COMPONENTS:
            docs[part] = m[name].generate(*values, part)
    for part in m["installer-ingress-policy"].COMPONENTS:
        docs[part] = m["installer-ingress-policy"].generate(*values, part, c.get("data_kms_key_arn", ""), c.get("data_kms_key_alias", ""), entry)
    for part in m["installer-edge-policy"].COMPONENTS:
        docs[part] = m["installer-edge-policy"].generate(*values, part, *edge)
    if c.get("codebuild_builds"):
        for part in m["installer-codebuild-policy"].COMPONENTS:
            docs[part] = m["installer-codebuild-policy"].generate(*values, part, c["platform_boundary_arn"])
    # A part that the chosen options don't need has no statements.
    return m, {part: doc for part, doc in docs.items() if doc["Statement"]}


def as_list(value):
    return sorted(value) if isinstance(value, list) else [value]


def atoms(statements):
    """Expand statements into (effect, action, resource, condition) facts; merging must preserve this set."""
    return {(s["Effect"], action, resource, json.dumps(s.get("Condition", {}), sort_keys=True))
            for s in statements for action in as_list(s["Action"]) for resource in as_list(s["Resource"])}


def merge(statements):
    """Combine statements that share effect/condition and either resources or actions."""
    merged = [dict(s, Action=as_list(s["Action"]), Resource=as_list(s["Resource"])) for s in statements]
    for field, other in (("Action", "Resource"), ("Resource", "Action"), ("Action", "Resource")):
        groups = {}
        for statement in merged:
            key = json.dumps([statement["Effect"], statement[other], statement.get("Condition", {})], sort_keys=True)
            if key in groups:
                target = groups[key]
                target[field] = sorted(set(target[field]) | set(statement[field]))
                target["Sources"] = sorted(set(target["Sources"]) | set(statement["Sources"]))
            else:
                groups[key] = statement
        merged = list(groups.values())
    return merged


def size(statements):
    return len(json.dumps({"Version": "2012-10-17", "Statement": statements}, separators=(",", ":")))


def assemble(config):
    _, docs = components(config)
    original = [dict({k: v for k, v in s.items() if k != "Sid"}, Sources=[f"{name}:{s.get('Sid', i)}"])
                for name, doc in docs.items() for i, s in enumerate(doc["Statement"])]
    merged = merge(original)
    strip = lambda statements: [{k: v for k, v in s.items() if k != "Sources"} for s in statements]
    if atoms(strip(merged)) != atoms(strip(original)):
        raise RuntimeError("statement merging changed the policy meaning")
    # First-fit decreasing; whole statements are never split or reordered across meaning.
    bins = []
    for statement in sorted(merged, key=lambda s: (-size(strip([s])), json.dumps(s, sort_keys=True))):
        for policy in bins:
            if size(strip(policy + [statement])) <= MANAGED_LIMIT:
                policy.append(statement)
                break
        else:
            if size(strip([statement])) > MANAGED_LIMIT:
                raise RuntimeError("a single statement exceeds the managed-policy size limit")
            bins.append([statement])
    managed_limit = config.get("max_managed_policies", 10)
    managed, inline = bins[:managed_limit], [s for policy in bins[managed_limit:] for s in policy]
    if inline and (not config.get("use_inline_policy", True) or size(strip(inline)) > INLINE_LIMIT):
        raise RuntimeError(f"grant needs {len(bins)} managed policies of {MANAGED_LIMIT} characters; "
                           f"allowed {managed_limit} plus {'an' if config.get('use_inline_policy', True) else 'no'} "
                           "inline policy. Request a higher managed-policy quota and raise max_managed_policies.")
    document = lambda statements: {"Version": "2012-10-17", "Statement": strip(statements)}
    policies = {f"managed-{i + 1:02d}": document(p) for i, p in enumerate(managed)}
    if inline:
        policies["inline-01"] = document(inline)
    manifest = {
        "components": sorted(docs),
        "original_statements": len(original),
        "packed_statements": len(merged),
        "policies": {name: {"characters": size(doc["Statement"]), "statements": len(doc["Statement"]),
                            "sources": [s["Sources"] for s in (managed[int(name[-2:]) - 1] if name.startswith("managed")
                                                               else inline)]}
                     for name, doc in policies.items()},
        "limits": {"managed_characters": MANAGED_LIMIT, "inline_aggregate_characters": INLINE_LIMIT,
                   "max_managed_policies": managed_limit},
        "inputs": {key: config.get(key, "") for key in (
            "account_id", "region", "name_prefix", "environment", "platform_boundary_arn",
            "project_boundary_arn", "installer_role_arn", "data_kms_key_arn", "data_kms_key_alias",
            "app_domain", "hosted_zone_id")},
    }
    return policies, manifest


@contextlib.contextmanager
def packed_simulator(modules, documents):
    """Run each component's own simulator cases against the packed policies instead of its component."""
    real = subprocess.run

    def run(command, *args, **kwargs):
        index = command.index("--cli-input-json") + 1
        request = json.loads(command[index])
        request["PolicyInputList"] = [json.dumps(d) for d in documents]
        return real(command[:index] + [json.dumps(request)] + command[index + 1:], *args, **kwargs)

    shim = type("PackedSubprocess", (), {"run": staticmethod(run), "SubprocessError": subprocess.SubprocessError})
    saved = {name: module.subprocess for name, module in modules.items() if hasattr(module, "subprocess")}
    try:
        for name in saved:
            modules[name].subprocess = shim
        yield
    finally:
        for name, original in saved.items():
            modules[name].subprocess = original


def simulate(config, policies):
    modules, docs = components(config)
    c = config
    values = (c["account_id"], c["region"], c["name_prefix"], c["environment"])
    packed = list(policies.values())
    iam = (c["platform_boundary_arn"], c["project_boundary_arn"], c["installer_role_arn"])
    buckets = (c.get("artifact_bucket"), c.get("backup_bucket"), c["controller_instance_id"], c.get("pages_bucket"))
    results = {}
    with packed_simulator(modules, packed):
        results["iam"] = modules["installer-iam-policy"].simulate([], c["account_id"], c["name_prefix"], c["environment"], *iam)
        service = modules["installer-service-policy"]
        for part in ("storage", "operations"):
            results[part] = service.simulate(docs[part], service.simulation_cases(*values, part, *buckets))
        results["network"] = modules["installer-network-policy"].simulate([], *values)
        if c.get("compute_profiles"):
            results["compute"] = modules["installer-compute-policy"].simulate(dict(
                schema_version=1, account_id=c["account_id"], region=c["region"], name_prefix=c["name_prefix"],
                environment=c["environment"], profiles=c["compute_profiles"]))
        results["database"] = modules["installer-database-policy"].simulate([], *values, c.get("database_kms_key_arn", ""),
                                                                            c.get("database_engine", "aurora"))
        for name in ("secrets", "stacks"):
            results[name] = modules[f"installer-{name}-policy"].simulate([], *values)
        results["ingress"] = modules["installer-ingress-policy"].simulate(
            [], *values, c.get("data_kms_key_arn", ""), c.get("data_kms_key_alias", ""), c.get("api_entry", "load-balancer"))
        results["edge"] = modules["installer-edge-policy"].simulate(
            [], *values, c["app_domain"], c["hosted_zone_id"], c.get("cache_policy_id", ""), c.get("origin_request_policy_id", ""),
            c.get("api_entry", "load-balancer"))
        if c.get("codebuild_builds"):
            results["codebuild"] = modules["installer-codebuild-policy"].simulate([], *values, c["platform_boundary_arn"])
    count = sum(len(r["results"]) for r in results.values())
    return {"scope": "Every component's simulator cases evaluated against the packed policies together; read-only",
            "cases": count, "by_component": {k: len(v["results"]) for k, v in results.items()}}


def analyze(policies):
    findings = {}
    for name, document in policies.items():
        response = subprocess.run(["aws", "accessanalyzer", "validate-policy", "--policy-type", "IDENTITY_POLICY",
                                   "--policy-document", json.dumps(document), "--region", "us-east-1",
                                   "--output", "json", "--no-cli-pager"],
                                  capture_output=True, text=True, timeout=120, check=True)
        findings[name] = [{"type": f["findingType"], "code": f["issueCode"]} for f in json.loads(response.stdout)["findings"]]
    return findings


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", required=True)
    parser.add_argument("--out-dir", help="write each policy and manifest.json here")
    parser.add_argument("--simulate", action="store_true", help="read-only IAM simulator check of the packed policies")
    parser.add_argument("--validate", action="store_true", help="read-only Access Analyzer check of the packed policies")
    args = parser.parse_args()
    try:
        config = read_config(args.config)
        policies, manifest = assemble(config)
        if args.out_dir:
            out = Path(args.out_dir)
            out.mkdir(parents=True, exist_ok=True)
            for name, document in policies.items():
                data = (json.dumps(document, indent=2) + "\n").encode()
                (out / f"{name}.json").write_bytes(data)
                manifest["policies"][name]["sha256"] = hashlib.sha256(data).hexdigest()
            (out / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")
        report = {name: manifest["policies"][name]["characters"] for name in policies}
        if args.validate:
            report = {"sizes": report, "findings": analyze(policies)}
        if args.simulate:
            report = {"sizes": report.get("sizes", report), **({"findings": report["findings"]} if args.validate else {}),
                      "simulation": simulate(config, policies)}
        print(json.dumps(report, indent=2))
        if args.validate:
            blocking = [f"{name} {finding['code']}" for name, found in report["findings"].items() for finding in found
                        if finding["type"] in ("ERROR", "SECURITY_WARNING")]
            if blocking:
                parser.exit(1, f"Access Analyzer findings: {', '.join(blocking)}\n")
    except (ValueError, OSError) as error:
        parser.error(str(error))
    except (subprocess.SubprocessError, RuntimeError) as error:
        parser.exit(1, f"Assembly failed: {error}\n")
