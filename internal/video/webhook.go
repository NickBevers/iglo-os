package video

import "encoding/hex"

const (
	WebhookPort   = 8793
	WebhookPath   = "/api/v1/webhooks/arr"
	WebhookHeader = "X-Iglo-Video-Token"
)

func ValidWebhookToken(token string) bool {
	decoded, err := hex.DecodeString(token)
	return err == nil && len(decoded) == 32
}
