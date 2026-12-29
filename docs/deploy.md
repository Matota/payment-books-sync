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

5. Open the email from AWS and confirm the alert subscription.
6. In GitHub, under Settings, Secrets and variables, Actions, Variables, add `AWS_ROLE_ARN` and `API_URL` from the Terraform output.
7. Merge to `main`, or re-run the last `ci` run on `main`.

The service cannot start until step 7, because there is no image before the first release.

8. In Razorpay, set the webhook URL to the `api_url` output followed by `/webhooks/razorpay`.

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
| Two secrets | 0.80 |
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
