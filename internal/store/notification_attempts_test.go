package store

import (
	"fbwatch/internal/parse"
	"fmt"
	"testing"
	"time"
)

func TestNotificationAttemptValidation(t *testing.T) {
	base := NotificationAttempt{ListingID: "fixture", PartIndex: 0, AttemptedAt: time.Now(), Outcome: "unknown"}
	for _, mutate := range []func(*NotificationAttempt){
		func(a *NotificationAttempt) { a.ListingID = "" }, func(a *NotificationAttempt) { a.PartIndex = -1 },
		func(a *NotificationAttempt) { a.AttemptedAt = time.Time{} }, func(a *NotificationAttempt) { a.Outcome = "fabricated" },
		func(a *NotificationAttempt) { a.MessageID = "123" }, func(a *NotificationAttempt) { a.HTTPStatus = 600 },
		func(a *NotificationAttempt) { a.Outcome = "confirmed" },
		func(a *NotificationAttempt) { a.Outcome = "accepted_without_identity" },
		func(a *NotificationAttempt) { a.Outcome = "rejected"; a.HTTPStatus = 200 },
		func(a *NotificationAttempt) { a.HTTPStatus = 200 },
	} {
		value := base
		mutate(&value)
		if validateNotificationAttempt(value) == nil {
			t.Errorf("accepted invalid attempt: %+v", value)
		}
	}
	if err := validateNotificationAttempt(base); err != nil {
		t.Fatal(err)
	}
}

func TestNotificationAttemptsPersistPerPartAndExposeBoundedEvidence(t *testing.T) {
	st, ctx := testStore(t)
	id := fmt.Sprintf("receipt-%d", time.Now().UnixNano())
	now := time.Now().UTC()
	if _, err := st.Upsert(ctx, "fixture-group", sample(id, 200, parse.StatusSelling), now); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := st.pool.Exec(ctx, `DELETE FROM listings WHERE id=$1`, id); err != nil {
			t.Error(err)
		}
	})
	attempts := []NotificationAttempt{
		{ListingID: id, PartIndex: 0, AttemptedAt: now, Outcome: "confirmed", HTTPStatus: 200, ChannelID: "456", MessageID: "123"},
		{ListingID: id, PartIndex: 1, AttemptedAt: now.Add(time.Second), Outcome: "rejected", HTTPStatus: 429},
		{ListingID: id, PartIndex: 1, AttemptedAt: now.Add(2 * time.Second), Outcome: "unknown"},
	}
	for _, attempt := range attempts {
		if err := st.RecordNotificationAttempt(ctx, attempt); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migration is not idempotent: %v", err)
	}
	var count int
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM notification_delivery_evidence WHERE listing_id=$1`, id).Scan(&count); err != nil || count != 3 {
		t.Fatalf("attempt count %d error %v", count, err)
	}
	var messageID string
	if err := st.pool.QueryRow(ctx, `SELECT message_id FROM notification_delivery_evidence WHERE listing_id=$1 AND outcome='confirmed'`, id).Scan(&messageID); err != nil || messageID != "123" {
		t.Fatalf("identity %s error %v", messageID, err)
	}
	var notified bool
	if err := st.pool.QueryRow(ctx, `SELECT notified_at IS NOT NULL FROM listings WHERE id=$1`, id).Scan(&notified); err != nil || notified {
		t.Fatalf("evidence changed delivery state: %v %v", notified, err)
	}
	if _, err := st.pool.Exec(ctx, `INSERT INTO notification_attempts(listing_id,part_index,attempted_at,outcome) VALUES($1,0,now(),'confirmed')`, id); err == nil {
		t.Fatal("database accepted fabricated confirmation")
	}
	if _, err := st.pool.Exec(ctx, `INSERT INTO notification_attempts(listing_id,part_index,attempted_at,outcome,http_status) VALUES($1,0,now(),'rejected',200)`, id); err == nil {
		t.Fatal("database accepted an outcome inconsistent with HTTP status")
	}
	old := NotificationAttempt{ListingID: id, PartIndex: 0, AttemptedAt: now.Add(-31 * 24 * time.Hour), Outcome: "unknown"}
	if err := st.RecordNotificationAttempt(ctx, old); err != nil {
		t.Fatal(err)
	}
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM notification_delivery_evidence WHERE listing_id=$1`, id).Scan(&count); err != nil || count != 3 {
		t.Fatalf("old evidence not bounded: %d %v", count, err)
	}
}
