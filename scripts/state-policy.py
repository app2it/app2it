#!/usr/bin/env python3
"""Print an identity-policy fragment for one existing Terraform S3 backend.

No AWS requests. Default workspace only; does not grant bucket administration.
"""
import argparse
import json
import re


def policy(bucket, prefix, environment, kms_key=None):
    for value, pattern in [(bucket, r"[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]"),
                           (prefix, r"[a-z0-9-]+"), (environment, r"[a-z0-9-]+")]:
        if not re.fullmatch(pattern, value):
            raise ValueError("invalid bucket, prefix or environment")
    key = f"{prefix}/{environment}/terraform.tfstate"
    bucket_arn = f"arn:aws:s3:::{bucket}"
    statements = [
        {"Sid": "ListStatePrefix", "Effect": "Allow", "Action": "s3:ListBucket",
         "Resource": bucket_arn,
         "Condition": {"StringEquals": {"s3:prefix": [key, key + ".tflock"]}}},
        {"Sid": "ReadWriteState", "Effect": "Allow",
         "Action": ["s3:GetObject", "s3:PutObject"], "Resource": bucket_arn + "/" + key},
        {"Sid": "ManageStateLock", "Effect": "Allow",
         "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"],
         "Resource": bucket_arn + "/" + key + ".tflock"},
    ]
    if kms_key:
        match = re.fullmatch(r"arn:aws:kms:([a-z0-9-]+):[0-9]{12}:key/[a-zA-Z0-9-]+", kms_key)
        if not match:
            raise ValueError("KMS key must be an explicit commercial-partition key ARN")
        statements.append({"Sid": "StateEncryption", "Effect": "Allow",
                           "Action": ["kms:Encrypt", "kms:Decrypt", "kms:GenerateDataKey"],
                           "Resource": kms_key,
                           "Condition": {"StringEquals": {
                               "kms:ViaService": f"s3.{match[1]}.amazonaws.com"}}})
    return {"Version": "2012-10-17", "Statement": statements}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bucket", required=True)
    parser.add_argument("--environment", required=True)
    parser.add_argument("--name-prefix", default="app2it")
    parser.add_argument("--kms-key-arn")
    args = parser.parse_args()
    try:
        print(json.dumps(policy(args.bucket, args.name_prefix, args.environment, args.kms_key_arn), indent=2))
    except ValueError as error:
        parser.error(str(error))
