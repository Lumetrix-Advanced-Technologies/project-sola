package connect

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/config"
)

// Settings are the module settings (manifest; operators tune them from owletly ops, per workspace or globally).
type Settings struct {
	OrdersPollSeconds          int    `json:"orders_poll_interval_seconds" min:"30" max:"86400" default:"300" doc:"How often each connection's orders are pulled (webhooks make it near real time; polling is the safety net)."`
	PayoutsPollMinutes         int    `json:"payouts_poll_interval_minutes" min:"15" max:"10080" default:"360" doc:"How often payouts / settlements are pulled into books."`
	InventoryDebounceSeconds   int    `json:"inventory_debounce_seconds" min:"0" max:"600" default:"5" doc:"Stock changes are batched for this long before the push to every channel."`
	InventoryReconcileMinutes  int    `json:"inventory_reconcile_minutes" min:"5" max:"1440" default:"30" doc:"Full inventory comparison per connection (pushes only what drifted)."`
	DefaultBuffer              int64  `json:"default_buffer" min:"0" max:"100000" default:"0" doc:"Units held back from every channel by default (a connection's or a listing's buffer overrides it)."`
	AutoPauseOnOversell        bool   `json:"auto_pause_on_oversell" default:"true" doc:"When an imported order cannot be reserved (or a push keeps failing), pause the product's listings on every channel and alert the owner."`
	MaxPushPerMinute           int    `json:"max_push_per_minute" min:"1" max:"10000" default:"120" doc:"Inventory updates sent to one connection per minute at most (the rest wait for the next batch)."`
	PushFailuresBeforeGuard    int    `json:"push_failures_before_guard" min:"1" max:"100" default:"5" doc:"Consecutive failed pushes of a listing before the oversell guard pauses the product everywhere."`
	WebhookReplayWindowSeconds int    `json:"webhook_replay_window_seconds" min:"30" max:"86400" default:"300" doc:"Signed webhooks older (or newer) than this are refused (replay protection)."`
	WebhookBodyRetentionHours  int    `json:"webhook_body_retention_hours" min:"0" max:"720" default:"24" doc:"Raw webhook bodies are deleted once processed and in any case after this many hours."`
	RunRetentionDays           int    `json:"run_retention_days" min:"1" max:"365" default:"30" doc:"Sync runs and processed webhook rows older than this are pruned."`
	FailuresBeforeError        int    `json:"failures_before_error" min:"3" max:"1000" default:"20" doc:"Consecutive failed syncs before a connection is marked error (owner alerted)."`
	TokenRefreshSkewMinutes    int    `json:"token_refresh_skew_minutes" min:"1" max:"1440" default:"10" doc:"Expiring access tokens are refreshed this long before they expire."`
	CallbackBaseURL            string `json:"callback_base_url" max:"200" pattern:"^https?://[^\\s/]+$" default:"http://localhost:5173" doc:"Public origin serving owletly-core's /public routes: the OAuth redirect URI is <origin>/public/v1/connect/oauth/callback (register it with each platform). Operator-only. A production server left at this default uses the public API origin (OWLETLY_PUBLIC_API_URL)."`
	ConsoleURL                 string `json:"console_url" max:"300" pattern:"^https?://[^\\s]+$" default:"http://localhost:5173/apps" doc:"Where the owner lands after connecting (the console's Apps & channels page). Operator-only. A production server (or one with OWLETLY_CONSOLE_URL set) left at this default uses the console's origin + /apps."`
	SimulatorAutoOrderMinutes  int    `json:"simulator_auto_order_minutes" min:"0" max:"1440" default:"0" doc:"Simulator mode only: a simulated buyer places an order on every simulated connection this often (0 = off)."`
	// P2i (NEW-16): a Meta data deletion request disconnects the person's catalog connections at once (nil = on);
	// off = the operator decides by hand. The operator's review is due this many days after the request.
	MetaDeletionAutoDisconnect *bool `json:"meta_deletion_auto_disconnect,omitempty" default:"true" doc:"When the person who connected a Meta catalog asks Meta to delete their data, disconnect the catalog at once (the owner reconnects it in one click; ops reviews it). Off: ops decides by hand (NEW-16)."`
	MetaDeletionReviewDays     int   `json:"meta_deletion_review_days" min:"1" max:"30" default:"7" doc:"Days an operator has to review a catalog flagged by a Meta data deletion request."`
	// P2k (NEW-22): self-serve WooCommerce connections are confirmed with a one-time code placed in the shop (nil =
	// on). An operator switches it off for a workspace it assists by hand.
	WooCommerceShopCode *bool `json:"woocommerce_shop_code,omitempty" default:"true" doc:"Self-serve WooCommerce connections are confirmed with a one-time code Owletly places in the shop (only its administrators can read it), so nobody can attach someone else's shop. Switch off only for a workspace Owletly's team connects by hand (NEW-22)."`
	// P2g (NEW-10): the last unit. Imports reaching owletly within the tie window are simultaneous; the channel order
	// breaks exact ties; the losing order is cancelled automatically on these channels (owner approval elsewhere).
	LastUnitTieWindowSeconds int      `json:"last_unit_tie_window_seconds" min:"0" max:"3600" default:"120" doc:"Orders for the same last unit that reach Owletly within this many seconds of each other count as simultaneous: the earlier order time on its own channel wins (NEW-10)."`
	LastUnitLookbackHours    int      `json:"last_unit_lookback_hours" min:"1" max:"168" default:"24" doc:"An order that cannot get stock is declined automatically only when another channel's order imported this long before it holds the product (two channels sold the last unit); otherwise the product is paused and the owner decides."`
	LastUnitChannelOrder     []string `json:"last_unit_channel_order" max:"20" unique:"true" elem.pattern:"^[a-z_]{2,40}$" default:"amazon,daraz,shopify,woocommerce,whop" doc:"Fixed channel order that breaks an exact tie for the last unit (first wins). Marketplaces first by default: cancelling a marketplace order can hurt the seller rating, a store order's cancellation does not."`
	LastUnitAutoCancel       []string `json:"last_unit_auto_cancel" max:"20" unique:"true" elem.pattern:"^[a-z_]{2,40}$" default:"shopify,woocommerce" doc:"Channels where the order that lost the last unit is cancelled (and its buyer refunded) automatically: no seller penalty there, and the adapter can cancel (Shopify, WooCommerce). On every other channel (Daraz, Amazon, Whop) the owner approves the cancellation first (CF-18). A listed channel that cannot be cancelled automatically goes back to the owner; Owletly never cancels a paid order only on its side."`
	Accounts                 struct {
		Bank     string `json:"bank" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"1110" doc:"Bank account payouts land in"`
		Fees     string `json:"fees" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"6330" doc:"Platform fees expense"`
		Shipping string `json:"shipping" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"6110" doc:"Shipping fees the channel charged"`
		Refunds  string `json:"refunds" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"2320" doc:"Refunds the channel paid back to buyers"`
		Other    string `json:"other_income" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"4910" doc:"Positive payout adjustments"`
		Misc     string `json:"misc_expense" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"6900" doc:"Negative payout adjustments"`
	} `json:"accounts" doc:"Books accounts of channel payouts (the clearing account is per connection, 1158.<id>)."`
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
	cfg.CallbackBaseURL, cfg.ConsoleURL = publicURLs(cfg.CallbackBaseURL, cfg.ConsoleURL, s.d.Config)
	return cfg, nil
}

// The development defaults of callback_base_url and console_url: the console's Vite dev server, which proxies /public
// and /hooks to owletly-core.
const (
	devCallbackBaseURL = "http://localhost:5173"
	devConsoleURL      = "http://localhost:5173/apps"
)

// publicURLs resolves callback_base_url and console_url (EDGE-7): an operator's value wins, but a setting left at its
// development default on a production server comes from the deployment, like shield's webhook_base_url (BUG-1511) and
// payments' and billing's URLs (BUG-0464). Callbacks, webhooks, the landing page and the Meta app go to owletly-core's
// public API origin (config APIBaseURL); owners land on the console's Apps & channels page (config ConsoleBaseURL +
// /apps), also outside prod once OWLETLY_CONSOLE_URL names the console. Otherwise a fresh install registers localhost
// redirect and webhook URLs with every platform.
func publicURLs(callback, console string, c config.Config) (string, string) {
	if strings.TrimRight(strings.TrimSpace(callback), "/") == devCallbackBaseURL && c.Env == config.EnvProd {
		if u := strings.TrimRight(c.APIBaseURL(), "/"); u != "" {
			callback = u
		}
	}
	if strings.TrimRight(strings.TrimSpace(console), "/") == devConsoleURL && (c.Env == config.EnvProd || c.ConsoleURL != "") {
		console = c.ConsoleBaseURL() + "/apps"
	}
	return callback, console
}

// unreachableURLs names callback_base_url and console_url when they still point at this machine on a production
// deployment (config UnreachableURL): an operator's value left from development. Health reports them.
func (s *service) unreachableURLs(cfg Settings) []string {
	out := []string{}
	for _, u := range [][2]string{{"callback_base_url", cfg.CallbackBaseURL}, {"console_url", cfg.ConsoleURL}} {
		if s.d.Config.UnreachableURL(u[1]) {
			out = append(out, u[0])
		}
	}
	return out
}

// staleConsoleURLs names console_url when an operator's value names another origin than OWLETLY_CONSOLE_URL (config
// StaleConsoleURL): set by hand before the console moved (the old deploy §6.4 step), it still lands owners on the old
// host. The development default never is: it resolves to the console's origin once OWLETLY_CONSOLE_URL is set.
// Health reports it.
func (s *service) staleConsoleURLs(cfg Settings) []string {
	out := []string{}
	if s.d.Config.StaleConsoleURL(cfg.ConsoleURL) {
		out = append(out, "console_url")
	}
	return out
}

func (cfg Settings) lastUnitWindowSeconds() int {
	if cfg.LastUnitTieWindowSeconds < 0 {
		return 0
	}
	return cfg.LastUnitTieWindowSeconds
}

func (cfg Settings) lastUnitLookbackHours() int {
	if cfg.LastUnitLookbackHours <= 0 {
		return 24
	}
	return cfg.LastUnitLookbackHours
}

func (cfg Settings) lastUnitOrder() []string {
	if cfg.LastUnitChannelOrder == nil {
		return []string{"amazon", "daraz", "shopify", "woocommerce", "whop"}
	}
	return cfg.LastUnitChannelOrder
}

func (cfg Settings) lastUnitAutoCancel() []string {
	if cfg.LastUnitAutoCancel == nil {
		return []string{"shopify", "woocommerce"} // the channels whose adapters cancel AND refund (commerce.OrderCanceller)
	}
	return cfg.LastUnitAutoCancel
}

func (cfg Settings) metaReviewDays() int {
	if cfg.MetaDeletionReviewDays <= 0 {
		return 7
	}
	return cfg.MetaDeletionReviewDays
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
