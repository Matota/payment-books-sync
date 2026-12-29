CREATE TABLE webhook_events (
    event_id    text PRIMARY KEY, -- Razorpay's ID, the same on every retry
    event_type  text NOT NULL,
    occurred_at timestamptz NOT NULL,
    payload     json NOT NULL,    -- contains customer details
    received_at timestamptz NOT NULL DEFAULT now(),
    queued_at   timestamptz
);

CREATE INDEX webhook_events_not_queued ON webhook_events (received_at) WHERE queued_at IS NULL;
