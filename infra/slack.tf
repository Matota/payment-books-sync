# Sends the alarms to a Slack channel, if one is set. Somebody must first connect
# the Slack workspace in the AWS console. See docs/deploy.md.
locals {
  slack = var.slack_team_id != "" && var.slack_channel_id != "" ? 1 : 0
}

data "aws_iam_policy_document" "assume_chatbot" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["chatbot.amazonaws.com"]
    }
  }
}

# Has no permissions, because the channel only shows alarms.
resource "aws_iam_role" "slack" {
  count              = local.slack
  name               = "${local.name}-slack"
  assume_role_policy = data.aws_iam_policy_document.assume_chatbot.json
}

resource "aws_chatbot_slack_channel_configuration" "alerts" {
  count              = local.slack
  region             = "ap-southeast-1" # the nearest with this API; it reads topics from any region
  configuration_name = "${local.name}-alerts"
  iam_role_arn       = aws_iam_role.slack[0].arn
  slack_team_id      = var.slack_team_id
  slack_channel_id   = var.slack_channel_id
  sns_topic_arns     = [aws_sns_topic.alerts.arn]

  # Without this, the limit on what people can do from Slack is full access.
  guardrail_policy_arns = ["arn:aws:iam::aws:policy/AWSDenyAll"]
}
