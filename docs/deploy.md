# Deploy

A merge to `main` ships a new image. Infrastructure changes are applied by hand with Terraform.

## First-time setup

You need an AWS account, the AWS CLI signed in to it, and Terraform 1.17 or later.

1. Create a private bucket for Terraform state. Bucket names are global, so pick your own.

   ```bash
   aws s3api create-bucket --bucket YOUR-BUCKET --region ap-south-1 \
     --create-bucket-configuration LocationConstraint=ap-south-1
   aws s3api put-bucket-versioning --bucket YOUR-BUCKET \
     --versioning-configuration Status=Enabled
   ```

2. Fill in the two settings files. Git ignores both.

   ```bash
   cd infra
   cp backend.hcl.example backend.hcl
   cp terraform.tfvars.example terraform.tfvars
   ```

3. Create everything.

   ```bash
   terraform init -backend-config=backend.hcl
   terraform apply
   ```

   If your account already has a GitHub sign-in provider, import it first:
   `terraform import aws_iam_openid_connect_provider.github arn:aws:iam::ACCOUNT_ID:oidc-provider/token.actions.githubusercontent.com`

4. Save the Razorpay webhook secret. Make up a long random value, and use the same one in the Razorpay dashboard.

   ```bash
   aws secretsmanager put-secret-value --region ap-south-1 \
     --secret-id payment-books-sync/razorpay-webhook-secrets --secret-string 'YOUR-SECRET'
   ```

5. Save the Razorpay, Zoho and Google credentials. The next two sections say where to find them. Keep the file out of the repository, and delete it afterwards.

   ```bash
   aws secretsmanager put-secret-value --region ap-south-1 \
     --secret-id payment-books-sync/api-credentials --secret-string file:///path/to/credentials.json
   ```

6. Open the email from AWS and confirm the alert subscription.
7. In GitHub, under Settings, Secrets and variables, Actions, Variables, add `AWS_ROLE_ARN` and `API_URL` from the Terraform output.
8. Merge to `main`, or re-run the last `ci` run on `main`.

The service cannot start until step 8, because there is no image before the first release.

9. In Razorpay, set the webhook URL to the `api_url` output followed by `/webhooks/razorpay`.

## Razorpay and Zoho credentials

`credentials.json` needs all of these, and the three in [Google sign-in](#google-sign-in):

| Key | Where it comes from |
|---|---|
| `RAZORPAY_KEY_ID`, `RAZORPAY_KEY_SECRET` | Razorpay dashboard, API keys |
| `ZOHO_CLIENT_ID`, `ZOHO_CLIENT_SECRET` | A Self Client in the [Zoho API console](https://api-console.zoho.in) |
| `ZOHO_REFRESH_TOKEN` | See below |
| `ZOHO_ORGANIZATION_ID` | Zoho Books, organisation profile |
| `ZOHO_ACCOUNT_ID` | ID of the Zoho Books account that Razorpay money goes in and out of |

In Zoho Books, add a text custom field to payments received, named "Razorpay payment ID", that does not allow duplicate values. The service relies on it to avoid double entries. Its API name should be `cf_razorpay_payment_id`; if not, set `ZOHO_PAYMENT_ID_FIELD`.

For the refresh token, generate a code for the Self Client with the scopes `ZohoBooks.invoices.READ,ZohoBooks.customerpayments.READ,ZohoBooks.customerpayments.CREATE,ZohoBooks.customerpayments.UPDATE`. Exchange it before it expires, and keep the `refresh_token` from the reply:

```bash
curl https://accounts.zoho.in/oauth/v2/token -d grant_type=authorization_code \
  -d client_id=YOUR-ID -d client_secret=YOUR-SECRET -d code=YOUR-CODE
```

These addresses are for Zoho accounts in India.

## Google sign-in

In the [Google Cloud console](https://console.cloud.google.com/auth/clients), create an OAuth client of type "Web application". Its authorised redirect URI is the `api_url` output followed by `/signin/callback`. Then add these to `credentials.json`:

| Key | Where it comes from |
|---|---|
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | The OAuth client |
| `SESSION_KEY` | Made up: `openssl rand -base64 48` |

List who may open the page in `terraform.tfvars`, under `review_finance` and `review_viewers`. A change takes effect after `terraform apply` and the next release. Then the person's open session stops working too.

## Alarms in Slack

Alarms go to `alert_email`. To get them in Slack too:

1. In the AWS console, open [Amazon Q Developer in chat applications](https://console.aws.amazon.com/chatbot/), choose Slack, and allow it to use your workspace. Terraform cannot do this step.
2. Put `slack_team_id` and `slack_channel_id` in `terraform.tfvars`, and run `terraform apply`. The console shows the first. In Slack, the channel's details show the second.
3. For a private channel, type `/invite @Amazon Q` in it.
4. Send a test alarm, and check that it arrives in both places:

   ```bash
   aws cloudwatch set-alarm-state --region ap-south-1 --alarm-name payment-books-sync-dead-events \
     --state-value ALARM --state-reason "Test"
   ```

What to do when a real one arrives is in the [runbook](runbook.md).

## See and replay what is in review

Open the `api_url` output in a browser. If Google sign-in is not working, run the service once with `-review`, or with `-replay` and an ID. The answer appears in the logs.

```bash
aws ecs run-task --cluster payment-books-sync --launch-type FARGATE --task-definition payment-books-sync \
  --network-configuration "$(aws ecs describe-services --cluster payment-books-sync --services payment-books-sync \
      --query 'services[0].networkConfiguration' --output json)" \
  --overrides '{"containerOverrides":[{"name":"app","command":["-replay","pay_EXAMPLE"]}]}'
```

## Change the infrastructure

Run `terraform apply` before merging code that needs the change. New settings and secrets reach the service at the next release, so re-run the last `ci` run on `main` if nothing else is being merged.

## Check a release

The pipeline waits for the new version and fails if it does not answer. To check by hand:

```bash
curl "$(terraform -chdir=infra output -raw api_url)/healthz"
```

`version` is the git commit that is live.

## Roll back

ECS goes back by itself if a new version cannot pass its health check. To go back by hand, revert the commit on `main`. When that is too slow, point the service at an earlier revision:

```bash
aws ecs list-task-definitions --family-prefix payment-books-sync --sort DESC
aws ecs update-service --cluster payment-books-sync --service payment-books-sync \
  --task-definition payment-books-sync:REVISION
```

The database stays as it is, so the older version must work with the newer tables. The [runbook](runbook.md#roll-back) says how to check that.

## Logs

```bash
aws logs tail /payment-books-sync/service --follow
```

## Cost

About $29 a month in Mumbai before tax, for 730 hours at [AWS list prices](https://aws.amazon.com/pricing/) on 28 December 2026.

| Item | USD a month |
|---|---|
| Fargate, 0.25 vCPU and 0.5 GB, ARM | 5.30 |
| One public IPv4 address | 3.65 |
| Postgres, db.t4g.micro | 15.33 |
| Database storage, 20 GB | 2.62 |
| Three secrets | 1.20 |
| Service discovery, DNS zone, logs, alarms | About 1 |
| SQS | Free at this volume |
| API Gateway, per million requests | 1.05 |

You get an email at half of the $40 budget, and when AWS forecasts that you will pass it. A budget warns you but does not stop spending.

To pay less between sessions, stop the task and the database. AWS starts a stopped database again after seven days.

```bash
aws ecs update-service --cluster payment-books-sync --service payment-books-sync --desired-count 0
aws rds stop-db-instance --db-instance-identifier payment-books-sync
```

Start the database first when you come back, with `aws rds start-db-instance`, and then set the count to 1.

To remove everything, delete the images in ECR and run `terraform destroy`. AWS keeps a final database snapshot, which you can delete by hand.
