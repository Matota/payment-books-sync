# Design: payment-to-books sync

Status: draft for review, 29 December 2026. Steps 1 and 2 below are built.

## Problem

Finance staff at an online brand match Razorpay payments and refunds to Zoho Books invoices by hand. Mistakes surface at month end, when they are hard to trace.

**Goal.** Every captured payment and processed refund is either in Zoho Books once, or in a review list with a reason.

**Not in the first version.** Creating invoices, other gateways or accounting tools, settlement fee matching, and moving money.

**To confirm in the interviews.** Hours spent today, the most common cause of a mismatch, and whether the Razorpay order receipt holds the invoice number. The matching rule below depends on that last answer.

## How it works

```mermaid
flowchart LR
    R[Razorpay] -- signed webhook --> A[API Gateway] --> W[Receiver]
    W -- store once --> D[(Postgres)]
    D --> S[Dispatcher and sweeper] --> Q[SQS]
    Q --> K[Worker] -- 30 calls a minute --> Z[Zoho Books]
    Q -- after 5 attempts --> L[Dead-letter queue] --> N[Slack alert]
    K --> D
    J[Nightly comparison] --> D
    F[Finance staff] --> P[Review page] --> D
```

1. **Receive.** Check the signature against the raw body, store the event under its Razorpay event ID, and reply. A repeated ID is acknowledged and ignored.
2. **Queue.** Send the event ID to SQS as soon as it is stored. Every five seconds, a sweep sends any that were stored but never queued, so a crash or a queue outage loses nothing. Customer details stay in the database.
3. **Match.** Look up the order in Razorpay, because the event has only its ID, and find the invoice whose number is in the order receipt. No match, or a different amount, goes to the review list.
4. **Write.** Create the payment in Zoho Books, keyed by the Razorpay payment ID.
5. **Compare.** Each night, list what is in one system and not the other. This also catches events that never arrived.

## Limits that shape the design

| Limit | What we do |
|---|---|
| Razorpay [waits 5 seconds](https://razorpay.com/docs/webhooks/best-practices) for a reply | Store and reply. Never call Zoho in the request |
| Events can repeat and arrive out of order | Unique event ID. A refund that arrives before its payment waits and retries |
| After 24 hours of failures the webhook is disabled | Alert on the first failed delivery. The nightly job fills the gap |
| Zoho Books allows [30 calls a minute, and 1,000 a day on the free plan](https://www.zoho.com/books/api/v3/) | One shared rate limiter. At two calls a payment, the free plan covers about 500 payments a day |

## Not posting twice

The network can fail after Zoho saves a payment and before we hear back, so a retry must be safe. Remembering in our own database is not enough, because we would not know the first call worked.

Zoho Books can [update or create a payment by a unique custom field](https://www.zoho.com/books/api/v3/customer-payments/). We store the Razorpay payment ID in that field and send the same request on every retry, so a repeat updates the same entry and does not add a second one. This also covers a gap in step 1: the signature covers the body but not the event ID, so someone who copied a signed event could resend it under a new ID. The test for this is 500 events with 100 repeats and no double entries.

## Choices

| Choice | Instead of | Why | What it costs us |
|---|---|---|---|
| Go | Python | Used for APIs before, one small binary, simple workers | Project 2 will need its own base |
| SQS | Kafka | One consumer and low volume | No replay from the queue; we replay from Postgres |
| Fargate | Lambda | Steady database connections, same container locally | Pays while idle |
| API Gateway to the task | Load balancer | HTTPS without a domain, and about $25 a month less | A deploy can cause a few failed requests, which Razorpay retries |
| Public subnet, closed firewall | NAT gateway | Avoids a fixed hourly charge | The firewall rule is the only barrier, so it is in code and reviewed |
| At-least-once, safe to repeat | Exactly once | Two companies' APIs cannot share a transaction | Every write needs a key |

## Security

- Razorpay and Zoho secrets live in Secrets Manager, never in code or logs.
- Request logs leave out bodies, headers and query strings, because webhooks carry customer details.
- GitHub signs in to AWS with a short-lived token that works only from `main`.
- The review page will use Google sign-in. Viewers can read, and finance staff can replay.

## When it breaks

| Failure | Effect | How we find out |
|---|---|---|
| Zoho is down or credentials expire | Events wait in the queue, then go to the dead-letter queue | Slack alert; Replay after the fix |
| Database is down | Receiver returns an error and Razorpay retries for 24 hours | 5xx alarm |
| A release is broken | ECS keeps the old version | The pipeline fails |
| An event never arrives | Payment missing in Zoho Books | Nightly comparison |

## Build order

Week 3: this document, health check, pipeline, AWS setup. Week 4: signed webhooks, database, queue. Week 5: Zoho writes, rate limiter, dead-letter queue. Week 6: sign-in, alerts, runbook, rollback drill.

## Open questions

- How should a refund on a fully applied payment be recorded? Zoho documents refunds for excess payments, so this may need a credit note. To test in week 5.
- Is one free Zoho Books organisation enough to test with, given the daily limit?
