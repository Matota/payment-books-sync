# API Gateway gives an HTTPS address without a domain name or a load balancer.
resource "aws_apigatewayv2_api" "main" {
  name          = local.name
  protocol_type = "HTTP"
}

resource "aws_apigatewayv2_vpc_link" "main" {
  name               = local.name
  subnet_ids         = aws_subnet.public[*].id
  security_group_ids = [aws_security_group.vpc_link.id]
}

resource "aws_apigatewayv2_integration" "app" {
  api_id             = aws_apigatewayv2_api.main.id
  integration_type   = "HTTP_PROXY"
  integration_method = "ANY"
  integration_uri    = aws_service_discovery_service.app.arn
  connection_type    = "VPC_LINK"
  connection_id      = aws_apigatewayv2_vpc_link.main.id
}

# Routes are listed one by one, so nothing is public by accident.
resource "aws_apigatewayv2_route" "main" {
  for_each = toset([
    "GET /healthz",
    "POST /webhooks/razorpay",
    "GET /",
    "GET /signin",
    "GET /signin/callback",
    "POST /signout",
    "GET /review",
    "POST /review/replay",
    "POST /review/by-hand",
  ])

  api_id    = aws_apigatewayv2_api.main.id
  route_key = each.key
  target    = "integrations/${aws_apigatewayv2_integration.app.id}"
}

moved {
  from = aws_apigatewayv2_route.health
  to   = aws_apigatewayv2_route.main["GET /healthz"]
}

moved {
  from = aws_apigatewayv2_route.razorpay
  to   = aws_apigatewayv2_route.main["POST /webhooks/razorpay"]
}

resource "aws_apigatewayv2_stage" "default" {
  api_id      = aws_apigatewayv2_api.main.id
  name        = "$default"
  auto_deploy = true

  default_route_settings {
    throttling_rate_limit  = 50
    throttling_burst_limit = 100
  }
}
