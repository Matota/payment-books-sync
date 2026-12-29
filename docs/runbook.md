# Runbook

What to do when an alarm goes off. Written for somebody who has not seen the code.

**First, two things that are always true.** Razorpay keeps retrying for 24 hours, and a payment cannot be recorded twice. So there is time to think, and trying again is safe.

**Where to look**

| Question | Where |
|---|---|
| What is not in Zoho Books? | The review page, at the `api_url` output of Terraform |
| What happened to one payment? | `aws logs tail /payment-books-sync/service --since 1d --filter-pattern '"pay_EXAMPLE"'` |
| What went wrong lately? | `aws logs tail /payment-books-sync/service --since 1h --filter-pattern '{ $.level = "ERROR" }'` |
| Which version is live? | `curl API_URL/healthz` |

## Server errors

Razorpay or a person got a 5xx reply.

1. Did it start with a release? Compare the live version with the last merge. If so, [roll back](#roll-back) first and look for the cause later.
2. Do the logs mention the database? Check it: `aws rds describe-db-instances --db-instance-identifier payment-books-sync --query 'DBInstances[0].DBInstanceStatus'`. If it says `stopped`, start it with `aws rds start-db-instance`.
3. Is no task running? `aws ecs describe-services --cluster payment-books-sync --services payment-books-sync --query 'services[0].events[:5]'` says why.

A few errors during a release are normal. Razorpay sends those events again.

## Logged errors

Find the message in the logs.

| Message | Meaning | Do this |
|---|---|---|
| `event not handled` | Zoho or Razorpay did not answer, or refused our credentials. The `error` field says which | Nothing if it stops within 40 minutes. For a 401 or `invalid_client`, [replace the credentials](#replace-credentials) |
| `webhooks were missing, added by the nightly comparison` | Payments had no webhook. They are being recorded now | Open the webhook in the Razorpay dashboard. Is it on, and is its address right? |
| `nightly comparison failed, will retry` | Razorpay's list could not be read | Same as `event not handled` |
| `worker cannot continue, will retry` | The queue or database does not answer | See [server errors](#server-errors), step 2 |
| `settings are incomplete` | A new version needs a setting that is not there | [Roll back](#roll-back), add the setting, release again |

## Dead events

An event failed five times. It is on the review page under "Still trying", with its last problem.

1. Fix the cause. It is nearly always credentials, or a long outage.
2. Put all of them back in the queue:

   ```bash
   aws sqs start-message-move-task --source-arn "$(aws sqs get-queue-attributes \
     --queue-url "$(aws sqs get-queue-url --queue-name payment-books-sync-events-dead --query QueueUrl --output text)" \
     --attribute-names QueueArn --query Attributes.QueueArn --output text)"
   ```

3. Watch "Still trying" empty. This takes about two seconds for each call to Zoho.

AWS deletes these messages after 14 days, but the events stay in the database. After that, use "Try again now" on the page.

## Refused webhooks

A webhook had no valid signature. Either the secret is wrong, or a stranger posted to the address.

1. Open the webhook in the Razorpay dashboard. If its deliveries succeed, it was a stranger. Nothing happened, so stop here.
2. If they fail, the secret differs. Save the right one, as in [step 4 of the setup](deploy.md#first-time-setup), and restart:
   `aws ecs update-service --cluster payment-books-sync --service payment-books-sync --force-new-deployment`
3. Razorpay turns the webhook off after 24 hours of failures. Turn it on again if needed. The nightly comparison adds what was lost in the last seven days.

## Old events

An event has waited for more than an hour.

- **The logs say `Zoho is limiting calls`.** The daily limit is used up, and work continues by itself when Zoho allows it. If it happens often, the customer needs a larger Zoho plan.
- **The logs say nothing.** The workers have stopped. Restart the service, as in step 2 above.

## Replace credentials

Create the new credential first, then save the whole `credentials.json` again as in [step 5 of the setup](deploy.md#first-time-setup), and restart the service. Delete the old credential when an event has been recorded. Then deal with the [dead events](#dead-events).

If a secret has leaked, delete the old one at once instead. Events wait in the meantime.

## Roll back

```bash
aws ecs list-task-definitions --family-prefix payment-books-sync --sort DESC
aws ecs update-service --cluster payment-books-sync --service payment-books-sync \
  --task-definition payment-books-sync:REVISION
aws ecs wait services-stable --cluster payment-books-sync --services payment-books-sync
```

Then revert the commit on `main`, or the next merge brings the problem back.

The database keeps the newer tables. So a migration may add things, but must not remove or rename what the previous version uses. Do that one release later.

### Practise it

Do this before merging a migration. It runs the old version against the new tables on your machine.

```bash
git worktree add /tmp/old OLD_COMMIT
docker build --build-arg VERSION=old -t pbs-old /tmp/old
make run                                          # the new version; leave it running
make send ARGS="-rupees 450"                      # in a second terminal: leave some work behind

docker tag payment-books-sync-app pbs-new
docker tag pbs-old payment-books-sync-app
docker compose up -d --no-build app               # roll back
curl localhost:8080/healthz                       # shows "old"
make send
make review

docker tag pbs-new payment-books-sync-app
docker compose up -d --no-build app               # and forward again
git worktree remove /tmp/old
```

Every payment you sent must be recorded or in review.

### Practice log

| Date | From, to | Where | Result |
|---|---|---|---|
| 29 December 2026 | Week 6 to week 5, and back | One machine, with stand-ins | No payment lost or doubled. Found two things, below |

1. **Payments sent right after the restart waited two minutes.** The stopping service cut off its request to the queue, and the queue still gave that request a message. Fixed: the service now lets the request finish, which takes up to five seconds. A test covers it.
2. **The week 5 version does not know "done by hand".** Its `make review` still lists those items, and its `make replay` would try them again. After such a rollback, do not replay an item that is marked `by_hand`. A refund of such a payment waits until the newer version is back.

Not practised yet: a rollback on AWS.
