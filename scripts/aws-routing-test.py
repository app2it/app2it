#!/usr/bin/env python3
"""Opt-in real CloudFront/OAC test using Terraform-managed infrastructure."""
import json
import os
from pathlib import Path
import subprocess

root = Path(__file__).resolve().parents[1]
outputs = json.loads(subprocess.check_output(['scripts/tf.sh', os.environ.get('APP2IT_ENV', 'dev'), 'output', '-json'], cwd=root))
values = {key: item['value'] for key, item in outputs.items()}
settings = {
    'APP2IT_TEST_LAMBDAWEB': '1',
    'APP2IT_TEST_LAMBDAWEB_BUCKET': values['artifact_bucket'],
    'APP2IT_TEST_LAMBDAWEB_ROLE_ARN': values['execution_role_arn'],
    'AWS_REGION': values['region'],
    'APP2IT_TEST_ROUTING_KVS_ARN': values['cloudfront_key_value_store_arn'],
    'APP2IT_TEST_ROUTING_DISTRIBUTION_ARN': values['cloudfront_distribution_arn'],
    'APP2IT_TEST_ROUTING_DOMAIN': values['app_domain'],
}
if any(not value for value in settings.values()):
    raise SystemExit('Routing outputs are incomplete. Finish Terraform apply first, in a test environment with enable_project_execution_roles = false.')
environment = os.environ.copy()
environment.update(settings)
subprocess.run(['go', 'test', '-count=1', '-v', '-timeout', '20m', '-run', '^TestRealLambdaWebFunctions$', './pkg/deployer'], cwd=root, env=environment, check=True)
