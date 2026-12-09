-- Provider-owned webhook inbox, staged inbound pictures, cached profile numbers and send receipts.
CREATE TABLE webhook_inbox (
    id UUID PRIMARY KEY,
    telnyx_event_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    received_at TIMESTAMPTZ NOT NULL,
    status TEXT NOT NULL,
    status_detail TEXT NOT NULL DEFAULT '',
    payload JSONB NOT NULL,
    retry_count INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL,
    processed_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX webhook_inbox_event_idx ON webhook_inbox (telnyx_event_id);
CREATE INDEX webhook_inbox_due_idx ON webhook_inbox (status, next_attempt_at);
CREATE TABLE staged_media (
    ref TEXT PRIMARY KEY,
    inbox_id UUID NOT NULL,
    position INTEGER NOT NULL,
    source_url TEXT,
    content_type TEXT NOT NULL DEFAULT '',
    bytes BYTEA,
    state TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    fetched_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX staged_media_item_idx ON staged_media (inbox_id, position);
CREATE TABLE profile_numbers (
    provider_number_id TEXT PRIMARY KEY,
    e164 TEXT NOT NULL,
    seen_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX profile_numbers_e164_idx ON profile_numbers (e164);
CREATE TABLE contract_request_ids (
    sender TEXT NOT NULL,
    request_id TEXT NOT NULL,
    operation TEXT NOT NULL,
    result JSONB,
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (sender, request_id)
);
