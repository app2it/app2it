# Copy to terraform.tfvars (ignored by git) and adjust.
region      = "us-east-1"
environment = "dev"

# Attach the control-plane policy to the IAM user whose credentials run the
# control plane or the real-AWS test.
# operator_user_names = ["your-iam-user"]
