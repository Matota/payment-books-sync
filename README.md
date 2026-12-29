# Payment-to-books sync

Records Razorpay payments and refunds in Zoho Books without double entries, and lists what does not match.

An online brand collects through Razorpay and keeps its accounts in Zoho Books. Finance matches the two by hand and finds mistakes at month end. This service does the matching as payments happen, and shows people only the exceptions.

**Status:** it receives Razorpay events, stores each one once and queues it. It does not write to Zoho Books yet.

- [Design](docs/design.md): how it will work, and why
- [Deploy](docs/deploy.md): first-time AWS setup, releases, rollback and cost

## Run it

Needs Docker and Go 1.27. No AWS or Razorpay account.

```bash
make run     # the service, Postgres and a stand-in for SQS
make send    # in a second terminal: post a signed, made-up payment event
make test
make check   # formatting and vet; needs Terraform
```

Things to try:

```bash
make send ARGS="-repeat 10"        # ten deliveries, one stored event
make send ARGS="-secret wrong"     # refused with 401
docker compose stop queue          # events are still accepted, and wait
docker compose start queue         # they are sent within seconds
docker compose exec postgres psql -U app -c "SELECT event_id, event_type, queued_at FROM webhook_events"
```

http://localhost:9325 shows the queue.

### Real test payments

1. In the Razorpay dashboard, switch to Test Mode and add a webhook for `payment.captured` and `refund.processed`, with a secret you make up.
2. Start the service with that secret: `RAZORPAY_WEBHOOK_SECRETS=your-secret make run`.
3. Razorpay needs a public address. Its docs suggest [zrok](https://razorpay.com/docs/webhooks/validate-test) and block several other tunnels, including ngrok. Point the tunnel at port 8080, and set the webhook URL to the tunnel address followed by `/webhooks/razorpay`.

## Settings

| Variable | Meaning |
|---|---|
| `DATABASE_URL` | Postgres address |
| `QUEUE_URL` | SQS queue address |
| `RAZORPAY_WEBHOOK_SECRETS` | Webhook secret. While changing it, list the new and old ones, separated by a comma |
| `PORT` | 8080 unless set |

To change the webhook secret, add the new one here first, then in Razorpay. Remove the old one after 24 hours, because Razorpay signs retries of earlier events with it.

## Layout

```
cmd/server/         starts and stops the service
cmd/sendevent/      posts a signed test event
internal/httpapi/   routes, webhook receiver and request logs
internal/razorpay/  signature check and event format
internal/store/     Postgres, with its migrations
internal/outbox/    moves stored events to the queue
internal/queue/     SQS
infra/              AWS setup in Terraform
.github/workflows/  tests on every pull request, deploy from main
```
