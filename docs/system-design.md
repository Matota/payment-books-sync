# System design: payment-to-books sync

How the whole system fits together, as built by 29 December 2026. The [design](design.md) is the short version: the problem, the main choices and why. This document adds the detail an engineer needs to change, run or question it.

Everything here is in the code. It has been tested against stand-ins for Zoho Books, Razorpay and Google sign-in, and not yet deployed to AWS.

1. [Requirements](#1-requirements)
2. [Context](#2-context)
3. [Components](#3-components)
4. [Following one payment](#4-following-one-payment)
5. [Refunds](#5-refunds)
6. [States and retries](#6-states-and-retries)
7. [Data](#7-data)
8. [Correctness](#8-correctness)
9. [Capacity](#9-capacity)
10. [Deployment](#10-deployment)
11. [Security](#11-security)
12. [Failures and monitoring](#12-failures-and-monitoring)
13. [Growing](#13-growing)
14. [Known gaps](#14-known-gaps)

## 1. Requirements

**It must**

- record each captured Razorpay payment in Zoho Books once, applied to the right invoice
- record each processed refund once, or ask a person
- put everything it cannot match in a review list, with a reason
- let a person replay an item after fixing the cause, or mark it as done by hand
- find payments and refunds whose webhook never arrived

**Qualities, most important first**

| Quality | Target | Why |
|---|---|---|
| No double entries | None, whatever fails | A double entry is worse than a late one: it is wrong and looks right |
| No lost events | None once we have replied 200 | Razorpay stops sending after a 2xx reply |
| Fast reply to Razorpay | Under 3 seconds | Razorpay gives up after 5 |
| Fresh books | Minutes normally, hours when Zoho limits us | Finance closes monthly |
| Low cost | About $29 a month | One small customer |

Speed is deliberately low on the list. That is what allows a queue, one shared rate limit and slow retries.

## 2. Context

```mermaid
flowchart LR
    Buyer([Buyer]) -- pays --> Razorpay
    Razorpay -- signed webhooks --> Sync[Payment-to-books sync]
    Sync -- reads orders,<br/>lists payments and refunds --> Razorpay
    Sync -- asks who somebody is --> Google
    Sync -- finds invoices,<br/>writes payments and refunds --> Zoho[Zoho Books]
    Finance([Finance staff]) -- fixes invoices --> Zoho
    Finance -- reviews and replays --> Sync
    Sync -- alerts --> Engineer([Engineer])
```

| Neighbour | We rely on | We do not rely on |
|---|---|---|
| Razorpay | A valid signature on the body, retries for 24 hours, order receipt = invoice number | Order of events, one delivery per event, the event ID being genuine |
| Zoho Books | One payment per unique custom field value, 30 calls a minute | Being available, or its reply reaching us |

"Order receipt = invoice number" is an assumption about how the merchant works. If it is wrong for a customer, only `match` in [`books.go`](../internal/worker/books.go) changes.

## 3. Components

One Go program does everything. Its parts share a database and a queue, not memory, so they can be split later.

```mermaid
flowchart TB
    RZ[Razorpay]
    ZB[Zoho Books]
    GW[API Gateway<br/>HTTPS, nine routes, 50 requests a second]
    subgraph Task[Fargate task: one Go program]
        RC[Receiver<br/>checks, stores, replies]
        DP[Dispatcher<br/>one, sends to the queue]
        WK[Workers<br/>three, match and write]
        RL[Rate limiter<br/>28 calls a minute]
        RP[Review page<br/>sign-in, decisions]
        NC[Nightly comparison<br/>finds lost events]
    end
    PG[(Postgres)]
    Q[[SQS queue]]
    DLQ[[Dead-letter queue]]
    RZ -- webhook --> GW --> RC
    FS([Finance staff]) --> GW --> RP
    RP <-- entries, decisions --> PG
    NC -- lists of the last week --> RZ
    NC -- missing events --> PG
    RC -- event --> PG
    RC -. wakes .-> DP
    PG -- events not queued --> DP
    DP -- event ID --> Q
    Q -- event ID --> WK
    Q -- after 5 attempts --> DLQ
    WK <-- entries, locks --> PG
    WK -- order lookup --> RZ
    WK --> RL --> ZB
    RL <-- next free slot --> PG
```

| Part | Job | Code |
|---|---|---|
| Receiver | Check the signature on the raw body, store the event, reply | [`internal/httpapi`](../internal/httpapi/webhook.go) |
| Dispatcher | Send stored events to the queue, at once and in a sweep every 5 seconds | [`internal/outbox`](../internal/outbox/outbox.go) |
| Workers | Decide what each event means and record it | [`internal/worker`](../internal/worker/books.go) |
| Rate limiter | Give each Zoho call a time slot, shared by all copies of the service | [`internal/store/limit.go`](../internal/store/limit.go) |
| Zoho client | Sign in, call, and sort errors into "retry" and "refused" | [`internal/zoho`](../internal/zoho/client.go) |
| Review page | Show what is not in the books, take decisions, and record who made them | [`internal/reviewpage`](../internal/reviewpage/reviewpage.go), [`internal/signin`](../internal/signin/signin.go) |
| Nightly comparison | Find events that never arrived | [`internal/compare`](../internal/compare/compare.go) |
| Stand-ins | Imitate Zoho Books, Razorpay and Google sign-in, including lost replies and limits | [`internal/fakeapis`](../internal/fakeapis/fakeapis.go) |

**Why store first and queue second?** Saving to Postgres and sending to SQS cannot be one transaction. If we queued first, a crash could leave a message about an event we never saved. If we stored and then relied on one send, a crash in between would lose the event. So Postgres is the truth, and the dispatcher keeps sending until each event is marked as queued. This is known as the outbox pattern.

## 4. Following one payment

```mermaid
sequenceDiagram
    autonumber
    participant R as Razorpay
    participant S as Receiver
    participant P as Postgres
    participant Q as SQS
    participant W as Worker
    participant Z as Zoho Books
    R->>S: payment.captured, signed
    S->>S: check signature on the raw bytes
    S->>P: insert event, ignore if the ID exists
    S-->>R: 200
    P->>Q: dispatcher sends the event ID
    Q->>W: event ID
    W->>P: lock the payment, load its entry
    W->>R: which receipt does this order have?
    R-->>W: INV-7
    W->>Z: find invoice INV-7
    Z-->>W: 500.00 left to pay
    W->>P: save the matched invoice
    W->>Z: create or update by payment ID
    Z-->>W: saved
    W->>P: mark as recorded, unlock
    W->>Q: delete the message
```

Step 12 looks unnecessary until step 14 goes missing. Then this happens:

```mermaid
sequenceDiagram
    autonumber
    participant Q as SQS
    participant W as Worker
    participant P as Postgres
    participant Z as Zoho Books
    W->>Z: create or update by payment ID
    Z->>Z: saves it, the invoice is now paid
    Z--xW: the reply is lost
    W->>Q: try again in 30 seconds
    Q->>W: same event ID, attempt 2
    W->>P: load the entry: invoice already matched
    Note over W: No new matching. The invoice has 0.00 left<br/>to pay, so it would look like a mismatch.
    W->>Z: the same request
    Z-->>W: updated the same payment
    W->>P: mark as recorded
```

### When the webhook never comes

After 2 in the morning in India, one copy of the service asks Razorpay for the payments and refunds of the last seven days. For each one it has no event for, it stores an event itself, in the same format. From there the normal path applies, so matching, retries and review need no second version.

- It looks back only to the day the service was installed. People handled older payments, and recording those again would double them.
- It skips the last hour, because those events may still be on their way.
- If it fails, it tries again every ten minutes. If the service was off at night, it runs at the next start.
- Finding anything raises an alarm. The payments are safe, but the webhook needs attention.

It does not compare amounts, or look for entries that somebody deleted in Zoho Books.

## 5. Refunds

```mermaid
flowchart TD
    A[refund.processed] --> B{Was the payment<br/>ever captured?}
    B -- no --> I[Ignore: the books<br/>never had the money]
    B -- yes --> C{State of<br/>the payment?}
    C -- waiting or unknown --> T[Try again later]
    C -- in review, or<br/>done by hand --> V[Review]
    C -- recorded --> D{Refund ID already<br/>in Zoho Books?}
    D -- yes --> OK[Recorded]
    D -- no --> E{Enough of the payment<br/>not applied to an invoice?}
    E -- no --> V
    E -- yes --> F[Write the refund] --> OK
```

Payments are applied in full, so a first refund normally ends in review. Finance then clears the applied amount and replays it, or issues a credit note and marks the refund as done by hand. The choice affects tax, so the system does not make it.

## 6. States and retries

Each payment or refund has one entry:

```mermaid
stateDiagram-v2
    [*] --> waiting: first attempt starts
    waiting --> waiting: temporary failure
    waiting --> recorded: Zoho confirms
    waiting --> review: no match, or Zoho refuses
    review --> waiting: a person replays it
    review --> by_hand: a person solved it in Zoho Books
    recorded --> [*]
    by_hand --> [*]
```

`recorded` and `by_hand` are final. Nothing rewrites it, because finance may have edited the entry in Zoho Books since.

| What went wrong | What happens |
|---|---|
| Zoho or Razorpay is down, times out, or our credentials fail | Retry after 30 seconds, then 2, 8 and 32 minutes. After the fifth attempt, the dead-letter queue |
| The refund came before its payment | Same retries, logged as a warning |
| Zoho limits our calls | All calls pause for a minute, then twice as long each time, up to an hour. No attempt is used |
| Zoho refuses the request as invalid | Review, with Zoho's message |
| The service stops during the work | The message goes back to the queue at once. Stopping takes up to about five seconds, because requests to the queue must finish |
| The service is killed | SQS shows the message again after 2 minutes |

## 7. Data

```mermaid
erDiagram
    webhook_events ||--o{ books_entries : "leads to"
    books_entries ||--o{ decisions : "decided by people"
    webhook_events {
        text event_id PK "from a header, not signed"
        text event_type
        timestamptz occurred_at
        json payload "the exact body, has customer details"
        timestamptz received_at
        timestamptz queued_at "empty until sent to SQS"
    }
    books_entries {
        text razorpay_id PK "payment or refund ID, signed"
        text event_id FK
        text status "waiting, recorded, review or by_hand"
        text reason
        text invoice_id "saved before the write"
        text customer_id
        text books_id "ID in Zoho Books"
        timestamptz updated_at
    }
    decisions {
        bigint id PK
        text razorpay_id FK
        text person "email address, or command line"
        text action "replay or by_hand"
        text note
        timestamptz decided_at
    }
    nightly_comparisons {
        date day PK "in India"
        timestamptz finished_at
    }
    api_limits {
        text name PK
        timestamptz next_call_at
        timestamptz paused_until
        interval pause
    }
```

The two main tables have different keys on purpose. An event is a delivery, and an entry is money. Several events can be about the same money, and only the entry's key is covered by the signature.

- **Messages hold only an event ID**, so customer details stay in one place, and a replay needs no old message.
- **Money is a whole number of paise.** Zoho sends rupees with decimals, which are converted without floating point.
- **Migrations** run when the service starts, behind a lock, so two starting copies do not collide.

## 8. Correctness

The guarantee: **each payment is written to Zoho Books at least once and appears there once.** Exactly-once delivery is not possible between two companies' systems, so every step may repeat, and every repeat is harmless.

| Repeat or race | What makes it harmless |
|---|---|
| Razorpay sends an event twice | `event_id` is unique |
| A signed event is copied under a new event ID | `razorpay_id` is unique, and comes from the signed body |
| The nightly comparison adds an event, and the webhook arrives after all | The same `razorpay_id` |
| Two people decide at once | The decision only applies to an entry that is still open, in one SQL statement |
| SQS delivers a message twice | A finished entry is skipped |
| Two workers have the same payment, or a payment and its refund | A Postgres advisory lock on the payment ID |
| Zoho saved it, but we did not hear | The unique field in Zoho finds the same payment, and the saved match repeats the same request |
| The same for a refund | We look for the refund ID in Zoho before writing |
| The service crashes between any two steps | All state is in Postgres or SQS, never only in memory |

**Proof.** `TestFiveHundredEventsWithRepeatsAndFailuresMakeNoDoubleEntries` sends 500 events for 400 payments, loses the reply to about one write in five, fails other calls, and restarts the service halfway. It fails if the saved match is removed.

**One window is left.** Zoho has no unique key for refunds. If a refund request is still running at Zoho when the retry looks for it 30 seconds later, it could be written twice.

## 9. Capacity

Zoho Books is the bottleneck, so its limits decide the size of everything else. A payment costs two calls.

| Limit | Payments |
|---|---|
| 28 calls a minute | 14 a minute |
| 1,000 calls a day, free plan | 500 a day |
| 10,000 calls a day, [largest plans](https://www.zoho.com/books/api/v3/) | 5,000 a day |

- **A sale with 500 payments in an hour** arrives at 8 a minute, so the books keep up on a paid plan. If all 500 arrive at once, the last is recorded about 36 minutes later.
- **Receiving is not limited by Zoho.** Events are only stored, up to the gateway's 50 requests a second.
- **Storage.** Assuming 3 KB an event and 10,000 events a day, that is about 11 GB a year, so the 20 GB disk lasts well over a year.
- **Database connections.** At most 12 for each copy of the service. Each worker needs two, one of them to hold its lock.

These are calculations, not load tests.

## 10. Deployment

```mermaid
flowchart TB
    Net((Internet))
    GH[GitHub Actions]
    subgraph AWS[AWS Mumbai]
        GW[API Gateway]
        ECR[ECR images]
        SM[Secrets Manager]
        SQS[[SQS queues]]
        CW[CloudWatch logs and alarms] --> SNS[Email and Slack]
        subgraph VPC
            subgraph Pub[Public subnets, two zones]
                VL[VPC link]
                T[Fargate task<br/>0.25 vCPU, 0.5 GB]
            end
            subgraph Priv[Private subnets, no internet route]
                DB[(RDS Postgres<br/>db.t4g.micro)]
            end
        end
    end
    Net -- HTTPS --> GW --> VL -- port 8080 --> T
    T -- port 5432, TLS --> DB
    T -- HTTPS --> SQS
    T -- HTTPS to Razorpay, Zoho and Google --> Net
    T -- logs --> CW
    SM -- at start --> T
    ECR -- image --> T
    GH -- push image, start release --> AWS
```

- **Infrastructure** is Terraform in [`infra/`](../infra), applied by hand. **Code** ships on every merge to `main`.
- **A release** starts the new task, waits until it is healthy, then stops the old one. Two copies overlap for a while, which is safe for the reasons in section 8. If the new one never becomes healthy, ECS goes back by itself.
- **On your own machine**, `make run` starts the same program with Postgres and stand-ins for SQS, Zoho Books, Razorpay and Google sign-in.

Steps, rollback and cost are in the [deploy guide](deploy.md).

## 11. Security

| Boundary | Protection |
|---|---|
| Internet to service | HTTPS. Only listed routes exist, and webhooks need a valid HMAC signature. Bodies over 1 MB are refused |
| Service to database | A private subnet, one firewall rule, and TLS with the certificate checked |
| Service to Zoho and Razorpay | HTTPS. Zoho gives tokens that last an hour, and the refresh token is limited to invoices and customer payments |
| GitHub to AWS | A short-lived sign-in that works only from `main` of this repository. No AWS key is stored |
| People to review page | Google sign-in, and a list of who may look and who may decide. The server checks the role on every request |

- **Signing in** uses OpenID Connect with PKCE, a state and a nonce. Afterwards the browser holds a signed cookie for eight hours, which scripts cannot read. There is no session table, so somebody loses access by leaving the list or by a new `SESSION_KEY`, not by a click.
- **Forms** that another website submits are refused, by checking where the browser says they come from.
- **The page** runs no scripts, and escapes every value that comes from Razorpay, Zoho or a person.
- **Secrets** are in Secrets Manager. Terraform creates the database password but does not write it to its state.
- **Changing the webhook secret** needs no downtime, because the service accepts the old and new one together.
- **Logs** never contain bodies, headers or query strings. They do contain payment and invoice numbers.

The task has a public address, because a NAT gateway costs more than the rest of the system. The firewall allows inbound traffic only from API Gateway. For a customer with stricter rules, add the NAT gateway.

## 12. Failures and monitoring

| If this fails | Payments are | We hear from |
|---|---|---|
| Our service or database | Kept by Razorpay, which retries for 24 hours | Alarm on 5xx replies |
| SQS | Stored, and queued when it returns | Alarm on logged errors |
| Zoho, for under 40 minutes | Late | Alarm on logged errors |
| Zoho, for longer | In the dead-letter queue | Alarm on that queue |
| Zoho or webhook credentials | Retried, or refused with 401 | Alarm on logged errors for Zoho, and on refused webhooks |
| Razorpay never sends an event | Added the next night | Alarm on logged errors |
| Google sign-in | Not affected. Only the review page is closed, and the command line still works | Somebody who cannot sign in |

Logs are JSON, one line per request and per decision, with the event ID and the payment ID. To follow one payment, search for its ID.

Alarms go to email, and to Slack if a channel is set. Each links to its part of the [runbook](runbook.md). A fifth alarm goes off when an event has waited for more than an hour.

## 13. Growing

| When | Change | Why it is enough |
|---|---|---|
| Work must survive the loss of a data centre | A second task, and a standby database | All copies already share the limiter, locks and queue |
| Webhook traffic competes with the workers | Run receiver and workers as separate services | They only share Postgres and SQS |
| More than about 5,000 payments a day | Ask Zoho for a higher limit, or group payments | No change on our side makes Zoho faster |
| Several customers | Add a customer ID to every table and key, one limiter row and one set of credentials for each | The limiter already has a row per name |
| Another accounting tool | Put an interface where `Books` calls the Zoho client | Receiving, retries and review stay the same |

Not worth it today: Kafka, Kubernetes, or splitting into services. One small program is easier to run, and Zoho would still be the bottleneck.

## 14. Known gaps

- **Not compared with a real Zoho Books account.** The stand-in follows the public documentation. The update by custom field, and repeating it for a paid invoice, need checking first.
- **One task and one database, without a standby.** If either fails, Razorpay's retries cover the time until it is back.
- **The nightly comparison trusts Zoho Books.** It finds events that never arrived, not entries that were changed or deleted later.
- **Backups go back one day.** Damage noticed later than that means rebuilding from Razorpay.
- **"Try again" on the page does not remove the old message** from the dead-letter queue, so the alarm stays on. The runbook moves the messages back instead, which clears it.
- **Events are kept forever**, with customer details. A real customer needs a retention period.
- **Only INR**, one invoice for each payment, and exact amounts.
