-- A person can finish an item outside the service, for example with a credit note.
ALTER TABLE books_entries DROP CONSTRAINT books_entries_status_check;
ALTER TABLE books_entries ADD CONSTRAINT books_entries_status_check
    CHECK (status IN ('waiting', 'recorded', 'review', 'by_hand'));

-- Who decided what. Rows are only ever added.
CREATE TABLE decisions (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    razorpay_id text NOT NULL REFERENCES books_entries,
    person      text NOT NULL, -- email address, or 'command line'
    action      text NOT NULL CHECK (action IN ('replay', 'by_hand')),
    note        text NOT NULL DEFAULT '',
    decided_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE nightly_comparisons (
    day         date PRIMARY KEY, -- in India
    finished_at timestamptz NOT NULL DEFAULT now()
);
-- The first row marks the day the service was installed. Older payments were
-- handled by people, so they are never compared.
INSERT INTO nightly_comparisons (day) VALUES ((now() AT TIME ZONE 'Asia/Kolkata')::date);
