package store

import (
	"context"
	"fmt"
	"regexp"
	"time"
)

// NotificationAttempt records one actual send attempt for one split part; it never sends anything.
type NotificationAttempt struct {
	ListingID   string
	PartIndex   int
	AttemptedAt time.Time
	Outcome     string
	HTTPStatus  int
	ChannelID   string
	MessageID   string
}

var notificationID = regexp.MustCompile(`^[0-9]{1,20}$`)

func validateNotificationAttempt(a NotificationAttempt) error {
	if a.ListingID == "" || a.PartIndex < 0 || a.AttemptedAt.IsZero() || (a.HTTPStatus != 0 && (a.HTTPStatus < 100 || a.HTTPStatus > 599)) {
		return fmt.Errorf("invalid notification attempt")
	}
	switch a.Outcome {
	case "confirmed":
		if !notificationID.MatchString(a.ChannelID) || !notificationID.MatchString(a.MessageID) || a.HTTPStatus < 200 || a.HTTPStatus >= 300 {
			return fmt.Errorf("confirmed notification requires valid message identity and success status")
		}
	case "accepted_without_identity", "rejected", "unknown":
		if (a.Outcome == "accepted_without_identity" && (a.HTTPStatus < 200 || a.HTTPStatus >= 300)) ||
			(a.Outcome == "rejected" && (a.HTTPStatus < 400 || a.HTTPStatus >= 500)) ||
			(a.Outcome == "unknown" && a.HTTPStatus != 0 && (a.HTTPStatus >= 200 && a.HTTPStatus < 300 || a.HTTPStatus >= 400 && a.HTTPStatus < 500)) {
			return fmt.Errorf("notification outcome does not match HTTP status")
		}
		if a.ChannelID != "" || a.MessageID != "" {
			return fmt.Errorf("unconfirmed notification cannot claim a message identity")
		}
	default:
		return fmt.Errorf("invalid notification outcome")
	}
	return nil
}

// RecordNotificationAttempt is append-only so partial failures and retries remain visible.
func (s *Store) RecordNotificationAttempt(ctx context.Context, a NotificationAttempt) error {
	if err := validateNotificationAttempt(a); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO notification_attempts
  (listing_id,part_index,attempted_at,outcome,http_status,channel_id,message_id)
  VALUES ($1,$2,$3,$4,NULLIF($5,0),NULLIF($6,''),NULLIF($7,''))`,
		a.ListingID, a.PartIndex, a.AttemptedAt, a.Outcome, a.HTTPStatus, a.ChannelID, a.MessageID)
	return err
}
