package store

import (
	"fmt"
	"testing"
	"time"

	"fbwatch/internal/parse"
)

func TestResolvedPostPermalinkSurvivesLaterCommerceFeed(t *testing.T) {
	st, ctx := testStore(t)
	l := sample(fmt.Sprintf("link-%d", time.Now().UnixNano()), 2000, parse.StatusWanted)
	now := time.Now().Truncate(time.Microsecond)
	if _, err := st.Upsert(ctx, "123", l, now); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkNotified(ctx, []string{l.ID}, now); err != nil {
		t.Fatal(err)
	}
	post := "https://www.facebook.com/groups/123/posts/456/"
	if err := st.UpdateBody(ctx, l.ID, parse.Detail{Permalink: post, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	// Later polls must retain both identity and notification timestamp.
	if isNew, err := st.Upsert(ctx, "123", l, now.Add(time.Minute)); err != nil || isNew {
		t.Fatalf("unexpected new identity: new=%v err=%v", isNew, err)
	}
	var link string
	var notified time.Time
	if err := st.pool.QueryRow(ctx, `SELECT permalink,notified_at FROM listings WHERE id=$1`, l.ID).Scan(&link, &notified); err != nil {
		t.Fatal(err)
	}
	if link != post || !notified.Equal(now) {
		t.Fatalf("repair regressed or notification timestamp changed: %s %v", link, notified)
	}
}

func TestEmptyBodyRepairCleansLegacyUIAndRejectsOtherGroup(t *testing.T) {
	st, ctx := testStore(t)
	l := sample(fmt.Sprintf("empty-%d", time.Now().UnixNano()), 2000, parse.StatusWanted)
	l.Text = "Facebook Facebook Facebook hidden labels"
	if _, err := st.Upsert(ctx, "123", l, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateBody(ctx, l.ID, parse.Detail{
		Permalink: "https://www.facebook.com/groups/999/posts/456/", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	var link, feed string
	if err := st.pool.QueryRow(ctx, `SELECT permalink,body_feed FROM listings WHERE id=$1`, l.ID).Scan(&link, &feed); err != nil {
		t.Fatal(err)
	}
	if link != l.Permalink || feed != "" {
		t.Fatalf("wrong group accepted or legacy noise remained: %q %q", link, feed)
	}
}
