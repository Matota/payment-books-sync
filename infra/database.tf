# These subnets have no route to the internet.
resource "aws_subnet" "database" {
  count             = 2
  vpc_id            = aws_vpc.main.id
  cidr_block        = cidrsubnet(aws_vpc.main.cidr_block, 8, 10 + count.index)
  availability_zone = data.aws_availability_zones.available.names[count.index]
  tags              = { Name = "${local.name}-database-${count.index}" }
}

resource "aws_db_subnet_group" "main" {
  name       = local.name
  subnet_ids = aws_subnet.database[*].id
}

resource "aws_security_group" "database" {
  name        = "${local.name}-database"
  description = "Postgres: inbound only from the service"
  vpc_id      = aws_vpc.main.id
}

resource "aws_vpc_security_group_ingress_rule" "database_from_service" {
  security_group_id            = aws_security_group.database.id
  referenced_security_group_id = aws_security_group.service.id
  ip_protocol                  = "tcp"
  from_port                    = 5432
  to_port                      = 5432
}

resource "aws_vpc_security_group_egress_rule" "service_to_database" {
  security_group_id            = aws_security_group.service.id
  referenced_security_group_id = aws_security_group.database.id
  ip_protocol                  = "tcp"
  from_port                    = 5432
  to_port                      = 5432
}

# Ephemeral, so the password is never written to the Terraform state.
# To change it, raise password_version.
ephemeral "random_password" "database" {
  length  = 32
  special = false # it goes into a URL
}

locals {
  password_version = 1
}

resource "aws_db_instance" "main" {
  identifier     = local.name
  engine         = "postgres"
  engine_version = "18"
  instance_class = "db.t4g.micro"
  db_name        = "app"
  username       = "app"

  password_wo         = ephemeral.random_password.database.result
  password_wo_version = local.password_version

  allocated_storage = 20
  storage_type      = "gp3"
  storage_encrypted = true

  db_subnet_group_name   = aws_db_subnet_group.main.name
  vpc_security_group_ids = [aws_security_group.database.id]
  publicly_accessible    = false

  # Kept short because free-plan accounts can refuse more. Raise it for a real customer.
  backup_retention_period   = 1
  final_snapshot_identifier = "${local.name}-final-${random_id.final_snapshot.hex}"
}

# A snapshot outlives terraform destroy, so its name must differ each time.
resource "random_id" "final_snapshot" {
  byte_length = 4
}

resource "aws_secretsmanager_secret" "database_url" {
  name                    = "${local.name}/database-url"
  recovery_window_in_days = 7
}

resource "aws_secretsmanager_secret_version" "database_url" {
  secret_id = aws_secretsmanager_secret.database_url.id
  secret_string_wo = join("", [
    "postgres://app:${ephemeral.random_password.database.result}@${aws_db_instance.main.endpoint}/app",
    "?sslmode=verify-full&sslrootcert=/rds-ca.pem",
  ])
  secret_string_wo_version = local.password_version

  # A replaced database gets a new password. Use resource_id here, not the whole
  # database: a resize would then put a password in the secret that the database
  # does not have.
  lifecycle {
    replace_triggered_by = [aws_db_instance.main.resource_id]
  }
}
