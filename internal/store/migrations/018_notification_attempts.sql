-- Append-only evidence of actual webhook attempts; never store webhook credentials or raw errors.
CREATE TABLE IF NOT EXISTS notification_attempts (
    id BIGSERIAL PRIMARY KEY,
    listing_id TEXT NOT NULL REFERENCES listings(id) ON DELETE CASCADE,
    part_index INTEGER NOT NULL CHECK (part_index >= 0),
    attempted_at TIMESTAMPTZ NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('confirmed','accepted_without_identity','rejected','unknown')),
    http_status INTEGER CHECK (http_status BETWEEN 100 AND 599),
    channel_id TEXT,
    message_id TEXT,
    CHECK ((outcome = 'confirmed' AND channel_id ~ '^[0-9]{1,20}$' AND message_id ~ '^[0-9]{1,20}$'
             AND channel_id IS NOT NULL AND message_id IS NOT NULL AND http_status BETWEEN 200 AND 299 AND http_status IS NOT NULL)
        OR (channel_id IS NULL AND message_id IS NULL AND (
            (outcome = 'accepted_without_identity' AND http_status IS NOT NULL AND http_status BETWEEN 200 AND 299)
            OR (outcome = 'rejected' AND http_status IS NOT NULL AND http_status BETWEEN 400 AND 499)
            OR (outcome = 'unknown' AND (http_status IS NULL OR http_status BETWEEN 100 AND 199 OR http_status BETWEEN 300 AND 399 OR http_status BETWEEN 500 AND 599))
        )))
);
CREATE INDEX IF NOT EXISTS notification_attempts_listing_time ON notification_attempts (listing_id,attempted_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS notification_attempts_recent ON notification_attempts (attempted_at DESC,id DESC);

-- Operators may grant SELECT on this bounded view to a diagnostic role. Existing roles gain no access automatically.
CREATE OR REPLACE VIEW notification_delivery_evidence AS
SELECT id,listing_id,part_index,attempted_at,outcome,http_status,channel_id,message_id
FROM notification_attempts
WHERE attempted_at >= now() - interval '30 days'
ORDER BY attempted_at DESC,id DESC
LIMIT 1000;
