resource "aws_sqs_queue" "events" {
  name                      = "${local.name}-events"
  message_retention_seconds = 14 * 24 * 3600

  redrive_policy = jsonencode({
    deadLetterTargetArn = aws_sqs_queue.dead.arn
    maxReceiveCount     = 5
  })
}

# Events that failed five times wait here for a person.
resource "aws_sqs_queue" "dead" {
  name                      = "${local.name}-events-dead"
  message_retention_seconds = 14 * 24 * 3600
}

data "aws_iam_policy_document" "task" {
  statement {
    actions = [
      "sqs:SendMessage",
      "sqs:ReceiveMessage",
      "sqs:DeleteMessage",
      "sqs:ChangeMessageVisibility",
    ]
    resources = [aws_sqs_queue.events.arn]
  }
}

resource "aws_iam_role_policy" "task" {
  name   = "queue"
  role   = aws_iam_role.task.id
  policy = data.aws_iam_policy_document.task.json
}
