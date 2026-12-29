# Payment-to-books sync

Records Razorpay payments and refunds in Zoho Books without double entries, and lists what does not match.

An online brand collects through Razorpay and keeps its accounts in Zoho Books. Finance matches the two by hand and finds mistakes at month end. This service does the matching as payments happen, and shows people only the exceptions.

![The review page, with one payment that does not match its invoice](docs/review-page.png)

**Status:** it works from end to end against stand-ins for Zoho Books, Razorpay and Google sign-in. It has not run against the real ones, or on AWS, yet.

- [Design](docs/design.md): how it will work, and why
- [System design](docs/system-design.md): the whole system in detail, with diagrams
- [Runbook](docs/runbook.md): what to do when an alarm goes off
- [Demo](docs/demo.md): five minutes, on your own machine
- [Deploy](docs/deploy.md): first-time AWS setup, releases, rollback and cost

## Run it

Needs Docker and Go 1.27. No AWS, Razorpay, Zoho or Google account.

```bash
make run     # the service, Postgres, and stand-ins for SQS, Zoho Books, Razorpay and Google
make send    # in a second terminal: post a signed, made-up payment event
make test
make check   # formatting and vet; needs Terraform
```

Things to try:

```bash
make send ARGS="-repeat 10"        # ten deliveries, one payment in the books
make send ARGS="-rupees 450"       # wrong amount, so it goes to review
make send ARGS="-invoice 7 -payment pay_A"
make send ARGS="-invoice 7 -payment pay_A -refund -rupees 100"
make review                        # what is not in the books, and why
make replay ID=pay_XXXX            # try one again
make send ARGS="-secret wrong"     # refused with 401
docker compose stop queue          # events are still accepted, and wait
docker compose start queue         # they are sent within seconds
docker compose exec postgres psql -U app -c "SELECT event_id, event_type, queued_at FROM webhook_events"
```

http://localhost:8080 is the review page. Sign in as `finance@example.com` to decide, or as `viewer@example.com` to look.

http://localhost:9000 shows what was recorded, and http://localhost:9325 shows the queue. Each made-up invoice is for 500 rupees.

### Real test payments

1. In the Razorpay dashboard, switch to Test Mode and add a webhook for `payment.captured` and `refund.processed`, with a secret you make up.
2. Start the service with that secret: `RAZORPAY_WEBHOOK_SECRETS=your-secret make run`.
3. Razorpay needs a public address. Its docs suggest [zrok](https://razorpay.com/docs/webhooks/validate-test) and block several other tunnels, including ngrok. Point the tunnel at port 8080, and set the webhook URL to the tunnel address followed by `/webhooks/razorpay`.

The payments then go to review, because the stand-ins do not know them. To use the real services, also set the Razorpay and Zoho variables below, with `RAZORPAY_API_URL=https://api.razorpay.com`, `ZOHO_API_URL=https://www.zohoapis.in` and `ZOHO_ACCOUNTS_URL=https://accounts.zoho.in`.

## Settings

| Variable | Meaning |
|---|---|
| `DATABASE_URL` | Postgres address |
| `QUEUE_URL` | SQS queue address |
| `RAZORPAY_WEBHOOK_SECRETS` | Webhook secret. While changing it, list the new and old ones, separated by a comma |
| `RAZORPAY_KEY_ID`, `RAZORPAY_KEY_SECRET` | Razorpay API key |
| `ZOHO_CLIENT_ID`, `ZOHO_CLIENT_SECRET`, `ZOHO_REFRESH_TOKEN` | Zoho sign-in. See [Deploy](docs/deploy.md#razorpay-and-zoho-credentials) |
| `ZOHO_ORGANIZATION_ID`, `ZOHO_ACCOUNT_ID` | Which books, and which account in them |
| `ZOHO_PAYMENT_ID_FIELD` | `cf_razorpay_payment_id` unless set |
| `ZOHO_CALLS_PER_MINUTE` | 28 unless set. Zoho allows 30 |
| `ZOHO_API_URL`, `ZOHO_ACCOUNTS_URL`, `RAZORPAY_API_URL` | The real services in India unless set |
| `PUBLIC_URL` | Where people open the review page |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | Google sign-in. See [Deploy](docs/deploy.md#google-sign-in) |
| `SESSION_KEY` | At least 32 random characters. Changing it signs everybody out |
| `REVIEW_FINANCE`, `REVIEW_VIEWERS` | Google addresses, separated by commas. Finance staff can decide, viewers can look |
| `GOOGLE_ISSUER` | Google unless set |
| `PORT` | 8080 unless set |

To change the webhook secret, add the new one here first, then in Razorpay. Remove the old one after 24 hours, because Razorpay signs retries of earlier events with it.

## Layout

```
cmd/server/          starts and stops the service
cmd/sendevent/       posts a signed test event
cmd/fakeapis/        stand-in for Zoho Books, Razorpay and Google sign-in
internal/httpapi/    routes, webhook receiver and request logs
internal/razorpay/   signature check, event format, order lookup and lists
internal/worker/     matches payments, writes them, retries
internal/zoho/       Zoho Books client
internal/compare/    nightly search for events that never arrived
internal/reviewpage/ the page for finance staff
internal/signin/     Google sign-in, sessions and roles
internal/store/      Postgres, with its migrations
internal/outbox/     moves stored events to the queue
internal/queue/      SQS
infra/               AWS setup in Terraform
.github/workflows/   tests on every pull request, deploy from main
```
