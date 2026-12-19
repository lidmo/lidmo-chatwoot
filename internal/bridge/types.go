package bridge

import "time"

// Relay message types the bridge deliberately does not forward.
const (
	typeReaction = "reaction"
	typeSystem   = "system"
)

// ReceivedData is the message.received envelope Data payload emitted by the
// relay (mirrors lidmo-bsp internal/application/relay.go receivedData).
type ReceivedData struct {
	ProviderMessageID string    `json:"provider_message_id"`
	From              string    `json:"from"`
	To                string    `json:"to"`
	Type              string    `json:"type"`
	Text              string    `json:"text,omitempty"`
	MediaID           string    `json:"media_id,omitempty"`
	MediaURL          string    `json:"media_url,omitempty"`
	Caption           string    `json:"caption,omitempty"`
	ContactName       string    `json:"contact_name,omitempty"`
	Username          string    `json:"username,omitempty"`
	Timestamp         time.Time `json:"timestamp"`
}
