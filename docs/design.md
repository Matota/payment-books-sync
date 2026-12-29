# Design: payment-to-books sync

The full picture, with diagrams, is in the [system design](system-design.md).

Status: draft for review, 29 December 2026. Everything below is built, except the Slack alert, and tested against stand-ins for Zoho Books, Razorpay and Google.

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
5. **Compare.** Each night, ask Razorpay for the payments and refunds of the last week, and process any whose event never arrived. It does not yet look for entries that finance changed or deleted in Zoho Books.

## Limits that shape the design

| Limit | What we do |
|---|---|
| Razorpay [waits 5 seconds](https://razorpay.com/docs/webhooks/best-practices) for a reply | Store and reply. Never call Zoho in the request |
| Events can repeat and arrive out of order | Unique event ID. A refund that arrives before its payment waits and retries |
| After 24 hours of failures the webhook is disabled | Alert on the first failed delivery. The nightly job fills the gap |
| Zoho Books allows [30 calls a minute, and 1,000 a day on the free plan](https://www.zoho.com/books/api/v3/) | One rate limiter in Postgres, shared by all copies of the service, set to 28 a minute. If Zoho still refuses, all calls stop for a minute, then for twice as long each time, up to an hour. Waiting for the limit does not use up an event's attempts. At two calls a payment, the free plan covers about 500 payments a day |

## Not posting twice

The network can fail after Zoho saves a payment and before we hear back, so a retry must be safe. Four things make it so:

1. **A unique key in Zoho.** Zoho Books can [update or create a payment by a unique custom field](https://www.zoho.com/books/api/v3/customer-payments/). We store the Razorpay payment ID there, so a repeat updates the same entry.
2. **The decision is saved before the write.** After a lost reply the invoice is already paid, so matching again would find nothing left to pay and send a good payment to review. A retry skips matching and sends the same request.
3. **A finished payment is never written again.** Finance may have edited it since, and an update would undo that.
4. **One worker at a time per payment**, using a Postgres lock. Refunds need this, because Zoho has no unique key for them: we look for the refund ID first, then write.

Both keys come from the signed body. This closes a gap in step 1: the signature does not cover the event ID, so someone who copied a signed event could resend it under a new ID. We accept that such a copy is stored and queued, because it cannot reach the books twice.

The test sends 500 events, 100 of them repeats and half of those under a new event ID. Meanwhile about one write in five loses its reply, other calls fail, and the service restarts. All 400 payments end up in the books once.

**What is left.** If a refund request is still in progress at Zoho when the retry looks for it, it could be written twice. The first retry waits 30 seconds, which makes that unlikely. Nothing detects it afterwards.

## Refunds

Zoho Books only refunds money that is [not applied to an invoice](https://www.zoho.com/us/books/kb/payments/invoice-refund.html), and we apply every payment in full. So a refund goes to review first. Finance either clears the applied amount and replays it, or issues a credit note and marks the refund as done by hand. We do not choose for them, because the choice affects tax.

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
- The review page uses Google sign-in and a fixed list of people. Viewers can look, and finance staff can decide. Every decision is kept with a name and a time.

## When it breaks

| Failure | Effect | How we find out |
|---|---|---|
| Zoho is down or credentials expire | Five attempts over about 40 minutes, then the dead-letter queue | Alert on the first error and on the dead-letter queue. Replay after the fix |
| Database is down | Receiver returns an error and Razorpay retries for 24 hours | 5xx alarm |
| A release is broken | ECS keeps the old version | The pipeline fails |
| An event never arrives | Payment missing in Zoho Books | Nightly comparison |

## Build order

Week 3: this document, health check, pipeline, AWS setup. Week 4: signed webhooks, database, queue. Week 5: Zoho writes, rate limiter, dead-letter queue. Week 6: sign-in, alerts, runbook, rollback drill.

## Open questions

- Does a real Zoho Books account behave like our stand-in? Check these first: the update by custom field, repeating it for an invoice that is already paid, and the refund fields.
- Would finance want refunds recorded as credit notes automatically?
- Is one free Zoho Books organisation enough to test with, given the daily limit?
