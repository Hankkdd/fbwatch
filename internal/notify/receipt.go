package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"regexp"
	"strings"
)

// Receipt is delivery evidence, not proof of the source listing or mobile behavior.
type Receipt struct {
	Outcome    string
	HTTPStatus int
	ChannelID  string
	MessageID  string
}

var discordID = regexp.MustCompile(`^[0-9]{1,20}$`)

// SendMentioningWithReceipt preserves the payload and mention policy while requesting identity.
// A successful HTTP response without a readable identity remains accepted, avoiding a new retry
// merely because diagnostic evidence is missing. Transport failures remain uncertain.
func (d *Discord) SendMentioningWithReceipt(ctx context.Context, content, userID string) (Receipt, error) {
	receipt := Receipt{Outcome: "unknown"}
	endpoint, err := neturl.Parse(d.WebhookURL)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "https" && endpoint.Scheme != "http") {
		return receipt, fmt.Errorf("invalid Discord webhook URL")
	}
	query := endpoint.Query()
	query.Set("wait", "true")
	endpoint.RawQuery = query.Encode()
	body, err := json.Marshal(map[string]any{"content": content, "allowed_mentions": allowedMentions(userID)})
	if err != nil {
		return receipt, fmt.Errorf("encode Discord notification: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader(string(body)))
	if err != nil {
		return receipt, fmt.Errorf("create Discord notification request")
	}
	req.Header.Set("Content-Type", "application/json")
	client := *d.Client
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		return receipt, fmt.Errorf("Discord notification transport failed; delivery is uncertain")
	}
	defer response.Body.Close()
	receipt.HTTPStatus = response.StatusCode
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if response.StatusCode >= 400 && response.StatusCode < 500 {
			receipt.Outcome = "rejected"
		}
		return receipt, fmt.Errorf("Discord notification returned HTTP %d", response.StatusCode)
	}
	receipt.Outcome = "accepted_without_identity"
	var message struct {
		ID        string `json:"id"`
		ChannelID string `json:"channel_id"`
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 128001))
	if err != nil || len(raw) > 128000 || json.Unmarshal(raw, &message) != nil {
		return receipt, nil
	}
	if discordID.MatchString(message.ID) && discordID.MatchString(message.ChannelID) {
		receipt.Outcome = "confirmed"
		receipt.MessageID, receipt.ChannelID = message.ID, message.ChannelID
	}
	return receipt, nil
}
