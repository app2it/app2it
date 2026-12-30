# Optional shared database infrastructure. App2it owns logical tenant lifecycle;
# Terraform owns the database (Aurora, or one RDS for PostgreSQL instance),
# private network, and WebFunction connector.
locals {
  aurora   = var.enable_databases && var.database_engine == "aurora"
  postgres = var.enable_databases && var.database_engine == "postgres"
  # What the rest of the installation needs from either one.
  tenant_db_host       = one(concat(aws_rds_cluster.database[*].endpoint, aws_db_instance.database[*].address))
  tenant_db_secret_arn = one(concat(aws_rds_cluster.database[*].master_user_secret[0].secret_arn, aws_db_instance.database[*].master_user_secret[0].secret_arn))
  # The smallest instance allows 78 connections, for app2it and every app.
  app_database_connections = local.postgres ? 10 : 20
}
data "aws_availability_zones" "available" { state = "available" }

resource "aws_vpc" "database" {
  count                = var.enable_databases ? 1 : 0
  cidr_block           = var.database_vpc_cidr
  enable_dns_support   = true
  enable_dns_hostnames = true
  tags                 = merge(local.installation_tags, { Name = "${local.name}-database" })
}

resource "aws_subnet" "private" {
  count             = var.enable_databases ? 3 : 0
  vpc_id            = aws_vpc.database[0].id
  cidr_block        = cidrsubnet(var.database_vpc_cidr, 4, count.index)
  availability_zone = data.aws_availability_zones.available.names[count.index]
  tags              = merge(local.installation_tags, { Name = "${local.name}-private-${count.index}" })
}

resource "aws_security_group" "apps" {
  count       = var.enable_databases ? 1 : 0
  name_prefix = "${local.name}-apps-"
  vpc_id      = aws_vpc.database[0].id
  description = "Outbound access for WebFunction network connectors"
  tags        = local.installation_tags
}
resource "aws_vpc_security_group_egress_rule" "apps" {
  count             = var.enable_databases ? 1 : 0
  security_group_id = aws_security_group.apps[0].id
  ip_protocol       = "-1"
  cidr_ipv4         = "0.0.0.0/0"
  tags              = local.installation_tags
}
resource "aws_security_group" "control_plane" {
  count       = var.enable_databases ? 1 : 0
  name_prefix = "${local.name}-control-plane-"
  vpc_id      = aws_vpc.database[0].id
  description = "Attach to the control-plane host and temporary Aurora test runner"
  tags        = local.installation_tags
}
resource "aws_vpc_security_group_egress_rule" "control_plane" {
  count             = var.enable_databases ? 1 : 0
  security_group_id = aws_security_group.control_plane[0].id
  ip_protocol       = "-1"
  cidr_ipv4         = "0.0.0.0/0"
  tags              = local.installation_tags
}
resource "aws_security_group" "database" {
  count       = var.enable_databases ? 1 : 0
  name_prefix = "${local.name}-aurora-"
  vpc_id      = aws_vpc.database[0].id
  description = "Postgres accepts only app and control-plane security groups"
  tags        = local.installation_tags
}
resource "aws_vpc_security_group_ingress_rule" "database_apps" {
  count                        = var.enable_databases ? 1 : 0
  security_group_id            = aws_security_group.database[0].id
  referenced_security_group_id = aws_security_group.apps[0].id
  ip_protocol                  = "tcp"
  from_port                    = 5432
  to_port                      = 5432
  tags                         = local.installation_tags
}
resource "aws_vpc_security_group_ingress_rule" "database_control_plane" {
  count                        = var.enable_databases ? 1 : 0
  security_group_id            = aws_security_group.database[0].id
  referenced_security_group_id = aws_security_group.control_plane[0].id
  ip_protocol                  = "tcp"
  from_port                    = 5432
  to_port                      = 5432
  tags                         = local.installation_tags
}

# Private control-plane processes need Secrets Manager without public routing.
# With outbound internet through NAT the endpoint is optional: Secrets Manager
# is then reached over its public TLS endpoint instead.
resource "aws_security_group" "secrets_endpoint" {
  count       = var.enable_databases && var.enable_secrets_endpoint ? 1 : 0
  name_prefix = "${local.name}-secrets-endpoint-"
  vpc_id      = aws_vpc.database[0].id
  tags        = local.installation_tags
}
resource "aws_vpc_security_group_ingress_rule" "secrets_control_plane" {
  count                        = var.enable_databases && var.enable_secrets_endpoint ? 1 : 0
  security_group_id            = aws_security_group.secrets_endpoint[0].id
  referenced_security_group_id = aws_security_group.control_plane[0].id
  ip_protocol                  = "tcp"
  from_port                    = 443
  to_port                      = 443
  tags                         = local.installation_tags
}
resource "aws_vpc_endpoint" "secrets" {
  count               = var.enable_databases && var.enable_secrets_endpoint ? 1 : 0
  vpc_id              = aws_vpc.database[0].id
  service_name        = "com.amazonaws.${var.region}.secretsmanager"
  vpc_endpoint_type   = "Interface"
  subnet_ids          = aws_subnet.private[*].id
  security_group_ids  = [aws_security_group.secrets_endpoint[0].id]
  private_dns_enabled = true
  tags                = local.installation_tags
}

# One NAT gateway, or a NAT instance (nat.tf); production can extend this to per-AZ NAT.
# Database subnets themselves remain private, with no direct internet route.
resource "aws_internet_gateway" "database" {
  count  = var.enable_databases && var.enable_database_nat ? 1 : 0
  vpc_id = aws_vpc.database[0].id
  tags   = local.installation_tags
}
resource "aws_subnet" "public" {
  count             = var.enable_databases && var.enable_database_nat ? 1 : 0
  vpc_id            = aws_vpc.database[0].id
  cidr_block        = cidrsubnet(var.database_vpc_cidr, 4, 8)
  availability_zone = data.aws_availability_zones.available.names[0]
  tags              = local.installation_tags
}
resource "aws_route_table" "public" {
  count  = var.enable_databases && var.enable_database_nat ? 1 : 0
  vpc_id = aws_vpc.database[0].id
  route {
    cidr_block = "0.0.0.0/0"
    gateway_id = aws_internet_gateway.database[0].id
  }
  tags = local.installation_tags
}
resource "aws_route_table_association" "public" {
  count          = var.enable_databases && var.enable_database_nat ? 1 : 0
  subnet_id      = aws_subnet.public[0].id
  route_table_id = aws_route_table.public[0].id
}
resource "aws_eip" "nat" {
  count  = local.nat_gateway ? 1 : 0
  domain = "vpc"
  tags   = local.installation_tags
}
resource "aws_nat_gateway" "database" {
  count         = local.nat_gateway ? 1 : 0
  subnet_id     = aws_subnet.public[0].id
  allocation_id = aws_eip.nat[0].id
  depends_on    = [aws_internet_gateway.database]
  tags          = local.installation_tags
}
resource "aws_route_table" "private" {
  count  = var.enable_databases ? 1 : 0
  vpc_id = aws_vpc.database[0].id
  dynamic "route" {
    for_each = var.enable_database_nat ? [1] : []
    content {
      cidr_block           = "0.0.0.0/0"
      nat_gateway_id       = local.nat_gateway ? aws_nat_gateway.database[0].id : null
      network_interface_id = local.nat_instance ? aws_instance.nat[0].primary_network_interface_id : null
    }
  }
  tags = local.installation_tags
}
resource "aws_route_table_association" "private" {
  count          = var.enable_databases ? 3 : 0
  subnet_id      = aws_subnet.private[count.index].id
  route_table_id = aws_route_table.private[0].id
}

resource "aws_db_subnet_group" "database" {
  count      = var.enable_databases ? 1 : 0
  name       = "${local.name}-aurora"
  subnet_ids = aws_subnet.private[*].id
  tags       = local.installation_tags
}
resource "aws_rds_cluster_parameter_group" "database" {
  count  = local.aurora ? 1 : 0
  name   = "${local.name}-aurora${split(".", var.database_engine_version)[0]}"
  family = "aurora-postgresql${split(".", var.database_engine_version)[0]}"
  tags   = local.installation_tags
  parameter {
    name         = "rds.force_ssl"
    value        = "1"
    apply_method = "pending-reboot"
  }
  parameter {
    name  = "password_encryption"
    value = "scram-sha-256"
  }
  # A major upgrade needs a new group of the new family; create it before the
  # cluster switches over, then delete the old one.
  lifecycle {
    create_before_destroy = true
  }
}
resource "aws_rds_cluster" "database" {
  count                           = local.aurora ? 1 : 0
  cluster_identifier              = "${local.name}-aurora"
  engine                          = "aurora-postgresql"
  engine_version                  = var.database_engine_version
  engine_mode                     = "provisioned"
  allow_major_version_upgrade     = true
  apply_immediately               = true
  database_name                   = "${var.database_name_prefix}_control_plane"
  master_username                 = "${var.database_name_prefix}_admin"
  manage_master_user_password     = true
  storage_encrypted               = true
  kms_key_id                      = var.database_kms_key_arn != "" ? var.database_kms_key_arn : null
  db_subnet_group_name            = aws_db_subnet_group.database[0].name
  db_cluster_parameter_group_name = aws_rds_cluster_parameter_group.database[0].name
  vpc_security_group_ids          = [aws_security_group.database[0].id]
  backup_retention_period         = 7
  deletion_protection             = var.database_deletion_protection
  skip_final_snapshot             = false
  final_snapshot_identifier       = "${local.name}-aurora-final"
  tags                            = local.installation_tags
  serverlessv2_scaling_configuration {
    min_capacity = var.database_min_capacity
    max_capacity = var.database_max_capacity
  }
}
resource "aws_rds_cluster_instance" "database" {
  count                      = local.aurora ? 1 : 0
  identifier                 = "${local.name}-aurora-writer"
  cluster_identifier         = aws_rds_cluster.database[0].id
  engine                     = aws_rds_cluster.database[0].engine
  engine_version             = aws_rds_cluster.database[0].engine_version
  instance_class             = var.database_instance_class
  apply_immediately          = var.database_apply_immediately
  publicly_accessible        = false
  auto_minor_version_upgrade = true
  db_subnet_group_name       = aws_db_subnet_group.database[0].name
  tags                       = local.installation_tags
}

# Asked for a major version alone, AWS creates its default minor version, which
# can be months behind.
data "aws_rds_engine_version" "postgres" {
  count   = local.postgres ? 1 : 0
  engine  = "postgres"
  version = split(".", var.database_engine_version)[0]
  latest  = true
}

# One small RDS for PostgreSQL instance, for a small installation. It uses AWS's
# default parameter group, which already requires TLS and SCRAM passwords.
resource "aws_db_instance" "database" {
  count      = local.postgres ? 1 : 0
  identifier = "${local.name}-postgres"
  engine     = "postgres"
  # The newest minor version, so AWS's automatic upgrades are never undone.
  engine_version              = data.aws_rds_engine_version.postgres[0].version_actual
  instance_class              = var.database_instance_class == "db.serverless" ? "db.t4g.micro" : var.database_instance_class
  allow_major_version_upgrade = true
  auto_minor_version_upgrade  = true
  apply_immediately           = var.database_apply_immediately
  storage_type                = "gp3"
  allocated_storage           = var.database_storage_gib
  # A full disk stops every app, so AWS adds space before that.
  max_allocated_storage       = var.database_storage_gib * 5
  storage_encrypted           = true
  kms_key_id                  = var.database_kms_key_arn != "" ? var.database_kms_key_arn : null
  db_name                     = "${var.database_name_prefix}_control_plane"
  username                    = "${var.database_name_prefix}_admin"
  manage_master_user_password = true
  multi_az                    = false
  publicly_accessible         = false
  db_subnet_group_name        = aws_db_subnet_group.database[0].name
  vpc_security_group_ids      = [aws_security_group.database[0].id]
  backup_retention_period     = 7
  copy_tags_to_snapshot       = true
  deletion_protection         = var.database_deletion_protection
  skip_final_snapshot         = false
  final_snapshot_identifier   = "${local.name}-postgres-final"
  tags                        = local.installation_tags
}

resource "aws_iam_role" "connector" {
  permissions_boundary = var.platform_permissions_boundary_arn != "" ? var.platform_permissions_boundary_arn : null
  count                = var.enable_databases ? 1 : 0
  name                 = "${local.name}-network-connector"
  assume_role_policy   = data.aws_iam_policy_document.lambda_assume.json
}
resource "aws_iam_role_policy_attachment" "connector" {
  count      = var.enable_databases ? 1 : 0
  role       = aws_iam_role.connector[0].name
  policy_arn = "arn:${local.partition}:iam::aws:policy/AWSLambdaNetworkConnectorOperatorPolicy"
}

# The installed AWS provider lacks a native Lambda Core connector resource.
# CloudFormation's current schema supports WebFunction and LatestVersionArn.
resource "aws_cloudformation_stack" "connector" {
  count              = var.enable_databases ? 1 : 0
  name               = "${local.name}-web-network"
  timeout_in_minutes = 20
  tags               = local.installation_tags
  template_body = jsonencode({
    AWSTemplateFormatVersion = "2010-09-09"
    Resources = {
      Connector = { Type = "AWS::Lambda::NetworkConnector", Properties = {
        Name         = "${local.name}-web"
        OperatorRole = aws_iam_role.connector[0].arn
        Configuration = { VpcEgressConfiguration = {
          AssociatedComputeResourceTypes = ["WebFunction"]
          NetworkProtocol                = "IPv4"
          SubnetIds                      = aws_subnet.private[*].id
          SecurityGroupIds               = [aws_security_group.apps[0].id]
        } }
      } }
    }
    Outputs = { VersionArn = { Value = { "Fn::GetAtt" = ["Connector", "LatestVersionArn"] } } }
  })
  depends_on = [aws_iam_role_policy_attachment.connector, aws_route_table_association.private]
}

resource "aws_kms_key" "secrets" {
  description             = "app2it control-plane envelope encryption"
  enable_key_rotation     = true
  deletion_window_in_days = 30
  tags                    = local.installation_tags
}
resource "aws_kms_alias" "secrets" {
  name          = "alias/${local.name}-secrets"
  target_key_id = aws_kms_key.secrets.key_id
}

# scripts/aws-db-test.py runs a function with this role, which can read the
# database administrator's secret. Nothing else uses it, so a normal
# installation doesn't have it.
variable "enable_database_test_role" {
  type        = bool
  default     = false
  description = "Create the role that scripts/aws-db-test.py needs. It can read the database administrator's secret, so use it only in a test environment."
}
locals {
  database_test_role = var.enable_databases && var.enable_database_test_role
}
resource "aws_iam_role" "database_test" {
  permissions_boundary = var.platform_permissions_boundary_arn != "" ? var.platform_permissions_boundary_arn : null
  count                = local.database_test_role ? 1 : 0
  name                 = "${local.name}-aurora-test"
  assume_role_policy   = data.aws_iam_policy_document.lambda_assume.json
}
resource "aws_iam_role_policy_attachment" "database_test" {
  count      = local.database_test_role ? 1 : 0
  role       = aws_iam_role.database_test[0].name
  policy_arn = "arn:${local.partition}:iam::aws:policy/service-role/AWSLambdaVPCAccessExecutionRole"
}
resource "aws_iam_role_policy" "database_test" {
  count  = local.database_test_role ? 1 : 0
  role   = aws_iam_role.database_test[0].id
  policy = jsonencode({ Version = "2012-10-17", Statement = [{ Effect = "Allow", Action = ["secretsmanager:GetSecretValue"], Resource = local.tenant_db_secret_arn }] })
}
