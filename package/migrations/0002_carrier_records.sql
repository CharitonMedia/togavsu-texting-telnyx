-- A webhook's carrier record (sms.provider.v1): Telnyx's exact body bytes and its
-- signing headers. It waits here only until the inbox row's contract event goes
-- out, and goes with the row when the row is deleted.
CREATE TABLE carrier_records (
    inbox_id UUID PRIMARY KEY REFERENCES webhook_inbox (id) ON DELETE CASCADE,
    record JSONB NOT NULL
);
