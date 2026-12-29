resource "aws_ecr_repository" "app" {
  name                 = local.name
  image_tag_mutability = "IMMUTABLE"

  image_scanning_configuration { scan_on_push = true }
}

# Ten images is enough history to roll back to.
resource "aws_ecr_lifecycle_policy" "app" {
  repository = aws_ecr_repository.app.name
  policy = jsonencode({
    rules = [{
      rulePriority = 1
      selection    = { tagStatus = "any", countType = "imageCountMoreThan", countNumber = 10 }
      action       = { type = "expire" }
    }]
  })
}

resource "aws_cloudwatch_log_group" "app" {
  name              = "/${local.name}/service"
  retention_in_days = 30
}

data "aws_iam_policy_document" "assume_ecs" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["ecs-tasks.amazonaws.com"]
    }
  }
}

# Used by ECS to pull the image and write logs.
resource "aws_iam_role" "execution" {
  name               = "${local.name}-execution"
  assume_role_policy = data.aws_iam_policy_document.assume_ecs.json
}

resource "aws_iam_role_policy_attachment" "execution" {
  role       = aws_iam_role.execution.name
  policy_arn = "arn:aws:iam::aws:policy/service-role/AmazonECSTaskExecutionRolePolicy"
}

# Its value is set by hand, so it never reaches Terraform or Git. See docs/deploy.md.
resource "aws_secretsmanager_secret" "webhook_secrets" {
  name                    = "${local.name}/razorpay-webhook-secrets"
  recovery_window_in_days = 7
}

# Holds JSON with the Razorpay, Zoho and Google credentials. Also set by hand.
resource "aws_secretsmanager_secret" "api_credentials" {
  name                    = "${local.name}/api-credentials"
  recovery_window_in_days = 7
}

data "aws_iam_policy_document" "read_secrets" {
  statement {
    actions = ["secretsmanager:GetSecretValue"]
    resources = [
      aws_secretsmanager_secret.database_url.arn,
      aws_secretsmanager_secret.webhook_secrets.arn,
      aws_secretsmanager_secret.api_credentials.arn,
    ]
  }
}

resource "aws_iam_role_policy" "read_secrets" {
  name   = "read-secrets"
  role   = aws_iam_role.execution.id
  policy = data.aws_iam_policy_document.read_secrets.json
}

# Used by the service itself.
resource "aws_iam_role" "task" {
  name               = "${local.name}-task"
  assume_role_policy = data.aws_iam_policy_document.assume_ecs.json
}

resource "aws_ecs_cluster" "main" {
  name = local.name
}

resource "aws_ecs_task_definition" "app" {
  family                   = local.name
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512
  execution_role_arn       = aws_iam_role.execution.arn
  task_role_arn            = aws_iam_role.task.arn

  runtime_platform {
    cpu_architecture        = "ARM64"
    operating_system_family = "LINUX"
  }

  container_definitions = jsonencode([{
    name                   = "app"
    image                  = "${aws_ecr_repository.app.repository_url}:not-deployed-yet"
    essential              = true
    readonlyRootFilesystem = true
    stopTimeout            = 30
    portMappings           = [{ containerPort = local.port }]
    environment = [
      { name = "PORT", value = tostring(local.port) },
      { name = "QUEUE_URL", value = aws_sqs_queue.events.url },
      { name = "PUBLIC_URL", value = aws_apigatewayv2_api.main.api_endpoint },
      { name = "REVIEW_FINANCE", value = join(",", var.review_finance) },
      { name = "REVIEW_VIEWERS", value = join(",", var.review_viewers) },
    ]
    secrets = concat([
      { name = "DATABASE_URL", valueFrom = aws_secretsmanager_secret.database_url.arn },
      { name = "RAZORPAY_WEBHOOK_SECRETS", valueFrom = aws_secretsmanager_secret.webhook_secrets.arn },
      ], [
      for name in [
        "RAZORPAY_KEY_ID", "RAZORPAY_KEY_SECRET", "ZOHO_CLIENT_ID", "ZOHO_CLIENT_SECRET",
        "ZOHO_REFRESH_TOKEN", "ZOHO_ORGANIZATION_ID", "ZOHO_ACCOUNT_ID",
        "GOOGLE_CLIENT_ID", "GOOGLE_CLIENT_SECRET", "SESSION_KEY",
      ] : { name = name, valueFrom = "${aws_secretsmanager_secret.api_credentials.arn}:${name}::" }
    ])
    healthCheck = {
      command     = ["CMD", "/server", "-healthcheck"]
      interval    = 15
      timeout     = 5
      retries     = 3
      startPeriod = 10
    }
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        awslogs-group         = aws_cloudwatch_log_group.app.name
        awslogs-region        = var.region
        awslogs-stream-prefix = "app"
      }
    }
  }])
}

resource "aws_service_discovery_private_dns_namespace" "main" {
  name = "${local.name}.internal"
  vpc  = aws_vpc.main.id
}

# SRV records carry the port, which API Gateway needs.
resource "aws_service_discovery_service" "app" {
  name = "app"

  dns_config {
    namespace_id = aws_service_discovery_private_dns_namespace.main.id
    dns_records {
      type = "SRV"
      ttl  = 10
    }
  }
}

resource "aws_ecs_service" "app" {
  name                               = local.name
  cluster                            = aws_ecs_cluster.main.id
  task_definition                    = aws_ecs_task_definition.app.arn
  launch_type                        = "FARGATE"
  desired_count                      = 1
  deployment_minimum_healthy_percent = 100
  deployment_maximum_percent         = 200

  deployment_circuit_breaker {
    enable   = true
    rollback = true
  }

  network_configuration {
    subnets          = aws_subnet.public[*].id
    security_groups  = [aws_security_group.service.id]
    assign_public_ip = true
  }

  service_registries {
    registry_arn   = aws_service_discovery_service.app.arn
    container_name = "app"
    container_port = local.port
  }

  # The pipeline deploys new images, so Terraform must not roll them back.
  lifecycle { ignore_changes = [task_definition] }

  depends_on = [aws_iam_role_policy_attachment.execution, aws_route_table_association.public]
}
