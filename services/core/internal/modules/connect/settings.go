package connect

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Settings are the module settings (manifest; operators tune them from owletly ops, per workspace or globally).
type Settings struct {
	OrdersPollSeconds          int    `json:"orders_poll_interval_seconds"`
	PayoutsPollMinutes         int    `json:"payouts_poll_interval_minutes"`
	InventoryDebounceSeconds   int    `json:"inventory_debounce_seconds"`
	InventoryReconcileMinutes  int    `json:"inventory_reconcile_minutes"`
	DefaultBuffer              int64  `json:"default_buffer"`
	AutoPauseOnOversell        bool   `json:"auto_pause_on_oversell"`
	MaxPushPerMinute           int    `json:"max_push_per_minute"`
	PushFailuresBeforeGuard    int    `json:"push_failures_before_guard"`
	WebhookReplayWindowSeconds int    `json:"webhook_replay_window_seconds"`
	WebhookBodyRetentionHours  int    `json:"webhook_body_retention_hours"`
	RunRetentionDays           int    `json:"run_retention_days"`
	FailuresBeforeError        int    `json:"failures_before_error"`
	TokenRefreshSkewMinutes    int    `json:"token_refresh_skew_minutes"`
	CallbackBaseURL            string `json:"callback_base_url"`
	ConsoleURL                 string `json:"console_url"`
	SimulatorAutoOrderMinutes  int    `json:"simulator_auto_order_minutes"`
	Accounts                   struct {
		Bank     string `json:"bank"`
		Fees     string `json:"fees"`
		Shipping string `json:"shipping"`
		Refunds  string `json:"refunds"`
		Other    string `json:"other_income"`
		Misc     string `json:"misc_expense"`
	} `json:"accounts"`
}

func settingsDefaults() map[string]any {
	return map[string]any{
		"orders_poll_interval_seconds":  300,
		"payouts_poll_interval_minutes": 360,
		"inventory_debounce_seconds":    5,
		"inventory_reconcile_minutes":   30,
		"default_buffer":                0,
		"auto_pause_on_oversell":        true,
		"max_push_per_minute":           120,
		"push_failures_before_guard":    5,
		"webhook_replay_window_seconds": 300,
		"webhook_body_retention_hours":  24,
		"run_retention_days":            30,
		"failures_before_error":         20,
		"token_refresh_skew_minutes":    10,
		"callback_base_url":             "http://localhost:5173",
		"console_url":                   "http://localhost:5173/apps",
		"simulator_auto_order_minutes":  0,
		"accounts": map[string]any{"bank": "1110", "fees": "6330", "shipping": "6110", "refunds": "2320",
			"other_income": "4910", "misc_expense": "6900"},
	}
}

// globalOnly marks a setting the platform-wide layer alone may set (settings.Store refuses a workspace value).
func globalOnly(prop map[string]any) map[string]any {
	prop["x-global-only"] = true
	return prop
}

func intProp(min, max int, desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": min, "maximum": max, "description": desc}
}

func settingsSchema() map[string]any {
	code := func(desc string) map[string]any {
		return map[string]any{"type": "string", "pattern": `^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$`, "description": desc}
	}
	return map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"orders_poll_interval_seconds":  intProp(30, 86400, "How often each connection's orders are pulled (webhooks make it near real time; polling is the safety net)."),
			"payouts_poll_interval_minutes": intProp(15, 10080, "How often payouts / settlements are pulled into books."),
			"inventory_debounce_seconds":    intProp(0, 600, "Stock changes are batched for this long before the push to every channel."),
			"inventory_reconcile_minutes":   intProp(5, 1440, "Full inventory comparison per connection (pushes only what drifted)."),
			"default_buffer":                intProp(0, 100000, "Units held back from every channel by default (a connection's or a listing's buffer overrides it)."),
			"auto_pause_on_oversell": map[string]any{"type": "boolean",
				"description": "When an imported order cannot be reserved (or a push keeps failing), pause the product's listings on every channel and alert the owner."},
			"max_push_per_minute":           intProp(1, 10000, "Inventory updates sent to one connection per minute at most (the rest wait for the next batch)."),
			"push_failures_before_guard":    intProp(1, 100, "Consecutive failed pushes of a listing before the oversell guard pauses the product everywhere."),
			"webhook_replay_window_seconds": intProp(30, 86400, "Signed webhooks older (or newer) than this are refused (replay protection)."),
			"webhook_body_retention_hours":  intProp(0, 720, "Raw webhook bodies are deleted once processed and in any case after this many hours."),
			"run_retention_days":            intProp(1, 365, "Sync runs and processed webhook rows older than this are pruned."),
			"failures_before_error":         intProp(3, 1000, "Consecutive failed syncs before a connection is marked error (owner alerted)."),
			"token_refresh_skew_minutes":    intProp(1, 1440, "Expiring access tokens are refreshed this long before they expire."),
			"callback_base_url": map[string]any{"type": "string", "pattern": `^https?://[^\s/]+$`, "maxLength": 200,
				"description": "Public origin serving owletly-core's /public routes: the OAuth redirect URI is <origin>/public/v1/connect/oauth/callback (register it with each platform). Operator-only."},
			"console_url": map[string]any{"type": "string", "pattern": `^https?://[^\s]+$`, "maxLength": 300,
				"description": "Where the owner lands after connecting (the console's Apps & channels page). Operator-only."},
			"simulator_auto_order_minutes": intProp(0, 1440, "Simulator mode only: a simulated buyer places an order on every simulated connection this often (0 = off)."),
			"accounts": map[string]any{"type": "object", "additionalProperties": false,
				"description": "Books accounts of channel payouts (the clearing account is per connection, 1158.<id>).",
				"properties": map[string]any{"bank": code("Bank account payouts land in"), "fees": code("Platform fees expense"),
					"shipping": code("Shipping fees the channel charged"), "refunds": code("Refunds the channel paid back to buyers"),
					"other_income": code("Positive payout adjustments"), "misc_expense": code("Negative payout adjustments")}},
		},
	}
}

func (s *service) settings(ctx context.Context, tid uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tid, ModuleID, &cfg); err != nil {
		return cfg, err
	}
	if cfg.OrdersPollSeconds <= 0 {
		cfg.OrdersPollSeconds = 300
	}
	if cfg.PayoutsPollMinutes <= 0 {
		cfg.PayoutsPollMinutes = 360
	}
	if cfg.InventoryReconcileMinutes <= 0 {
		cfg.InventoryReconcileMinutes = 30
	}
	if cfg.MaxPushPerMinute <= 0 {
		cfg.MaxPushPerMinute = 120
	}
	if cfg.PushFailuresBeforeGuard <= 0 {
		cfg.PushFailuresBeforeGuard = 5
	}
	if cfg.FailuresBeforeError <= 0 {
		cfg.FailuresBeforeError = 20
	}
	if cfg.TokenRefreshSkewMinutes <= 0 {
		cfg.TokenRefreshSkewMinutes = 10
	}
	if cfg.RunRetentionDays <= 0 {
		cfg.RunRetentionDays = 30
	}
	if cfg.Accounts.Bank == "" {
		cfg.Accounts.Bank = "1110"
	}
	if cfg.Accounts.Fees == "" {
		cfg.Accounts.Fees = "6330"
	}
	if cfg.Accounts.Shipping == "" {
		cfg.Accounts.Shipping = "6110"
	}
	if cfg.Accounts.Refunds == "" {
		cfg.Accounts.Refunds = "2320"
	}
	if cfg.Accounts.Other == "" {
		cfg.Accounts.Other = "4910"
	}
	if cfg.Accounts.Misc == "" {
		cfg.Accounts.Misc = "6900"
	}
	return cfg, nil
}

func (cfg Settings) replayWindow() time.Duration {
	if cfg.WebhookReplayWindowSeconds <= 0 {
		return 300 * time.Second
	}
	return time.Duration(cfg.WebhookReplayWindowSeconds) * time.Second
}

func (cfg Settings) debounce() time.Duration {
	return time.Duration(max(cfg.InventoryDebounceSeconds, 0)) * time.Second
}
