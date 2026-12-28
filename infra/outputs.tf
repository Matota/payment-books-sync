output "api_url" {
  description = "Set as the API_URL repository variable in GitHub."
  value       = aws_apigatewayv2_api.main.api_endpoint
}

output "deploy_role_arn" {
  description = "Set as the AWS_ROLE_ARN repository variable in GitHub."
  value       = aws_iam_role.deploy.arn
}
