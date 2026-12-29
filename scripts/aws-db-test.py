#!/usr/bin/env python3
"""Verify Aurora tenant lifecycle inside its VPC, then WebFunction DB access.
Requires terraform apply with enable_databases=true and enable_database_test_role=true. Never prints DB passwords.
"""
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile
import time
import zipfile

ROOT = Path(__file__).resolve().parents[1]


def command(args, **kwargs):
    return subprocess.run(args, cwd=ROOT, check=True, text=True, capture_output=True, **kwargs)


def aws(args):
    return json.loads(command(["aws", *args, "--region", region, "--output", "json"]).stdout or "{}")


def invoke(action, **extra):
    payload = scratch / "request.json"
    payload.write_text(json.dumps({"action": action, "project_id": project_id, **extra}))
    payload.chmod(0o600)
    result = scratch / "response.json"
    result.touch(mode=0o600, exist_ok=True)
    meta = aws(["lambda", "invoke", "--function-name", function_name, "--payload", "fileb://"+str(payload),
                "--cli-read-timeout", "310", str(result)])
    value = json.loads(result.read_text())
    if meta.get("FunctionError"):
        raise RuntimeError(value.get("errorMessage", "private Aurora runner failed"))
    return value


outputs = json.loads(command(["scripts/tf.sh", os.environ.get("APP2IT_ENV", "dev"), "output", "-json"]).stdout)
config = {key: value["value"] for key, value in outputs.items()}
required = ["tenant_db_host", "aurora_master_secret_arn", "network_connector_arn", "database_test_role_arn"]
if any(not config.get(key) for key in required):
    raise SystemExit("Set enable_databases and enable_database_test_role to true in a test environment and apply infra/aws before running this test.")
region = config["region"]
# --metadata-only checks only the control-plane metadata role initializer.
metadata_only = sys.argv[1:] == ["--metadata-only"]
if not metadata_only and not config.get("execution_role_arn"):
    raise SystemExit("This test needs one shared role: set enable_project_execution_roles = false in a test environment and apply.")
project_id = "prj_smoke" + secrets.token_hex(6)
function_name = "app2it-aurora-smoke-" + secrets.token_hex(6)
with tempfile.TemporaryDirectory(prefix="app2it-aurora-") as tmp:
    scratch = Path(tmp)
    binary = scratch / "bootstrap"
    env = {**os.environ, "GOOS": "linux", "GOARCH": "arm64", "CGO_ENABLED": "0"}
    command(["go", "build", "-o", str(binary), "./cmd/aurora-smoke"], env=env)
    bundle = scratch / "runner.zip"
    with zipfile.ZipFile(bundle, "w", zipfile.ZIP_DEFLATED) as archive:
        archive.write(binary, "bootstrap")
    lambda_env = {"Variables": {"TENANT_DB_HOST": config["tenant_db_host"], "AURORA_MASTER_SECRET_ARN": config["aurora_master_secret_arn"]}}
    vpc = {"SubnetIds": config["private_subnet_ids"], "SecurityGroupIds": [config["control_plane_security_group_id"]]}
    created = False
    ready = False
    try:
        aws(["lambda", "create-function", "--function-name", function_name, "--runtime", "provided.al2023",
             "--architectures", "arm64", "--handler", "bootstrap", "--role", config["database_test_role_arn"],
             "--timeout", "180", "--memory-size", "512", "--zip-file", "fileb://"+str(bundle),
             "--environment", json.dumps(lambda_env), "--vpc-config", json.dumps(vpc)])
        created = True
        deadline = time.monotonic() + 600
        while time.monotonic() < deadline:
            state = aws(["lambda", "get-function-configuration", "--function-name", function_name])
            if state["State"] == "Active":
                ready = True
                break
            if state["State"] == "Failed":
                raise RuntimeError(state.get("StateReason", "runner failed to initialize"))
            time.sleep(5)
        if not ready:
            raise RuntimeError("private runner did not become active within 10 minutes")
        metadata = invoke("metadata")
        assert metadata["metadata"], "metadata initializer failed"
        assert metadata["leftovers"] == 0, "earlier metadata runs left %d roles/databases" % metadata["leftovers"]
        print("Aurora: metadata role ownership transfer, migration rights and password rotation verified.")
        if metadata_only:
            raise SystemExit(0)
        tenants = invoke("create")
        assert tenants["isolated"], "tenant isolation failed"
        connection_url = tenants["a"]["connection_url"]
        assert invoke("check", connection_url=connection_url)["marker"] == "persisted"
        print("Aurora: isolated roles, CREATE DATABASE, SCRAM login, role limits and persistent data verified.")
        test_env = {**os.environ, "APP2IT_TEST_LAMBDAWEB": "1", "AWS_REGION": region,
                    "APP2IT_TEST_LAMBDAWEB_BUCKET": config["artifact_bucket"],
                    "APP2IT_TEST_LAMBDAWEB_ROLE_ARN": config["execution_role_arn"],
                    "APP2IT_TEST_LAMBDAWEB_DATABASE_URL": connection_url,
                    "APP2IT_TEST_LAMBDAWEB_NETWORK_CONNECTOR_ARN": config["network_connector_arn"],
                    "APP2IT_TEST_LAMBDAWEB_DB_CHECK_BINARY": str(binary)}
        # The URL travels only in the subprocess environment, never command args.
        subprocess.run(["go", "test", "-count=1", "-v", "-timeout", "20m", "-run", "TestRealLambdaWebFunctions", "./pkg/deployer"],
                       cwd=ROOT, env=test_env, check=True)
        assert invoke("check", connection_url=connection_url)["marker"] == "persisted"
    finally:
        try:
            if ready and not metadata_only:
                assert invoke("destroy")["destroyed"]
                print("Aurora: temporary tenant databases and roles removed.")
        finally:
            if created:
                aws(["lambda", "delete-function", "--function-name", function_name])
                print("Private Aurora test runner deleted.")
