package shield

import (
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/config"
)

// BUG-1509: a call the gateway refused for its quiet hours goes again at its retry_at, never sooner than a minute
// and never later than a day (a retry_at in the past or far away is the gateway's clock, not a plan).
func TestGatewayQuietDelay(t *testing.T) {
	now := time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC)
	for retry, want := range map[time.Time]time.Time{
		now.Add(3 * time.Hour):       now.Add(3 * time.Hour),
		now.Add(-time.Hour):          now.Add(time.Minute),
		now:                          now.Add(time.Minute),
		now.Add(90 * 24 * time.Hour): now.Add(24 * time.Hour),
	} {
		if got := gatewayQuietDelay(retry, now); !got.Equal(want) {
			t.Errorf("retry_at %s: %s, want %s", retry, got, want)
		}
	}
}

// BUG-1511: a prod server left at webhook_base_url's development default sends shoppers and the voice gateway to
// owletly-core's public API origin, not to localhost inside their own container; a set value and dev/test keep theirs.
func TestWebhookBaseOnAProdServer(t *testing.T) {
	prod := config.Config{Env: config.EnvProd, PublicAPIURL: "https://api.owletly.com", PublicBaseURL: "https://pay.owletly.com"}
	cases := []struct {
		setting string
		cfg     config.Config
		want    string
	}{
		{devWebhookBaseURL, prod, "https://api.owletly.com"},
		{devWebhookBaseURL + "/", prod, "https://api.owletly.com"},
		{"https://hooks.shop.example", prod, "https://hooks.shop.example"},
		{devWebhookBaseURL, config.Config{Env: config.EnvDev, HTTPAddr: ":8080"}, devWebhookBaseURL},
		{devWebhookBaseURL, config.Config{Env: config.EnvTest}, devWebhookBaseURL},
		{devWebhookBaseURL, config.Config{Env: config.EnvProd, PublicBaseURL: "https://pay.owletly.com"}, "https://pay.owletly.com"},
	}
	for _, c := range cases {
		if got := webhookBase(c.setting, c.cfg); got != c.want {
			t.Errorf("webhookBase(%q, %s) = %q, want %q", c.setting, c.cfg.Env, got, c.want)
		}
	}
}
