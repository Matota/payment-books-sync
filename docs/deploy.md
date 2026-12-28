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

4. Open the email from AWS and confirm the alert subscription.
5. In GitHub, under Settings, Secrets and variables, Actions, Variables, add `AWS_ROLE_ARN` and `API_URL` from the Terraform output.
6. Merge to `main`, or re-run the last `ci` run on `main`.

The service cannot start until step 6, because there is no image before the first release.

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

About $10 a month in Mumbai before tax, for 730 hours at [AWS list prices](https://aws.amazon.com/pricing/) on 28 December 2026.

| Item | USD a month |
|---|---|
| Fargate, 0.25 vCPU and 0.5 GB, ARM | 5.30 |
| One public IPv4 address | 3.65 |
| Service discovery, DNS zone, logs, alarm | About 1 |
| API Gateway, per million requests | 1.05 |

The database in week 4 adds about $18. You get an email at half of the $30 budget, and when AWS forecasts that you will pass it. A budget warns you but does not stop spending.

To stop paying for the task between sessions, set the count to 0, and back to 1 later:

```bash
aws ecs update-service --cluster payment-books-sync --service payment-books-sync --desired-count 0
```

To remove everything, delete the images in ECR and run `terraform destroy`.
