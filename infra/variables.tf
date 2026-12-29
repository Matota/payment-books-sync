variable "region" {
  type        = string
  default     = "ap-south-1"
  description = "Mumbai, so that customer payment data stays in India."
}

variable "alert_email" {
  type        = string
  description = "Receives cost and error alerts. AWS sends a confirmation link first."
}

variable "review_finance" {
  type        = list(string)
  default     = []
  description = "Google addresses that may decide on the review page."
}

variable "review_viewers" {
  type        = list(string)
  default     = []
  description = "Google addresses that may only look at the review page."
}

variable "monthly_budget_usd" {
  type    = number
  default = 40
}

variable "github_owner" {
  type    = string
  default = "Matota"
}

variable "github_owner_id" {
  type    = number
  default = 18066606
}

variable "github_repo_id" {
  type        = number
  default     = 1515329882
  description = "From: gh api repos/Matota/payment-books-sync --jq .id"
}
