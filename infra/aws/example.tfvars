# Copy to <environment>.tfvars (ignored by git), e.g. dev.tfvars, and adjust.
# scripts/tf.sh <environment> passes it, with -var environment=<environment>.
# scripts/install.sh fills in the feature flags and release digests.
account_id  = "123456789012"
region      = "us-east-1" # us-east-1, us-east-2, us-west-2, ap-northeast-1 or eu-west-1
environment = "dev"

# The platform domain: the API is api.<domain>, apps are <slug>.<domain>.
# The Route 53 public hosted zone must exist and be delegated by the registrar.
app_domain         = "apps.example.com"
app_hosted_zone_id = "Z0123456789EXAMPLE"

# Production: keep stored bundles and repository backups on destroy (the
# default, true, suits development). Aurora deletion protection is on by default.
# force_destroy = false

# Run each build in its own CodeBuild MicroVM. false runs builds in containers on
# the control-plane host. See docs/operators/builds-codebuild.md.
enable_codebuild_builds = true

# One small Postgres instance instead of Aurora, about $14 a month instead of
# about $46. Choose before the first apply. See docs/operators/install.md.
# database_engine = "postgres"

# CloudFront straight to the private server instead of a load balancer, which
# saves about $24 a month. The API's firewall is then off unless you turn it on,
# for about $7. Choose before the first apply. See docs/operators/install.md.
# api_entry              = "cloudfront"
# api_firewall           = true
# control_plane_disk_gib = 30 # 100 by default; it can grow but never shrink

# A web firewall in front of apps: a rate limit and two of Amazon's rule sets.
# About $7.30 a month. See docs/operators/security.md.
# app_firewall            = false
# app_rate_limit_per_5min = 10000 # from one address to one app

# Optionally attach the control-plane policy to IAM users or roles whose
# credentials run the real-AWS tests.
# operator_user_names = ["your-iam-user"]
