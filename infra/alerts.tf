locals {
  runbook = "https://github.com/${var.github_owner}/${local.name}/blob/main/docs/runbook.md"
}

resource "aws_sns_topic" "alerts" {
  name = "${local.name}-alerts"
}

resource "aws_sns_topic_subscription" "email" {
  topic_arn = aws_sns_topic.alerts.arn
  protocol  = "email"
  endpoint  = var.alert_email
}

resource "aws_cloudwatch_metric_alarm" "server_errors" {
  alarm_name          = "${local.name}-server-errors"
  alarm_description   = "Callers are getting 5xx responses. ${local.runbook}#server-errors"
  namespace           = "AWS/ApiGateway"
  metric_name         = "5xx"
  dimensions          = { ApiId = aws_apigatewayv2_api.main.id }
  statistic           = "Sum"
  period              = 300
  evaluation_periods  = 1
  comparison_operator = "GreaterThanThreshold"
  threshold           = 0
  treat_missing_data  = "notBreaching"
  alarm_actions       = [aws_sns_topic.alerts.arn]
  ok_actions          = [aws_sns_topic.alerts.arn]
}

# Covers failures that callers never see, such as events that cannot be queued.
resource "aws_cloudwatch_log_metric_filter" "errors" {
  name           = "${local.name}-errors"
  log_group_name = aws_cloudwatch_log_group.app.name
  pattern        = "{ $.level = \"ERROR\" }"

  metric_transformation {
    namespace = local.name
    name      = "LoggedErrors"
    value     = "1"
  }
}

resource "aws_cloudwatch_metric_alarm" "logged_errors" {
  alarm_name          = "${local.name}-logged-errors"
  alarm_description   = "The service logged errors. ${local.runbook}#logged-errors"
  namespace           = local.name
  metric_name         = "LoggedErrors"
  statistic           = "Sum"
  period              = 300
  evaluation_periods  = 1
  comparison_operator = "GreaterThanThreshold"
  threshold           = 0
  treat_missing_data  = "notBreaching"
  alarm_actions       = [aws_sns_topic.alerts.arn]
  ok_actions          = [aws_sns_topic.alerts.arn]

  depends_on = [aws_cloudwatch_log_metric_filter.errors]
}

resource "aws_cloudwatch_metric_alarm" "dead_events" {
  alarm_name          = "${local.name}-dead-events"
  alarm_description   = "Events failed five times and need a person. ${local.runbook}#dead-events"
  namespace           = "AWS/SQS"
  metric_name         = "ApproximateNumberOfMessagesVisible"
  dimensions          = { QueueName = aws_sqs_queue.dead.name }
  statistic           = "Maximum"
  period              = 300
  evaluation_periods  = 1
  comparison_operator = "GreaterThanThreshold"
  threshold           = 0
  treat_missing_data  = "notBreaching"
  alarm_actions       = [aws_sns_topic.alerts.arn]
  ok_actions          = [aws_sns_topic.alerts.arn]
}

# Razorpay turns a webhook off after 24 hours of refusals. Strangers can cause
# this alarm too, by posting to the address.
resource "aws_cloudwatch_log_metric_filter" "refused_webhooks" {
  name           = "${local.name}-refused-webhooks"
  log_group_name = aws_cloudwatch_log_group.app.name
  pattern        = "{ $.msg = \"request\" && $.path = \"/webhooks/razorpay\" && $.status = 401 }"

  metric_transformation {
    namespace = local.name
    name      = "RefusedWebhooks"
    value     = "1"
  }
}

resource "aws_cloudwatch_metric_alarm" "refused_webhooks" {
  alarm_name          = "${local.name}-refused-webhooks"
  alarm_description   = "A webhook had a wrong signature. ${local.runbook}#refused-webhooks"
  namespace           = local.name
  metric_name         = "RefusedWebhooks"
  statistic           = "Sum"
  period              = 300
  evaluation_periods  = 1
  comparison_operator = "GreaterThanThreshold"
  threshold           = 0
  treat_missing_data  = "notBreaching"
  alarm_actions       = [aws_sns_topic.alerts.arn]
  ok_actions          = [aws_sns_topic.alerts.arn]

  depends_on = [aws_cloudwatch_log_metric_filter.refused_webhooks]
}

# Retries end after about 43 minutes, so an hour means that work has stopped or
# that Zoho is limiting us.
resource "aws_cloudwatch_metric_alarm" "old_events" {
  alarm_name          = "${local.name}-old-events"
  alarm_description   = "An event has waited for more than an hour. ${local.runbook}#old-events"
  namespace           = "AWS/SQS"
  metric_name         = "ApproximateAgeOfOldestMessage"
  dimensions          = { QueueName = aws_sqs_queue.events.name }
  statistic           = "Maximum"
  period              = 300
  evaluation_periods  = 1
  comparison_operator = "GreaterThanThreshold"
  threshold           = 3600
  treat_missing_data  = "notBreaching"
  alarm_actions       = [aws_sns_topic.alerts.arn]
  ok_actions          = [aws_sns_topic.alerts.arn]
}

resource "aws_budgets_budget" "monthly" {
  name         = "${local.name}-monthly"
  budget_type  = "COST"
  limit_amount = var.monthly_budget_usd
  limit_unit   = "USD"
  time_unit    = "MONTHLY"

  dynamic "notification" {
    for_each = { ACTUAL = 50, FORECASTED = 100 }
    content {
      comparison_operator        = "GREATER_THAN"
      notification_type          = notification.key
      threshold                  = notification.value
      threshold_type             = "PERCENTAGE"
      subscriber_email_addresses = [var.alert_email]
    }
  }
}
