package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReceiptPreservesPayloadAndRequestsMessageIdentity(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("wait") != "true" || r.URL.Query().Get("thread_id") != "999" {
			t.Errorf("missing confirmation or lost routing query: %s", r.URL.RawQuery)
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload["content"] != "@everyone fixture <@42>" {
			t.Errorf("payload changed: %v", payload)
		}
		mentions := payload["allowed_mentions"].(map[string]any)
		if len(mentions["parse"].([]any)) != 0 || mentions["users"].([]any)[0] != "42" {
			t.Errorf("unsafe mentions: %v", mentions)
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"id":"123","channel_id":"456"}`)); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	receipt, err := NewDiscord(server.URL+"?wait=false&thread_id=999").SendMentioningWithReceipt(context.Background(), "@everyone fixture <@42>", "42")
	if err != nil {
		t.Fatal(err)
	}
	if receipt != (Receipt{Outcome: "confirmed", HTTPStatus: 200, ChannelID: "456", MessageID: "123"}) || calls != 1 {
		t.Fatalf("unexpected receipt: %+v, calls=%d", receipt, calls)
	}
}

func TestReceiptUncertainAndRejectedOutcomesDoNotInventIdentityOrRetry(t *testing.T) {
	for _, tc := range []struct {
		name          string
		status        int
		body, outcome string
		wantErr       bool
	}{
		{"empty success", 204, "", "accepted_without_identity", false},
		{"malformed success", 200, "invalid", "accepted_without_identity", false},
		{"missing identity", 200, `{"id":"123"}`, "accepted_without_identity", false},
		{"invalid identity", 200, `{"id":"../123","channel_id":"456"}`, "accepted_without_identity", false},
		{"oversize success", 200, strings.Repeat("x", 128001), "accepted_without_identity", false},
		{"rate limit", 429, "secret", "rejected", true},
		{"denied", 403, "secret", "rejected", true},
		{"server failure", 500, "secret", "unknown", true},
		{"redirect", 302, "secret", "unknown", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Location", "/redirect")
				w.WriteHeader(tc.status)
				if tc.status != 204 {
					if _, err := w.Write([]byte(tc.body)); err != nil {
						t.Error(err)
					}
				}
			}))
			defer server.Close()
			receipt, err := NewDiscord(server.URL).SendMentioningWithReceipt(context.Background(), "fixture", "")
			if (err != nil) != tc.wantErr || receipt.Outcome != tc.outcome || receipt.MessageID != "" || receipt.ChannelID != "" || calls != 1 {
				t.Fatalf("receipt=%+v error=%v calls=%d", receipt, err, calls)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Fatal("response body leaked")
			}
		})
	}
}

func TestReceiptTransportFailureDoesNotLeakWebhook(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	receipt, err := NewDiscord("https://example.invalid/api/webhooks/123/private-token").SendMentioningWithReceipt(ctx, "fixture", "")
	if err == nil || receipt.Outcome != "unknown" || strings.Contains(err.Error(), "private-token") || strings.Contains(err.Error(), "example.invalid") {
		t.Fatalf("unsafe transport failure: %+v %v", receipt, err)
	}
}
