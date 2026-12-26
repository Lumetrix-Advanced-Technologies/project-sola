package connect

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Permissions.
const (
	PermRead   = "connect.read"   // see connections, links, runs, imported orders, payouts, alerts (every role: viewer reads)
	PermManage = "connect.manage" // connect / disconnect, settings, links, publish, sync now, sourcing (owner, admin)
)

// Actions (ops).
const (
	ActionResync         = "connect.resync_connection"
	ActionReplayWebhook  = "connect.replay_webhook"
	ActionRebuildPush    = "connect.rebuild_inventory_push"
	ActionDisconnect     = "connect.disconnect_connection"
	ActionKillConnection = "connect.kill_connection"
	ActionSetAppExtras   = "connect.set_app_extras"
	ActionRewrapSecrets  = "connect.rewrap_secrets"
	ActionEnsureWebhooks = "connect.ensure_webhooks"
)

// Jobs (SKIP LOCKED queue; the kill switch of module connect pauses every one of them).
const (
	JobTick            = "connect.tick"
	JobPullOrders      = "connect.pull_orders"
	JobPushInventory   = "connect.push_inventory"
	JobPullCatalog     = "connect.pull_catalog"
	JobPushCatalog     = "connect.push_catalog"
	JobPullPayouts     = "connect.pull_payouts"
	JobProcessWebhook  = "connect.process_webhook"
	JobPushFulfillment = "connect.push_fulfillment"
	JobRefreshToken    = "connect.refresh_token"
	JobRetryImports    = "connect.retry_imports"
	JobEnsureWebhooks  = "connect.ensure_webhooks"
	JobPrivacy         = "connect.privacy_request"
	JobReadyToShip     = "connect.ready_to_ship"
	JobPlaceSourcing   = "connect.place_sourcing_order"
	JobTrackSourcing   = "connect.track_sourcing_order"
	// JobCatchUp retries a connection's due work the tick found: fulfillments owed to the channel, sourcing orders
	// not placed yet (payload {connection_id, kind}).
	JobCatchUp = "connect.catch_up"
)

// ConnectionStatus is one of the connection statuses below.
type ConnectionStatus = string

// Connection statuses.
const (
	StatusActive       ConnectionStatus = "active"
	StatusPaused       ConnectionStatus = "paused" // by the owner (or the platform flag / ops kill switch stops sync without changing it)
	StatusError        ConnectionStatus = "error"  // reconnect needed, or too many consecutive failures
	StatusDisconnected ConnectionStatus = "disconnected"
)

// LinkStatus is one of the link statuses and match methods below.
type LinkStatus = string

// Link statuses and match methods.
const (
	LinkLinked    LinkStatus = "linked"
	LinkProposed  LinkStatus = "proposed" // a title match the owner confirms
	LinkUnmatched LinkStatus = "unmatched"
	LinkIgnored   LinkStatus = "ignored"

	MatchSKU       = "sku"
	MatchBarcode   = "barcode"
	MatchTitle     = "title"
	MatchManual    = "manual"
	MatchPublished = "published"
	MatchCreated   = "created"
)

// Sync run kinds / triggers / statuses.
const (
	RunOrders      = "orders_pull"
	RunInventory   = "inventory_push"
	RunCatalogPull = "catalog_pull"
	RunCatalogPush = "catalog_push"
	RunPayouts     = "payouts_pull"
	RunWebhook     = "webhook"
	RunFulfillment = "fulfillment_push"
	RunRefresh     = "token_refresh"

	TriggerSchedule = "schedule"
	TriggerWebhook  = "webhook"
	TriggerEvent    = "event"
	TriggerManual   = "manual"
	TriggerOps      = "ops"
	TriggerConnect  = "connect"
)

// CatalogSource is one of the catalog sources (who leads catalog data for a connection, ADR-0025 §2) below.
type CatalogSource = string

// Catalog sources (who leads catalog data for a connection, ADR-0025 §2).
const (
	CatalogOwletly CatalogSource = "owletly"
	CatalogChannel CatalogSource = "channel"
)

// Connection is the API view of a connection (never carries a token).
type Connection struct {
	ID                  uuid.UUID                 `json:"id"`
	Platform            commerce.Platform         `json:"platform"`
	PlatformName        string                    `json:"platform_name"`
	Mode                contracts.IntegrationMode `json:"mode"`
	Status              ConnectionStatus          `json:"status"`
	DisplayName         string                    `json:"display_name"`
	ExternalAccountID   string                    `json:"external_account_id"`
	ExternalAccountName string                    `json:"external_account_name"`
	ShopDomain          string                    `json:"shop_domain,omitempty"`
	Currency            string                    `json:"currency,omitempty"`
	Capabilities        []string                  `json:"capabilities" ts:"Capability[]"`
	Settings            ConnSettings              `json:"settings"`
	ClearingAccountCode string                    `json:"clearing_account_code,omitempty"`
	APIVersion          string                    `json:"api_version"`
	PauseReason         string                    `json:"pause_reason,omitempty"`
	OpsKilled           bool                      `json:"ops_killed"`
	OpsKilledReason     string                    `json:"ops_killed_reason,omitempty"`
	LastSuccessAt       *time.Time                `json:"last_success_at,omitempty"`
	LastErrorCode       string                    `json:"last_error_code,omitempty"`
	LastError           string                    `json:"last_error,omitempty"`
	LastErrorAt         *time.Time                `json:"last_error_at,omitempty"`
	ConsecutiveFailures int                       `json:"consecutive_failures"`
	RateLimitedUntil    *time.Time                `json:"rate_limited_until,omitempty"`
	NextOrdersPollAt    *time.Time                `json:"next_orders_poll_at,omitempty"`
	NextPayoutsPollAt   *time.Time                `json:"next_payouts_poll_at,omitempty"`
	NextReconcileAt     *time.Time                `json:"next_reconcile_at,omitempty"`
	ConnectedBy         string                    `json:"connected_by,omitempty"`
	ConnectedAt         time.Time                 `json:"connected_at"`
	DisconnectedAt      *time.Time                `json:"disconnected_at,omitempty"`
	CreatedAt           time.Time                 `json:"created_at"`
	UpdatedAt           time.Time                 `json:"updated_at"`
	Version             int                       `json:"version"`
	// CredentialKind: oauth (consent flow) | api_key (a pasted account API key, Profile.APIKeyPaste).
	CredentialKind string `json:"credential_kind" ts:"'api_key' | 'oauth'"`
	// WebhooksURL is where the platform was last told to deliver webhooks (WebhookRegistrar platforms).
	WebhooksURL   string          `json:"webhooks_url,omitempty"`
	WebhooksAt    *time.Time      `json:"webhooks_at,omitempty"`
	WebhooksError string          `json:"webhooks_error,omitempty"`
	Credentials   *CredentialView `json:"credentials,omitempty"`
	Health        *Health         `json:"health,omitempty"`
	// ReconnectedAt: the last in-place reconnect (POST /connections/{id}/reconnect renewed the credentials).
	ReconnectedAt *time.Time `json:"reconnected_at,omitempty"`
	// PrivacyReview is set while an operator has to review the connection for a privacy request (a Meta data
	// deletion request of the Facebook user who connected a Meta catalog).
	PrivacyReview *PrivacyReview `json:"privacy_review,omitempty"`
	// AccountMoveUntil (P2n, NEW-35): an operator allowed the next reconnect to sign in to another platform account
	// until then; MovedFromAccount is the account the connection had before the last such move.
	AccountMoveUntil *time.Time `json:"account_move_until,omitempty"`
	MovedFromAccount string     `json:"moved_from_account,omitempty"`
}

// PrivacyReview flags a connection for an operator's privacy review.
type PrivacyReview struct {
	Reason PrivacyReviewReason `json:"reason"` // meta_data_deletion
	Ref    string              `json:"ref"`    // the request's confirmation code
	At     *time.Time          `json:"at,omitempty"`
	// DueAt: the operator decides by then (P2i: meta_deletion_review_days after the request); Overdue: DueAt has
	// passed and no operator has decided yet.
	DueAt   *time.Time `json:"due_at,omitempty"`
	Overdue bool       `json:"overdue" ts:"?"`
	// DisconnectedAt: the catalog was disconnected automatically (P2i, NEW-16); the owner may reconnect it in one click.
	DisconnectedAt *time.Time `json:"disconnected_at,omitempty"`
}

// CredentialView is what anyone ever sees of a connection's credentials.
type CredentialView struct {
	TokenHint   string     `json:"token_hint"` // "••••abcd"
	KeyID       string     `json:"key_id"`     // vault key the token is sealed with
	Scopes      []string   `json:"scopes"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	RefreshedAt *time.Time `json:"refreshed_at,omitempty"`
	Refreshable bool       `json:"refreshable"`
}

// SyncToggles switch each stream of a connection on or off (only streams the platform supports run).
type SyncToggles struct {
	Orders      bool `json:"orders"`
	Inventory   bool `json:"inventory"`
	Catalog     bool `json:"catalog"`
	Payouts     bool `json:"payouts"`
	Fulfillment bool `json:"fulfillment"`
}

// ConnSettings are a connection's own settings (PATCH /v1/connect/connections/{id}).
type ConnSettings struct {
	CatalogSource CatalogSource `json:"catalog_source"` // owletly (default) | channel
	Sync          SyncToggles   `json:"sync"`
	// DefaultBuffer is held back from every listing of this connection (units; a link's buffer_qty overrides it).
	DefaultBuffer int64 `json:"default_buffer"`
	// AutoPauseOnOversell nil = the module setting auto_pause_on_oversell.
	AutoPauseOnOversell *bool `json:"auto_pause_on_oversell,omitempty"`
	// WarehouseID is the owletly warehouse whose stock is pushed (nil = every warehouse).
	WarehouseID *uuid.UUID `json:"warehouse_id,omitempty"`
	// LocationMap maps a channel location id to the owletly warehouse whose stock it shows (empty = one default
	// location showing WarehouseID / every warehouse).
	LocationMap map[string]uuid.UUID `json:"location_map,omitempty"`
	// CreateMissingProducts: a catalog pull with catalog_source channel creates owletly products for channel
	// listings that match nothing (otherwise they wait as unmatched / proposed).
	CreateMissingProducts bool `json:"create_missing_products"`
	// Platform are the connection's platform settings (commerce Profile.Settings: Amazon marketplace_ids / region,
	// Google feed_label / content_language / country, AliExpress ship_to / currency, Daraz country), passed to the
	// adapter as Config.Settings (and the Region one as Config.Region) at the callback and on every call.
	Platform map[string]string `json:"platform,omitempty"`
	// AutoCourierBooking (P2j, NEW-20, D-1077): the merchant's switch for booking its default courier automatically
	// for this connection's merchant-shipped orders (shield's auto-dispatch). Off by default: no courier is booked
	// (or charged) unexpectedly; contracts.ConnectPolicies answers it for shield.
	AutoCourierBooking bool `json:"auto_courier_booking" ts:"?"`
	// DefaultLocationID (P2n, NEW-37, CF-19): the one channel location that is not in LocationMap and still gets
	// stock — the stock of the warehouses no location shows (WarehouseID when set). Never the same quantity twice:
	// it may not be a mapped location, and the warehouse it shows may not be mapped to another location.
	DefaultLocationID string `json:"default_location_id,omitempty"`
	// WithholdSafetyBuffer (P2g, NEW-10): this connection does not get a product's last units — the per-product
	// safety buffer (PUT /v1/connect/products/{id}/safety-buffer) is withheld from it. nil = the platform's default:
	// withheld on channels that report orders by polling only (slower to tell owletly a unit sold).
	WithholdSafetyBuffer *bool `json:"withhold_safety_buffer,omitempty"`
	// AutoOrderSuppliers (P2m, NEW-32, D-1114): trusted suppliers (the offer's supplier as imported into the product
	// attribute "supplier") whose supplier orders are confirmed and placed automatically on the merchant's own
	// AliExpress account when an order is ready for dispatch. The merchant pays the supplier there; owletly never pays
	// a supplier (D-587). Empty = every supplier order waits for the owner's confirmation (as built).
	AutoOrderSuppliers []string `json:"auto_order_suppliers,omitempty"`
}

// region is the value of the profile's Region setting ("" = unset).
func (c ConnSettings) region(p commerce.Profile) string {
	for _, s := range p.Settings {
		if s.Region {
			if v := strings.TrimSpace(c.Platform[s.Key]); v != "" {
				return v
			}
		}
	}
	return ""
}

func defaultConnSettings(p commerce.Profile, defaultBuffer int64) ConnSettings {
	return ConnSettings{CatalogSource: CatalogOwletly, DefaultBuffer: defaultBuffer,
		Sync: SyncToggles{Orders: p.Has(commerce.CapOrdersRead), Inventory: p.Has(commerce.CapInventoryWrite),
			Catalog: p.Has(commerce.CapCatalogWrite) || p.Has(commerce.CapCatalogRead), Payouts: p.Has(commerce.CapPayoutsRead),
			Fulfillment: p.Has(commerce.CapFulfillmentWrite)}}
}

// SettingsPatch edits a connection's settings (every field optional).
type SettingsPatch struct {
	DisplayName           *string               `json:"display_name,omitempty"`
	CatalogSource         *string               `json:"catalog_source,omitempty" ts:"'channel' | 'owletly'"`
	Sync                  *SyncToggles          `json:"sync,omitempty"`
	DefaultBuffer         *int64                `json:"default_buffer,omitempty"`
	AutoPauseOnOversell   *bool                 `json:"auto_pause_on_oversell,omitempty"`
	ClearAutoPause        bool                  `json:"clear_auto_pause_on_oversell,omitempty"`
	WarehouseID           *uuid.UUID            `json:"warehouse_id,omitempty"`
	ClearWarehouse        bool                  `json:"clear_warehouse,omitempty"`
	LocationMap           *map[string]uuid.UUID `json:"location_map,omitempty"`
	CreateMissingProducts *bool                 `json:"create_missing_products,omitempty"`
	// Platform sets platform settings (Profile.Settings keys; "" removes one).
	Platform *map[string]string `json:"platform,omitempty"`
	// P2 (2026-12-07): see ConnSettings.
	AutoCourierBooking   *bool     `json:"auto_courier_booking,omitempty"`
	DefaultLocationID    *string   `json:"default_location_id,omitempty"` // "" clears it
	WithholdSafetyBuffer *bool     `json:"withhold_safety_buffer,omitempty"`
	ClearWithhold        bool      `json:"clear_withhold_safety_buffer,omitempty"`
	AutoOrderSuppliers   *[]string `json:"auto_order_suppliers,omitempty"`
	Version              *int      `json:"version,omitempty"`
}

// apply returns the patched settings or a validation error.
func (p SettingsPatch) apply(cur ConnSettings, prof commerce.Profile) (ConnSettings, error) {
	var fes []apperr.FieldError
	out := cur
	if p.CatalogSource != nil {
		switch *p.CatalogSource {
		case CatalogOwletly, CatalogChannel:
			out.CatalogSource = *p.CatalogSource
		default:
			fes = append(fes, apperr.Field("catalog_source", "invalid", "owletly or channel"))
		}
		if *p.CatalogSource == CatalogChannel && !prof.Has(commerce.CapCatalogRead) {
			fes = append(fes, apperr.Field("catalog_source", "unsupported", prof.Name+" cannot share its catalog"))
		}
	}
	if p.Sync != nil {
		s := *p.Sync
		type tog struct {
			on   bool
			cap  commerce.Capability
			name string
		}
		for _, t := range []tog{{s.Orders, commerce.CapOrdersRead, "orders"}, {s.Inventory, commerce.CapInventoryWrite, "inventory"},
			{s.Payouts, commerce.CapPayoutsRead, "payouts"}, {s.Fulfillment, commerce.CapFulfillmentWrite, "fulfillment"}} {
			if t.on && !prof.Has(t.cap) {
				fes = append(fes, apperr.Field("sync."+t.name, "unsupported", fmt.Sprintf("%s has no %s", prof.Name, t.cap)))
			}
		}
		if s.Catalog && !prof.Has(commerce.CapCatalogRead) && !prof.Has(commerce.CapCatalogWrite) {
			fes = append(fes, apperr.Field("sync.catalog", "unsupported", prof.Name+" has no catalog"))
		}
		out.Sync = s
	}
	if p.DefaultBuffer != nil {
		if *p.DefaultBuffer < 0 || *p.DefaultBuffer > 100000 {
			fes = append(fes, apperr.Field("default_buffer", "out_of_range", "0 to 100000 units"))
		}
		out.DefaultBuffer = *p.DefaultBuffer
	}
	if p.ClearAutoPause {
		out.AutoPauseOnOversell = nil
	} else if p.AutoPauseOnOversell != nil {
		v := *p.AutoPauseOnOversell
		out.AutoPauseOnOversell = &v
	}
	if p.ClearWarehouse {
		out.WarehouseID = nil
	} else if p.WarehouseID != nil {
		w := *p.WarehouseID
		out.WarehouseID = &w
	}
	if p.LocationMap != nil {
		if len(*p.LocationMap) > 50 {
			fes = append(fes, apperr.Field("location_map", "too_many", "at most 50 locations"))
		}
		m := map[string]uuid.UUID{}
		for k, v := range *p.LocationMap {
			k = strings.TrimSpace(k)
			if k == "" || len(k) > 200 || v == uuid.Nil {
				fes = append(fes, apperr.Field("location_map", "invalid", "channel location id → warehouse id"))
				continue
			}
			m[k] = v
		}
		out.LocationMap = m
	}
	if p.CreateMissingProducts != nil {
		out.CreateMissingProducts = *p.CreateMissingProducts
	}
	if p.Platform != nil {
		m := map[string]string{}
		for k, v := range cur.Platform {
			m[k] = v
		}
		for k, v := range *p.Platform {
			spec, ok := prof.SettingSpecOf(k)
			if !ok {
				fes = append(fes, apperr.Field("platform."+k, "unknown", prof.Name+" has no setting "+cleanCode(k)))
				continue
			}
			v = strings.TrimSpace(v)
			if err := spec.Validate(v); err != nil {
				fes = append(fes, apperr.Field("platform."+k, "invalid", err.Error()))
				continue
			}
			if v == "" {
				delete(m, k)
			} else {
				m[k] = v
			}
		}
		out.Platform = m
		if len(m) == 0 {
			out.Platform = nil
		}
	}
	if p.AutoCourierBooking != nil {
		out.AutoCourierBooking = *p.AutoCourierBooking
	}
	if p.DefaultLocationID != nil {
		v := strings.TrimSpace(*p.DefaultLocationID)
		if len(v) > 200 {
			fes = append(fes, apperr.Field("default_location_id", "invalid", "a channel location id"))
		}
		out.DefaultLocationID = v
	}
	if p.ClearWithhold {
		out.WithholdSafetyBuffer = nil
	} else if p.WithholdSafetyBuffer != nil {
		v := *p.WithholdSafetyBuffer
		out.WithholdSafetyBuffer = &v
	}
	if p.AutoOrderSuppliers != nil {
		if !prof.Has(commerce.CapSourcing) {
			fes = append(fes, apperr.Field("auto_order_suppliers", "unsupported", prof.Name+" has no supplier orders"))
		}
		seen := map[string]bool{}
		var list []string
		for _, v := range *p.AutoOrderSuppliers {
			v = cleanText(v, 80)
			if v == "" || seen[v] {
				continue
			}
			seen[v] = true
			list = append(list, v)
		}
		if len(list) > 50 {
			fes = append(fes, apperr.Field("auto_order_suppliers", "too_many", "at most 50 trusted suppliers"))
		}
		out.AutoOrderSuppliers = list
	}
	if p.LocationMap != nil || p.DefaultLocationID != nil || p.WarehouseID != nil || p.ClearWarehouse {
		fes = append(fes, out.locationConflicts()...)
	}
	if len(fes) > 0 {
		return cur, apperr.Invalid("invalid connection settings", fes...)
	}
	return out, nil
}

// locationConflicts refuses a location set-up that would show one quantity at two channel locations (CF-19: the
// channel adds them up and oversells): a warehouse mapped to two locations, a default location that is also mapped,
// or a default location showing a warehouse another location already shows.
func (c ConnSettings) locationConflicts() []apperr.FieldError {
	var fes []apperr.FieldError
	byWarehouse := map[uuid.UUID]string{}
	for loc, wh := range c.LocationMap {
		if other, dup := byWarehouse[wh]; dup {
			a, b := min(loc, other), max(loc, other)
			fes = append(fes, apperr.Field("location_map", "duplicate_warehouse",
				"one warehouse is shown at two channel locations ("+a+", "+b+"): the channel would add them up and oversell"))
			continue
		}
		byWarehouse[wh] = loc
	}
	if c.DefaultLocationID == "" {
		return fes
	}
	if _, mapped := c.LocationMap[c.DefaultLocationID]; mapped {
		fes = append(fes, apperr.Field("default_location_id", "mapped", "the default location is already mapped to a warehouse"))
	}
	if c.WarehouseID != nil {
		if loc, shown := byWarehouse[*c.WarehouseID]; shown {
			fes = append(fes, apperr.Field("default_location_id", "duplicate_warehouse",
				"the default warehouse is already shown at location "+loc+": the channel would add them up and oversell"))
		}
	}
	return fes
}

// Health is a connection's sync health (console + ops).
type Health struct {
	Status              string     `json:"status" ts:"HealthStatus"` // ok | degraded | down | paused
	LastSuccessAt       *time.Time `json:"last_success_at,omitempty"`
	LagSeconds          *int64     `json:"lag_seconds,omitempty"` // since the last successful sync
	Runs24h             int        `json:"runs_24h"`
	Failed24h           int        `json:"failed_24h"`
	ErrorRate           float64    `json:"error_rate"` // failed / runs over 24 h
	ConsecutiveFailures int        `json:"consecutive_failures"`
	RateLimited         bool       `json:"rate_limited"`
	RateLimitedUntil    *time.Time `json:"rate_limited_until,omitempty"`
	DirtyLinks          int        `json:"dirty_links"`
	DeadWebhooks        int        `json:"dead_webhooks"`
	OpenAlerts          int        `json:"open_alerts"`
	APIVersion          string     `json:"api_version"`
	// Exact counts of the connection's orders needing attention (2026-12-05 review: the console counted the first
	// page): imports that failed (not dismissed), shipments owed to the channel and not pushed yet (fulfillment_due)
	// of which fulfillment_errors carry an error, and ready-to-ship requests queued for the channel.
	FailedImports     int `json:"failed_imports" ts:"?"`
	FulfillmentsDue   int `json:"fulfillments_due" ts:"?"`
	FulfillmentErrors int `json:"fulfillment_errors" ts:"?"`
	RTSPending        int `json:"rts_pending" ts:"?"`
}

// Link is a listing link (API view).
type Link struct {
	ID                 uuid.UUID  `json:"id"`
	ConnectionID       uuid.UUID  `json:"connection_id"`
	ExternalListingID  string     `json:"external_listing_id"`
	ExternalVariantID  string     `json:"external_variant_id"`
	InventoryItemID    string     `json:"inventory_item_id,omitempty"`
	ExternalSKU        string     `json:"external_sku,omitempty"`
	ExternalBarcode    string     `json:"external_barcode,omitempty"`
	ExternalTitle      string     `json:"external_title"`
	ExternalPriceMinor *int64     `json:"external_price_minor,omitempty"`
	Currency           string     `json:"currency,omitempty"`
	ChannelStatus      string     `json:"channel_status,omitempty"`
	ProductID          *uuid.UUID `json:"product_id,omitempty"`
	Status             LinkStatus `json:"status"`
	MatchMethod        string     `json:"match_method,omitempty" ts:"'' | 'barcode' | 'created' | 'manual' | 'published' | 'sku' | 'title'"`
	BufferQty          *qty.Qty   `json:"buffer_qty,omitempty"`
	MaxQty             *qty.Qty   `json:"max_qty,omitempty"`
	Paused             bool       `json:"paused"`
	PausedReason       string     `json:"paused_reason,omitempty"`
	PausedAt           *time.Time `json:"paused_at,omitempty"`
	PushDirty          bool       `json:"push_dirty"`
	LastPushedQty      *qty.Qty   `json:"last_pushed_qty,omitempty"`
	LastPushedAt       *time.Time `json:"last_pushed_at,omitempty"`
	LastPushError      string     `json:"last_push_error,omitempty"`
	PushFailures       int        `json:"push_failures"`
	// ChannelHeld: the channel holds this listing's stock (Amazon FBA, Daraz FBD): owletly never pushes to it.
	ChannelHeld bool `json:"channel_held"`
	// ChannelQty (P2l, NEW-23): the stock the channel holds for a channel-held listing — owletly's separate count,
	// apart from the merchant's own stock (source channel: read from the channel; order: lowered by an imported order;
	// owner: corrected by hand, audited).
	ChannelQty       *qty.Qty   `json:"channel_qty,omitempty"`
	ChannelQtyAt     *time.Time `json:"channel_qty_at,omitempty"`
	ChannelQtySource string     `json:"channel_qty_source,omitempty" ts:"'' | 'channel' | 'order' | 'owner'"`
	// Issues are the channel's review findings (Google / Meta disapprovals) from the last publish or catalog pull.
	Issues    []commerce.ListingIssue `json:"issues"`
	IssuesAt  *time.Time              `json:"issues_at,omitempty"`
	CreatedAt time.Time               `json:"created_at"`
	UpdatedAt time.Time               `json:"updated_at"`
}

// LinkPatch edits a link.
type LinkPatch struct {
	BufferQty   *qty.Qty   `json:"buffer_qty,omitempty" ts:"string"`
	ClearBuffer bool       `json:"clear_buffer,omitempty"`
	MaxQty      *qty.Qty   `json:"max_qty,omitempty" ts:"string"`
	ClearMax    bool       `json:"clear_max,omitempty"`
	Paused      *bool      `json:"paused,omitempty"`
	ProductID   *uuid.UUID `json:"product_id,omitempty"` // relink (manual match)
	Unlink      bool       `json:"unlink,omitempty"`
	// ChannelHeld marks (or clears) a listing whose stock the channel holds: no push while set.
	ChannelHeld *bool `json:"channel_held,omitempty"`
}

// pushQty is what a link shows on the channel: available − buffer, capped by max, never negative, whole units;
// 0 while paused.
func pushQty(available qty.Qty, buffer qty.Qty, max *qty.Qty, paused bool) int64 {
	if paused {
		return 0
	}
	v := available.Sub(buffer)
	if max != nil && v > *max {
		v = *max
	}
	if v.Raw() <= 0 {
		return 0
	}
	return v.Whole()
}

// SyncRun is one sync run.
type SyncRun struct {
	ID           uuid.UUID       `json:"id"`
	ConnectionID uuid.UUID       `json:"connection_id"`
	Kind         string          `json:"kind" ts:"RunKind"`
	Trigger      string          `json:"trigger" ts:"'connect' | 'event' | 'manual' | 'ops' | 'schedule' | 'webhook'"`
	Status       string          `json:"status" ts:"RunStatus"`
	ItemsOK      int             `json:"items_ok"`
	ItemsFailed  int             `json:"items_failed"`
	ErrorCode    string          `json:"error_code,omitempty"`
	Error        string          `json:"error,omitempty"`
	Detail       json.RawMessage `json:"detail,omitempty" ts:"Record<string, unknown> & { item_errors?: RunItemError[] }"`
	StartedAt    time.Time       `json:"started_at"`
	FinishedAt   *time.Time      `json:"finished_at,omitempty"`
}

// OrderLink is a channel order connect has seen.
type OrderLink struct {
	ID                  uuid.UUID  `json:"id"`
	ConnectionID        uuid.UUID  `json:"connection_id"`
	ExternalOrderID     string     `json:"external_order_id"`
	ExternalNumber      string     `json:"external_number,omitempty"`
	OrderID             *uuid.UUID `json:"order_id,omitempty"`
	State               string     `json:"state" ts:"OrderLinkState"` // imported | failed | skipped
	ExternalStatus      string     `json:"external_status"`
	PaymentStatus       string     `json:"payment_status"`
	PlatformCollected   bool       `json:"platform_collected"`
	FulfilledByChannel  bool       `json:"fulfilled_by_channel"`
	TotalMinor          int64      `json:"total_minor"`
	Currency            string     `json:"currency,omitempty"`
	PaymentRecorded     bool       `json:"payment_recorded"`
	FulfillmentPushedAt *time.Time `json:"fulfillment_pushed_at,omitempty"`
	ImportError         string     `json:"import_error,omitempty"`
	Attempts            int        `json:"attempts"`
	PlacedAt            *time.Time `json:"placed_at,omitempty"`
	LastSyncedAt        time.Time  `json:"last_synced_at"`
	CreatedAt           time.Time  `json:"created_at"`
	// Run 2 (2026-12-04): how the channel collected the money, its tax and fee, settlement (clearing), the channel's
	// own shipment, why an order was not imported (history policy).
	PaymentMethod   string     `json:"payment_method,omitempty"`
	TaxMinor        int64      `json:"tax_minor"`
	FeeMinor        int64      `json:"fee_minor"`
	FeeEntryID      *uuid.UUID `json:"fee_entry_id,omitempty"`
	CollectedAt     *time.Time `json:"collected_at,omitempty"`
	SettledPayoutID *uuid.UUID `json:"settled_payout_id,omitempty"`
	SettledAt       *time.Time `json:"settled_at,omitempty"`
	Settlement      string     `json:"settlement,omitempty" ts:"'manual' | 'payout'"` // payout | manual
	ChannelCarrier  string     `json:"channel_carrier,omitempty"`
	ChannelTracking string     `json:"channel_tracking,omitempty"`
	ChannelLabelRef string     `json:"channel_label_ref,omitempty"`
	RTSAt           *time.Time `json:"rts_at,omitempty"`
	SkipReason      string     `json:"skip_reason,omitempty"`
	// Dismissed (run 4): a failed import the owner or ops gave up on (state skipped, skip_reason dismissed).
	DismissedBy     string     `json:"dismissed_by,omitempty"`
	DismissedReason string     `json:"dismissed_reason,omitempty"`
	DismissedAt     *time.Time `json:"dismissed_at,omitempty"`
	// DismissRequested (P2n, NEW-33): the owner asked to dismiss an import the channel may already have paid out;
	// an operator decides (connect.dismiss_import).
	DismissRequestedAt   *time.Time `json:"dismiss_requested_at,omitempty"`
	DismissRequestedBy   string     `json:"dismiss_requested_by,omitempty"`
	DismissRequestReason string     `json:"dismiss_request_reason,omitempty"`
	// Run 5 (2026-12-05 review): the reference the channel's money is booked under (per connection), when its refund
	// was booked, the last failed status sync (pulled again until it succeeds), the fulfillment owletly owes the
	// channel (due until pushed; retried by the tick), when buyer data was removed by the marketplace retention
	// policy, and a ready-to-ship request waiting for the channel.
	PaymentRef         string     `json:"-"`
	RefundRecordedAt   *time.Time `json:"refund_recorded_at,omitempty"`
	StatusSyncError    string     `json:"status_sync_error,omitempty"`
	StatusSyncFailedAt *time.Time `json:"status_sync_failed_at,omitempty"`
	FulfillmentDueAt   *time.Time `json:"fulfillment_due_at,omitempty"`
	FulfillmentError   string     `json:"fulfillment_error,omitempty"`
	PIIRedactedAt      *time.Time `json:"pii_redacted_at,omitempty"`
	RTSRequestedAt     *time.Time `json:"rts_requested_at,omitempty"`
	RTSError           string     `json:"rts_error,omitempty"`
	// ReducedMinor (2026-12-05 review): what the channel took off the order after import (items it cancelled, partial
	// refunds) that connect applied — the sales order or its invoice lowered and the channel payment refunded by it.
	// The channel still owes total_minor − fee_minor − reduced_minor.
	ReducedMinor int64 `json:"reduced_minor" ts:"?"`
	// ChannelRemittedTaxMinor (2026-12-05): tax the channel charged the buyer and collects and remits itself (Amazon
	// marketplace facilitator), in Currency. The order was imported net of it and untaxed, so it is in neither
	// total_minor nor tax_minor (sales source.marketplace.channel_remitted_tax_minor records it too); 0 otherwise.
	ChannelRemittedTaxMinor int64 `json:"channel_remitted_tax_minor" ts:"?"`
	// 2026-12-05 review (reliability): when the fulfillment owed to the channel is tried again (nil = not by itself:
	// the owner fixes the refusal in fulfillment_error), when the channel order reached a final status (the
	// marketplace buyer-data retention counts from it), and RTSPending — a ready-to-ship request queued for the
	// channel (rts_requested_at set, not ready to ship yet; rts_error says why it is waiting or failed).
	FulfillmentRetryAt *time.Time `json:"fulfillment_retry_at,omitempty"`
	ClosedAt           *time.Time `json:"closed_at,omitempty"`
	RTSPending         bool       `json:"rts_pending" ts:"?"`
}

// Alert is an oversell alert.
type Alert struct {
	ID           uuid.UUID  `json:"id"`
	ProductID    uuid.UUID  `json:"product_id"`
	ConnectionID *uuid.UUID `json:"connection_id,omitempty"`
	OrderID      *uuid.UUID `json:"order_id,omitempty"`
	Source       string     `json:"source" ts:"'import' | 'push' | 'push_failed'"` // import (oversell) | push (repeated failures) | push_failed (refused for good)
	LinkID       *uuid.UUID `json:"link_id,omitempty"`
	Detail       string     `json:"detail"`
	LinksPaused  int        `json:"links_paused"`
	Status       string     `json:"status" ts:"'open' | 'resolved'"`
	CreatedAt    time.Time  `json:"created_at"`
	ResolvedAt   *time.Time `json:"resolved_at,omitempty"`
	ResolvedBy   string     `json:"resolved_by,omitempty"`
}

// Payout is a channel payout and its books posting.
type Payout struct {
	ID               uuid.UUID  `json:"id"`
	ConnectionID     uuid.UUID  `json:"connection_id"`
	ExternalPayoutID string     `json:"external_payout_id"`
	Status           string     `json:"status"`
	Currency         string     `json:"currency"`
	GrossMinor       int64      `json:"gross_minor"`
	FeesMinor        int64      `json:"fees_minor"`
	ShippingMinor    int64      `json:"shipping_minor"`
	RefundsMinor     int64      `json:"refunds_minor"`
	AdjustmentsMinor int64      `json:"adjustments_minor"`
	NetMinor         int64      `json:"net_minor"`
	PaidAt           *time.Time `json:"paid_at,omitempty"`
	PostingStatus    string     `json:"posting_status" ts:"'failed' | 'pending' | 'posted' | 'reversed'"` // pending (not final / not booked yet) | posted | failed | reversed
	PostingError     string     `json:"posting_error,omitempty"`
	JournalEntryID   *uuid.UUID `json:"journal_entry_id,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	// PostingVersion counts the postings (a changed payout is reversed and posted again); ReversalEntryIDs are the
	// reversals; PrebookedFeesMinor are order fees booked per order and netted out of this payout.
	PostingVersion     int          `json:"posting_version"`
	ReversalEntryIDs   []uuid.UUID  `json:"reversal_entry_ids,omitempty"`
	PrebookedFeesMinor int64        `json:"prebooked_fees_minor"`
	LinesCount         int          `json:"lines_count"`
	Lines              []PayoutLine `json:"lines,omitempty"`
	postedFingerprint  string       // status + amounts of the posted version
}

// PayoutLine is one settlement line of a payout (matched to orders by external order id).
type PayoutLine struct {
	LineNo          int                 `json:"line_no"`
	Type            commerce.PayoutType `json:"type"`
	ExternalOrderID string              `json:"external_order_id,omitempty"`
	AmountMinor     int64               `json:"amount_minor"`
	Description     string              `json:"description,omitempty"`
}

// fingerprint identifies a payout version: what a posting was made from.
func (p Payout) fingerprint() string {
	return fmt.Sprintf("%s:%d:%d:%d:%d:%d:%d", p.Status, p.GrossMinor, p.FeesMinor, p.ShippingMinor, p.RefundsMinor, p.AdjustmentsMinor, p.NetMinor)
}

// final reports whether the payout reached the merchant (only final payouts are booked).
func (p Payout) final() bool { return p.Status == commerce.PayoutPaidOut }

// WebhookRow is a webhook inbox row (API / ops view; the body is never returned).
type WebhookRow struct {
	ID           uuid.UUID         `json:"id"`
	ConnectionID uuid.UUID         `json:"connection_id"`
	Platform     commerce.Platform `json:"platform"`
	EventID      string            `json:"event_id"`
	Topic        string            `json:"topic"`
	ObjectID     string            `json:"object_id,omitempty"`
	Status       string            `json:"status" ts:"WebhookStatus"`
	Attempts     int               `json:"attempts"`
	Error        string            `json:"error,omitempty"`
	BodyRetained bool              `json:"body_retained"`
	ReceivedAt   time.Time         `json:"received_at"`
	ProcessedAt  *time.Time        `json:"processed_at,omitempty"`
}

// PlatformView is a platform in the "Apps & channels" catalog.
type PlatformView struct {
	commerce.Profile
	Enabled       bool                      `json:"enabled"`        // flag connect.<platform>.enabled
	Mode          contracts.IntegrationMode `json:"mode"`           // simulator | live
	LiveAvailable bool                      `json:"live_available"` // a live adapter is registered and owletly's app credentials are set
	Available     bool                      `json:"available"`      // the owner can connect it now
	Reason        string                    `json:"reason,omitempty" ts:"'disabled_by_operations' | 'live_gate_pending'"`
	Connections   int                       `json:"connections"`
}

// StartInput starts a connection (POST /v1/connect/connections).
type StartInput struct {
	Platform    commerce.Platform `json:"platform" ts:"!"`
	ShopDomain  string            `json:"shop_domain,omitempty"`
	DisplayName string            `json:"display_name,omitempty"`
	Region      string            `json:"region,omitempty"`
	ReturnPath  string            `json:"return_path,omitempty"` // console path to land on after the callback ("/apps")
	Settings    *SettingsPatch    `json:"settings,omitempty"`
}

// StartResult is where to send the owner's browser.
type StartResult struct {
	AuthorizeURL string                    `json:"authorize_url"`
	ExpiresAt    time.Time                 `json:"expires_at"`
	Mode         contracts.IntegrationMode `json:"mode"`
	Platform     commerce.Platform         `json:"platform"`
	// ConnectionID / Reconnect: an in-place reconnect of that connection (POST /connections/{id}/reconnect).
	ConnectionID *uuid.UUID `json:"connection_id,omitempty"`
	Reconnect    bool       `json:"reconnect,omitempty"`

	bind bindCookie // the consent-binding cookie the HTTP handler sets on the starting browser (consent.go)
}

func flagKey(platform string) string { return ModuleID + "." + platform + ".enabled" }

// clearingCode is a connection's clearing account code: "1158." + the last 12 hex digits of the connection id (the
// random part of a UUIDv7; its first digits are a timestamp that connections made together share).
func clearingCode(connID uuid.UUID) string {
	h := strings.ReplaceAll(connID.String(), "-", "")
	return "1158." + h[len(h)-12:]
}

var _ = contracts.ChannelMarketplace
