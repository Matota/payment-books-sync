-- One row for each payment or refund, whichever event brought it.
CREATE TABLE books_entries (
    razorpay_id text PRIMARY KEY,  -- from the signed body, unlike the event ID
    event_id    text NOT NULL REFERENCES webhook_events,
    status      text NOT NULL CHECK (status IN ('waiting', 'recorded', 'review')),
    reason      text NOT NULL DEFAULT '', -- why it is in review, or the last error
    -- Set before the payment is written, so that a retry sends the same request.
    invoice_id  text NOT NULL DEFAULT '',
    customer_id text NOT NULL DEFAULT '',
    books_id    text NOT NULL DEFAULT '', -- Zoho's ID, once recorded
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX books_entries_review ON books_entries (updated_at) WHERE status = 'review';

-- Shared by every running copy of the service.
CREATE TABLE api_limits (
    name         text PRIMARY KEY,
    next_call_at timestamptz NOT NULL DEFAULT now(),
    paused_until timestamptz NOT NULL DEFAULT now() - interval '1 day',
    pause        interval NOT NULL DEFAULT '0'
);
INSERT INTO api_limits (name) VALUES ('zoho');
