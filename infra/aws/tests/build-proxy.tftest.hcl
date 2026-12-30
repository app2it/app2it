# All providers are mocked and every run is plan-only. These tests never
# create AWS resources or touch the installed platform's state.
mock_provider "aws" {
  override_during = plan
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{\"Version\":\"2012-10-17\",\"Statement\":[]}" }
  }
  mock_resource "aws_acm_certificate" {
    defaults = { arn = "arn:aws:acm:us-east-1:123456789012:certificate/00000000-0000-0000-0000-000000000000", domain_validation_options = [{ domain_name = "api.apps.example.com", resource_record_name = "_mock.apps.example.com", resource_record_type = "CNAME", resource_record_value = "_mock.aws" }] }
  }
  mock_data "aws_partition" {
    defaults = { partition = "aws", dns_suffix = "amazonaws.com", reverse_dns_prefix = "com.amazonaws" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012", arn = "arn:aws:iam::123456789012:root", user_id = "test" }
  }
  mock_data "aws_availability_zones" {
    defaults = { names = ["us-east-1a", "us-east-1b", "us-east-1c"] }
  }
  mock_data "aws_ssm_parameter" {
    defaults = { value = "ami-0123456789abcdef0" }
  }
  mock_data "aws_rds_engine_version" {
    defaults = { version_actual = "18.7" }
  }
  mock_resource "aws_rds_cluster" {
    defaults = { master_user_secret = [{ secret_arn = "arn:aws:secretsmanager:us-east-1:123456789012:secret:mock", kms_key_id = "mock", secret_status = "active" }] }
  }
  mock_resource "aws_db_instance" {
    defaults = { address = "postgres.mock", master_user_secret = [{ secret_arn = "arn:aws:secretsmanager:us-east-1:123456789012:secret:postgres", kms_key_id = "mock", secret_status = "active" }] }
  }
  mock_resource "aws_cloudformation_stack" {
    defaults = { outputs = { VersionArn = "arn:aws:lambda:us-east-1:123456789012:network-connector:mock:1" } }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::123456789012:role/mock" }
  }
  mock_resource "aws_iam_policy" {
    defaults = { arn = "arn:aws:iam::123456789012:policy/mock" }
  }
  mock_resource "aws_lb" {
    defaults = { arn = "arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/mock/0000000000000000" }
  }
  mock_resource "aws_lb_target_group" {
    defaults = { arn = "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/mock/0000000000000000" }
  }
  mock_resource "aws_lb_listener" {
    defaults = { arn = "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/app/mock/0000000000000000/0000000000000000" }
  }
  mock_resource "aws_wafv2_web_acl" {
    defaults = { arn = "arn:aws:wafv2:us-east-1:123456789012:regional/webacl/mock/00000000-0000-0000-0000-000000000000" }
  }
  mock_resource "aws_kms_key" {
    defaults = { arn = "arn:aws:kms:us-east-1:123456789012:key/00000000-0000-0000-0000-000000000000" }
  }
  mock_resource "aws_instance" {
    defaults = { private_ip = "10.42.80.5", iam_instance_profile = "" }
  }
}
mock_provider "aws" {
  alias           = "edge"
  override_during = plan
  mock_resource "aws_acm_certificate" {
    defaults = { arn = "arn:aws:acm:us-east-1:123456789012:certificate/00000000-0000-0000-0000-000000000000", domain_validation_options = [{ domain_name = "apps.example.com", resource_record_name = "_mock.apps.example.com", resource_record_type = "CNAME", resource_record_value = "_mock.aws" }] }
  }
}
variables {
  account_id                     = "123456789012"
  app_domain                     = "apps.example.com"
  enable_databases               = true
  enable_control_plane_host      = true
  control_plane_release_digest   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
  control_plane_installer_digest = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
  app_hosted_zone_id             = "ZMOCK"
  enable_ec2_builds              = true
  build_ami_id                   = "ami-0123456789abcdef0"
  enable_managed_build_proxy     = true
  build_proxy_ami_id             = "ami-0123456789abcdef1"
}
run "console_has_a_separate_scoped_route" {
  command = plan
  assert {
    condition     = aws_lb_listener_rule.hosting_console[0].priority == 15 && aws_lb_listener_rule.hosting_console[0].action[0].target_group_arn == aws_lb_target_group.hosting["api"].arn
    error_message = "Console routes must forward to the control plane in their own rule."
  }
  assert {
    condition     = one(aws_lb_listener_rule.hosting_console[0].condition).path_pattern[0].values == toset(["/console", "/console/*"])
    error_message = "The console rule must allow only /console and /console/*, never internal APIs."
  }
  assert {
    condition     = one(aws_lb_listener_rule.hosting_api[0].condition).path_pattern[0].values == toset(["/api/*", "/healthz", "/auth/*", "/scim/*", "/webhooks/github"])
    error_message = "The five-pattern API allowlist must remain scoped and separate."
  }
  assert {
    condition     = aws_lb_listener.hosting_https[0].default_action[0].type == "fixed-response" && aws_lb_listener.hosting_https[0].default_action[0].fixed_response[0].status_code == "404"
    error_message = "Unmatched public paths must retain the default 404."
  }
  assert {
    condition     = toset(flatten([for c in aws_lb_listener_rule.hosting_ingest[0].condition : c.path_pattern[*].values])) == toset(["/internal/logs"])
    error_message = "Only /internal/logs may reach the control plane; /internal/deploy and /internal/authorize must stay at the default 404."
  }
}
run "managed_proxy_is_isolated" {
  command = plan
  override_resource {
    target          = aws_security_group.builds[0]
    override_during = plan
    values          = { id = "sg-builds-mock" }
  }
  assert {
    condition     = aws_instance.build_proxy[0].associate_public_ip_address == false && (aws_instance.build_proxy[0].iam_instance_profile == null || aws_instance.build_proxy[0].iam_instance_profile == "")
    error_message = "Proxy must have neither public IP nor instance role."
  }
  assert {
    condition     = aws_instance.build_proxy[0].root_block_device[0].encrypted && aws_instance.build_proxy[0].root_block_device[0].delete_on_termination
    error_message = "Proxy root disk must be encrypted and deleted with the instance."
  }
  assert {
    condition     = length(aws_route_table.builds[0].route) == 0 && aws_vpc_security_group_egress_rule.build_proxy[0].cidr_ipv4 == "10.42.80.5/32"
    error_message = "Builds must have no Internet route and only the proxy IPv4 egress rule."
  }
  assert {
    condition     = aws_vpc_security_group_ingress_rule.proxy_builds[0].referenced_security_group_id == aws_security_group.builds[0].id && aws_vpc_security_group_egress_rule.proxy_https[0].from_port == 443 && aws_vpc_security_group_egress_rule.proxy_https[0].to_port == 443
    error_message = "Only build guests may access the proxy, whose egress is HTTPS only."
  }
  assert {
    condition     = local.build_proxy_address == "10.42.80.5" && aws_instance.build_proxy[0].tags["app2it:purpose"] == "build-proxy"
    error_message = "Host config must select the managed proxy, which must not be tagged as a reapable build."
  }
}
run "wildcard_policy_is_rejected" {
  command = plan
  variables { build_proxy_allowed_hosts = ["*.npmjs.org"] }
  expect_failures = [var.build_proxy_allowed_hosts]
}
run "external_proxy_remains_supported" {
  command = plan
  variables {
    enable_managed_build_proxy = false
    build_proxy_ipv4           = "10.42.1.10"
  }
  assert {
    condition     = length(aws_instance.build_proxy) == 0 && local.build_proxy_address == "10.42.1.10"
    error_message = "An external proxy must not provision a managed host."
  }
}

run "customer_boundaries_and_scoped_runtime_management" {
  command = plan
  variables {
    platform_permissions_boundary_arn = "arn:aws:iam::123456789012:policy/CustomerPlatformBoundary"
    project_execution_boundary_arn    = "arn:aws:iam::123456789012:policy/CustomerRuntimeBoundary"
    enable_database_test_role         = true
  }
  assert {
    condition = alltrue([
      aws_iam_role.control_plane_host[0].permissions_boundary == var.platform_permissions_boundary_arn,
      aws_iam_role.connector[0].permissions_boundary == var.platform_permissions_boundary_arn,
      aws_iam_role.database_test[0].permissions_boundary == var.platform_permissions_boundary_arn
    ])
    error_message = "Terraform-created platform roles must carry the customer's ceiling."
  }
  assert {
    condition     = length(aws_iam_policy.project_execution_boundary) == 0 && local.project_boundary_arn == var.project_execution_boundary_arn
    error_message = "app2it must reuse the customer's runtime boundary instead of creating a replacement."
  }
  assert {
    condition = one([
      for s in jsondecode(aws_iam_role_policy.project_execution_manager[0].policy).Statement : s
      if s.Sid == "SetProjectLogPolicy"
    ]).Condition.StringEquals["iam:PermissionsBoundary"] == var.project_execution_boundary_arn
    error_message = "Inline policies must not be writable on an unbounded role, even if it has matching tags."
  }
  assert {
    condition = one([
      for s in jsondecode(aws_iam_role_policy.project_execution_manager[0].policy).Statement : s
      if s.Sid == "CreateBoundedProjectRoles"
    ]).Condition.StringEquals["iam:PermissionsBoundary"] == var.project_execution_boundary_arn
    error_message = "Runtime role creation must require the exact customer boundary."
  }
  assert {
    condition = one([
      for s in jsondecode(aws_iam_role_policy.project_execution_manager[0].policy).Statement : s
      if s.Sid == "PassProjectRolesToLambda"
    ]).Condition.StringEquals["iam:PassedToService"] == "lambda.amazonaws.com"
    error_message = "Runtime roles must not be passable to arbitrary AWS services."
  }
}

run "network_resources_have_installation_ownership" {
  command = plan
  assert {
    condition = alltrue([
      for resource in concat(
        aws_vpc.database, aws_subnet.private, aws_subnet.public,
        aws_subnet.builds, aws_subnet.build_proxy, aws_subnet.hosting_public,
        aws_security_group.apps, aws_security_group.control_plane,
        aws_security_group.database, aws_security_group.secrets_endpoint,
        aws_security_group.builds, aws_security_group.build_proxy,
        aws_route_table.public, aws_route_table.private, aws_route_table.builds,
        aws_internet_gateway.database, aws_eip.nat, aws_nat_gateway.database,
        aws_vpc_endpoint.secrets, aws_vpc_security_group_ingress_rule.build_ssh,
        aws_vpc_security_group_egress_rule.build_proxy
      ) : resource.tags["app2it:installation"] == local.name
    ])
    error_message = "Network resources must carry the stable installation ownership tag used by installer IAM."
  }
}

run "database_resources_match_installer_scope" {
  command = plan
  assert {
    condition = alltrue([
      for resource in concat(
        aws_db_subnet_group.database, aws_rds_cluster_parameter_group.database,
        aws_rds_cluster.database, aws_rds_cluster_instance.database
      ) : resource.tags["app2it:installation"] == local.name
    ])
    error_message = "Aurora resources must carry the installation ownership tag used by installer IAM."
  }
  assert {
    condition = (
      aws_rds_cluster.database[0].cluster_identifier == "${local.name}-aurora" &&
      aws_rds_cluster_instance.database[0].identifier == "${local.name}-aurora-writer" &&
      aws_rds_cluster.database[0].manage_master_user_password &&
      aws_rds_cluster.database[0].storage_encrypted &&
      !aws_rds_cluster_instance.database[0].publicly_accessible
    )
    error_message = "Aurora names and settings must match scripts/installer-database-policy.py."
  }
}

run "database_writer_defaults_to_serverless" {
  command = plan
  assert {
    condition     = aws_rds_cluster_instance.database[0].instance_class == "db.serverless" && !aws_rds_cluster_instance.database[0].apply_immediately
    error_message = "Installations default to a Serverless v2 writer changed only in the maintenance window."
  }
}

run "database_writer_can_be_a_fixed_class" {
  command = plan
  variables {
    database_instance_class    = "db.t4g.medium"
    database_apply_immediately = true
  }
  assert {
    condition     = aws_rds_cluster_instance.database[0].instance_class == "db.t4g.medium" && aws_rds_cluster_instance.database[0].apply_immediately
    error_message = "A dev installation can use a smaller fixed writer class."
  }
}

run "database_writer_class_is_validated" {
  command = plan
  variables {
    database_instance_class = "t4g.medium"
  }
  expect_failures = [var.database_instance_class]
}

run "aurora_is_the_default_database" {
  command = plan
  assert {
    condition     = length(aws_rds_cluster.database) == 1 && length(aws_db_instance.database) == 0
    error_message = "Aurora stays the default."
  }
  assert {
    condition     = local.app_database_connections == 20
    error_message = "Aurora allows each app 20 connections."
  }
}

run "small_postgres_replaces_aurora" {
  command = plan
  variables {
    database_engine = "postgres"
  }
  assert {
    condition     = length(aws_rds_cluster.database) + length(aws_rds_cluster_instance.database) + length(aws_rds_cluster_parameter_group.database) == 0
    error_message = "An installation has one database."
  }
  assert {
    condition = (
      aws_db_instance.database[0].identifier == "${local.name}-postgres" &&
      aws_db_instance.database[0].tags["app2it:installation"] == local.name &&
      aws_db_instance.database[0].engine == "postgres" &&
      aws_db_instance.database[0].engine_version == "18.7" &&
      aws_db_instance.database[0].manage_master_user_password &&
      aws_db_instance.database[0].storage_encrypted &&
      !aws_db_instance.database[0].publicly_accessible
    )
    error_message = "The instance's name and settings must match scripts/installer-database-policy.py."
  }
  assert {
    condition = (
      aws_db_instance.database[0].instance_class == "db.t4g.micro" &&
      aws_db_instance.database[0].allocated_storage == 20 &&
      aws_db_instance.database[0].max_allocated_storage == 100 &&
      aws_db_instance.database[0].backup_retention_period == 7 &&
      aws_db_instance.database[0].deletion_protection
    )
    error_message = "The small database is cheap, grows its disk, and keeps backups and deletion protection."
  }
  assert {
    condition = (
      local.tenant_db_host == "postgres.mock" &&
      local.tenant_db_secret_arn == "arn:aws:secretsmanager:us-east-1:123456789012:secret:postgres" &&
      local.app_database_connections == 10
    )
    error_message = "The control plane must use the small database, with fewer connections for each app."
  }
}

run "small_postgres_can_be_larger" {
  command = plan
  variables {
    database_engine         = "postgres"
    database_instance_class = "db.t4g.small"
    database_storage_gib    = 50
  }
  assert {
    condition     = aws_db_instance.database[0].instance_class == "db.t4g.small" && aws_db_instance.database[0].max_allocated_storage == 250
    error_message = "A small installation can choose a larger instance and disk."
  }
}

run "database_engine_is_validated" {
  command = plan
  variables {
    database_engine = "mysql"
  }
  expect_failures = [var.database_engine]
}

run "keys_and_secrets_have_installation_ownership" {
  command = plan
  assert {
    condition = alltrue([
      for resource in concat([aws_kms_key.secrets], aws_kms_key.data, aws_secretsmanager_secret.control_plane_config) :
      resource.tags["app2it:installation"] == local.name
    ])
    error_message = "Installation keys and named secrets must carry the ownership tag used by installer IAM."
  }
  assert {
    condition     = !aws_kms_key.secrets.multi_region && aws_kms_key.secrets.enable_key_rotation && aws_kms_key.data[0].enable_key_rotation
    error_message = "Installation keys must match the key shape in scripts/installer-secrets-policy.py."
  }
}

run "stacks_have_installation_ownership" {
  command = plan
  variables {
    enable_routing = true
  }
  assert {
    condition = alltrue([
      for stack in concat(aws_cloudformation_stack.connector, aws_cloudformation_stack.oac) :
      stack.tags["app2it:installation"] == local.name && stack.iam_role_arn == null
    ])
    error_message = "CloudFormation stacks must carry the ownership tag and use no service role (installer-stacks-policy.py)."
  }
  assert {
    condition     = length(aws_cloudformation_stack.oac) == 1 && length(aws_cloudformation_stack.connector) == 1
    error_message = "Both stacks must be planned for this check."
  }
}

run "edge_resources_have_installation_ownership" {
  command = plan
  variables {
    enable_routing = true
  }
  assert {
    condition = alltrue([
      for resource in concat(
        aws_acm_certificate.apps, aws_acm_certificate.hosting, aws_cloudfront_key_value_store.routes,
        aws_cloudfront_function.route, aws_cloudfront_distribution.apps
      ) : resource.tags["app2it:installation"] == local.name
    ])
    error_message = "Certificates and CloudFront resources must carry the ownership tag used by installer IAM."
  }
  assert {
    condition     = aws_acm_certificate.apps[0].domain_name == "*.${var.app_domain}" && aws_acm_certificate.hosting[0].domain_name == "api.${var.app_domain}"
    error_message = "Certificate names must match scripts/installer-edge-policy.py."
  }
}

run "ingress_resources_have_installation_ownership" {
  command = plan
  assert {
    condition = alltrue([
      for resource in concat(
        aws_lb.hosting, values(aws_lb_target_group.hosting), aws_lb_listener.hosting_http, aws_lb_listener.hosting_https,
        aws_lb_listener_rule.hosting_api, aws_lb_listener_rule.hosting_git, aws_lb_listener_rule.hosting_ingest,
        aws_wafv2_web_acl.hosting, aws_cloudwatch_log_group.audit
      ) : resource.tags["app2it:installation"] == local.name
    ])
    error_message = "Load balancer, WAF and audit log resources must carry the ownership tag used by installer IAM."
  }
  assert {
    condition     = aws_lb_listener.hosting_https[0].ssl_policy == "ELBSecurityPolicy-TLS13-1-2-2021-06" && aws_lb_listener.hosting_http[0].protocol == "HTTP"
    error_message = "Listener settings must match scripts/installer-ingress-policy.py."
  }
}

run "platform_compute_has_pinned_image_and_owned_disks" {
  command = plan
  variables { control_plane_ami_id = "ami-0123456789abcdef2" }
  assert {
    condition     = aws_instance.control_plane[0].ami == var.control_plane_ami_id && length(data.aws_ssm_parameter.control_plane_ami) == 0
    error_message = "A reviewed controller AMI pin must bypass the moving public SSM parameter."
  }
  assert {
    condition = alltrue([
      aws_instance.control_plane[0].tags["app2it:installation"] == local.name,
      aws_instance.control_plane[0].tags["app2it:purpose"] == "control-plane",
      aws_instance.control_plane[0].volume_tags["app2it:installation"] == local.name,
      aws_instance.control_plane[0].volume_tags["app2it:purpose"] == "control-plane",
      aws_instance.build_proxy[0].tags["app2it:installation"] == local.name,
      aws_instance.build_proxy[0].volume_tags["app2it:purpose"] == "build-proxy"
    ])
    error_message = "Platform instances and root disks must have explicit stable ownership/purpose tags."
  }
}

run "app_sign_in_reaches_the_control_plane" {
  command = plan
  variables { enable_routing = true }
  override_resource {
    target          = aws_cloudformation_stack.oac[0]
    override_during = plan
    values          = { outputs = { Id = "E2MOCKOAC" } }
  }
  assert {
    condition     = aws_lb_listener_rule.hosting_app_auth[0].priority == 12 && aws_lb_listener_rule.hosting_app_auth[0].action[0].target_group_arn == aws_lb_target_group.hosting["api"].arn
    error_message = "Sign-in and the JWKS must reach the control plane in their own rule at priority 12."
  }
  assert {
    condition     = one(aws_lb_listener_rule.hosting_app_auth[0].condition).path_pattern[0].values == toset(["/_app2it/*", "/.well-known/app2it/*"])
    error_message = "The sign-in rule must allow only the sign-in and JWKS paths."
  }
  assert {
    condition     = [for b in aws_cloudfront_distribution.apps[0].ordered_cache_behavior : b.path_pattern] == ["/_app2it/start", "/_app2it/callback", "/_app2it/logout"]
    error_message = "Only the sign-in paths may use the control-plane origin; /_app2it/auth stays on the default behavior."
  }
  assert {
    condition     = alltrue([for b in aws_cloudfront_distribution.apps[0].ordered_cache_behavior : b.target_origin_id == "control-plane" && length(b.function_association) == 1])
    error_message = "Sign-in behaviors must use the control-plane origin and the route function, which signs them."
  }
  assert {
    condition     = contains([for o in aws_cloudfront_distribution.apps[0].origin : o.domain_name], "api.apps.example.com")
    error_message = "The control-plane origin must be api.<app domain>."
  }
  assert {
    condition     = contains(tolist(aws_cloudfront_cache_policy.apps[0].parameters_in_cache_key_and_forwarded_to_origin[0].headers_config[0].headers[0].items), "App2it-Identity")
    error_message = "Responses on protected hosts must never be shared between users: App2it-Identity is in the cache key."
  }
}
run "route_function_fits_cloudfront" {
  command = plan
  variables { enable_routing = true }
  override_resource {
    target          = aws_cloudformation_stack.oac[0]
    override_during = plan
    values          = { outputs = { Id = "E2MOCKOAC" } }
  }
  assert {
    condition     = length(aws_cloudfront_function.route[0].code) <= 10240 && strcontains(aws_cloudfront_function.route[0].code, "const rootDomain = \"apps.example.com\";")
    error_message = "The route function must embed the quoted domain and fit CloudFront's 10 KB limit."
  }
}
run "overlong_app_domain_is_rejected" {
  command = plan
  variables { app_domain = "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx.example.com" }
  expect_failures = [var.app_domain]
}
run "nat_gateway_by_default" {
  command = plan
  assert {
    condition     = length(aws_nat_gateway.database) == 1 && length(aws_instance.nat) == 0 && length(aws_vpc_endpoint.secrets) == 1
    error_message = "By default an installation keeps its NAT gateway and Secrets Manager endpoint."
  }
}
run "nat_instance_replaces_the_gateway" {
  command = plan
  variables {
    database_nat_instance_type = "t4g.nano"
    enable_secrets_endpoint    = false
  }
  override_resource {
    target          = aws_subnet.public[0]
    override_during = plan
    values          = { id = "subnet-public-mock" }
  }
  assert {
    condition     = length(aws_nat_gateway.database) == 0 && length(aws_eip.nat) == 0 && length(aws_vpc_endpoint.secrets) == 0
    error_message = "A NAT instance replaces the gateway and its address; the endpoint can be left out."
  }
  assert {
    condition     = aws_instance.nat[0].associate_public_ip_address && aws_instance.nat[0].source_dest_check == false && aws_instance.nat[0].subnet_id == "subnet-public-mock"
    error_message = "The NAT instance must sit in the public subnet, with a public IP, forwarding traffic."
  }
  assert {
    condition     = (aws_instance.nat[0].iam_instance_profile == null || aws_instance.nat[0].iam_instance_profile == "") && aws_instance.nat[0].metadata_options[0].http_tokens == "required" && aws_instance.nat[0].root_block_device[0].encrypted
    error_message = "The NAT instance has no role, requires IMDSv2 and an encrypted disk."
  }
  assert {
    condition     = aws_instance.nat[0].tags["app2it:purpose"] == "nat" && aws_instance.nat[0].volume_tags["app2it:purpose"] == "nat"
    error_message = "The installer grant only allows NAT launches tagged with the nat purpose."
  }
  assert {
    condition     = aws_vpc_security_group_ingress_rule.nat_vpc[0].cidr_ipv4 == var.database_vpc_cidr
    error_message = "Only the VPC may send traffic through the NAT instance."
  }
}
run "no_endpoint_requires_nat" {
  command = plan
  variables {
    enable_database_nat        = false
    enable_secrets_endpoint    = false
    enable_control_plane_host  = false
    enable_ec2_builds          = false
    enable_managed_build_proxy = false
  }
  expect_failures = [var.enable_secrets_endpoint]
}
