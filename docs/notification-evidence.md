# Discord notification evidence

Listing notifications request webhook confirmation (`wait=true`). Each actual attempt records its
listing ID, zero-based split-part index, attempt time, HTTP status and outcome. A confirmed response
also records channel/message IDs. Message formatting, mention policy, routing and existing send
retry/marking behavior remain unchanged. Other existing sending methods remain compatible.

Outcomes:

- `confirmed`: a successful response included a valid channel and message identity.
- `accepted_without_identity`: HTTP succeeded but the response did not contain a usable identity.
- `rejected`: Discord returned a client-error response, including a rate limit.
- `unknown`: transport failure, redirect or server failure; delivery cannot be established.

Evidence recording is best effort. A database failure is logged without resending a successful
message. There is no transaction spanning Discord and PostgreSQL: crashes, cancellation or failed
persistence can leave gaps. Absence of a receipt never proves that nothing was sent. Existing partial
send retries can produce several records/messages for the same part; the history preserves them.
No webhook URL, credentials, raw transport errors or full message content enter the evidence table.

The idempotent migration adds `notification_attempts` and a `notification_delivery_evidence` view
limited to the latest 1000 attempts in 30 days. Roles do not gain permissions automatically. An
operator must grant the collector role INSERT on `notification_attempts` and USAGE on its
`notification_attempts_id_seq` sequence. Grant SELECT on the view to the diagnostic role and
configure a bounded query in Agent Hub. No production configuration or grants are applied as part of the implementation.

Join by listing ID, then use the returned channel/message IDs with Agent Hub's repository-scoped
Discord read diagnostic. Destination content and mobile app behavior are separate checks. Historical
messages have no automatic backfill; an explicit Discord message URL remains usable for a read.

Unit tests use a local HTTP server. Database tests require a disposable `FBWATCH_TEST_DSN` whose
database name ends in `_test`; never point the suite at production. Migration tests verify repeat
application, persistence, ordering and constraint rejection without sending real notifications.
