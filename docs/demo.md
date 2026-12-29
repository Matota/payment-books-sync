# Demo script

Five minutes, on your own machine. Say what it does for finance first, and how it works second.

**Before you start:** run `make run`, and wait until http://localhost:9000 opens. Sign in at http://localhost:8080 as `finance@example.com`. Keep both tabs open, next to a terminal. Zoho calls are limited to one every two seconds, so give each step a moment.

## 0:00 The problem

> An online shop collects money through Razorpay and keeps its books in Zoho. Somebody matches the two by hand, and finds the mistakes at month end. This service matches payments as they happen, and shows people only what does not fit.

## 0:30 A normal payment

```bash
make send ARGS="-invoice 7 -payment pay_DEMO1"
```

Reload localhost:9000. The payment is there, applied to invoice INV-7.

> Nobody had to do anything. That should be most of them.

## 1:00 The same payment ten times

```bash
make send ARGS="-invoice 7 -payment pay_DEMO1 -repeat 10"
make send ARGS="-invoice 7 -payment pay_DEMO1"
```

Reload. There is still one payment.

> Razorpay may send an event more than once. The second command even uses a new event ID, which is not covered by the signature. A double entry is worse than a late one, because it looks right.

## 1:45 One that does not fit

```bash
make send ARGS="-invoice 8 -payment pay_DEMO2 -rupees 450"
```

Open the review page. It shows the amount, the invoice and the reason. Choose "Done by hand", write a note, and save. Point at the name and time under "Latest decisions".

> It does not guess. A person decides, and we can see later who did. Somebody from support could look at this page, but the buttons would not be there, and the server would refuse them too.

## 2:45 Break something

```bash
docker compose stop queue
make send ARGS="-invoice 9 -payment pay_DEMO3"
docker compose start queue
```

The event was accepted with the queue off. Within about ten seconds of the queue starting, it is on localhost:9000.

> We store the event before we answer Razorpay. After that, any part can fail and nothing is lost.

## 3:45 Proof

Run this before the demo, and show the output:

```bash
go test -v -run FiveHundred ./cmd/server
```

> 500 events for 400 payments. One write in five loses its reply, so we cannot know whether Zoho saved it. The service restarts halfway. Each payment is in the books once.

## 4:30 What is not done

> It has run against stand-ins that I built from the public documentation, not against a real Zoho account. The first thing I would check with a customer is whether the Razorpay order holds the invoice number, because the matching depends on it.

## Questions to expect

| Question | Short answer |
|---|---|
| Why not Kafka? | One consumer, and Zoho allows 30 calls a minute. A queue is enough |
| What if the webhook never comes? | Each night the service asks Razorpay for the last seven days and adds what is missing |
| What about refunds? | Money already applied to an invoice needs a decision that affects tax, so a person makes it |
| How do you roll back? | Point the service at the previous version. I practised it, and it showed a two-minute delay that I then fixed |
| What would you change for ten customers? | Add a customer to every key, and one rate limit for each. See [Growing](system-design.md#13-growing) |
