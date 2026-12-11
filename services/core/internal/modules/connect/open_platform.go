package connect

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// owletly as a platform (ADR-0025 §5-§6, D-746): the "one-man army" layer.
//
//   - Outbound webhooks (webhook_out*.go): the owner subscribes HTTPS endpoints to event types from a curated catalog;
//     deliveries run on SKIP LOCKED jobs, signed X-Owletly-Signature: t=<unix>,v1=<hex HMAC-SHA256("t.body")>, retried
//     with exponential backoff, logged, replayable, and the endpoint is auto-disabled after sustained failure (owner
//     notice: the endpoint's status + connect.webhook_endpoint.disabled).
//   - The MCP server at /mcp (mcp*.go): Streamable HTTP, dual-era (2026-07-28 stateless + the 2025 initialize
//     handshake), owletly_sk_ keys with mcp:read / mcp:write scopes; tools call owletly's own REST API in process
//     with the key's identity, so every module's RBAC, kill switches, validation and audit apply unchanged.
//   - The AI listing writer (listing_ai*.go): channel-specific drafts from owletly-brain, reviewed and approved by
//     the owner, published through connect's publish path.
//
// API-key scopes live in identity (scopes.go). Module doc: kb/architecture/open-platform.md.

// Open-platform manifest keys.
const (
	PermWebhookRead   = "connect.webhook.read"
	PermWebhookManage = "connect.webhook.manage"

	FlagOpenWebhooks = "connect.open_platform.webhooks"
	FlagOpenMCP      = "connect.open_platform.mcp"
	FlagListingAI    = "connect.listing_ai"

	ActionReplayDelivery  = "connect.replay_webhook_delivery"
	ActionDisableEndpoint = "connect.disable_webhook_endpoint"

	JobDeliverWebhook = "connect.deliver_webhook"
	JobOpenSweep      = "connect.open_platform_sweep"

	EventWebhookEndpointDisabled = "connect.webhook_endpoint.disabled"
)

// openPlatform holds the open platform's process state.
type openPlatform struct {
	m *Module
	s *service
	d *module.Deps
	// self returns the app's finished router (set by RootRoutes): MCP tools dispatch into the REST API in process.
	self func() http.Handler
	// httpClient builds the client of webhook deliveries (tests replace it).
	httpClient func(timeout time.Duration, allowPrivate bool) *http.Client
}

func (m *Module) openPlatformPermissions() []module.Permission {
	return []module.Permission{
		{Key: PermWebhookRead, Description: "See outbound webhook endpoints, the event catalog and the delivery log"},
		{Key: PermWebhookManage, Description: "Create, change, rotate, disable and delete outbound webhook endpoints, replay and test deliveries"},
	}
}

func openPlatformFlags() []module.FlagSpec {
	return []module.FlagSpec{
		{Key: FlagOpenWebhooks, Default: true, Description: "Outbound webhooks: off = no new deliveries are created and pending ones wait (nothing is lost; they go out when it is switched back on)."},
		{Key: FlagOpenMCP, Default: true, Description: "The MCP server at /mcp for the workspace's AI assistants: off = every MCP request is refused (403 mcp_disabled)."},
		{Key: FlagListingAI, Default: true, Description: "The AI listing writer: off = no drafts are generated and publishing uses the product's own title and description."},
	}
}

func openPlatformEvents() []string { return []string{EventWebhookEndpointDisabled} }

func openPlatformConsumes() []string { return webhookEventTypes() }

// openPlatformSettings adds the open platform's settings (objects open_platform and listing_ai) to the module's.
func openPlatformSettings(spec module.SettingsSpec) module.SettingsSpec {
	props, _ := spec.Schema["properties"].(map[string]any)
	if props == nil {
		return spec
	}
	props["open_platform"] = map[string]any{"type": "object", "additionalProperties": false,
		"description": "Owletly as a platform: outbound webhooks and the MCP server (ADR-0025 §6).",
		"properties": map[string]any{
			"webhook_max_attempts":           intProp(1, 30, "Delivery attempts per event before the delivery is marked failed (it can still be replayed)."),
			"webhook_backoff_base_seconds":   intProp(1, 3600, "Retry delay after the first failed attempt; it doubles with every attempt."),
			"webhook_backoff_max_seconds":    intProp(60, 86400, "Longest delay between two attempts."),
			"webhook_timeout_seconds":        intProp(2, 30, "How long Owletly waits for the endpoint to answer (any 2xx is success)."),
			"webhook_disable_after_failures": intProp(3, 1000, "Consecutive failed attempts (across deliveries) before the endpoint is disabled..."),
			"webhook_disable_after_hours":    intProp(0, 720, "...and only once it has been failing for at least this long (0 = the count alone). The owner is told and can enable it again."),
			"webhook_max_endpoints":          intProp(1, 100, "Endpoints per workspace."),
			"delivery_retention_days":        intProp(1, 365, "Delivery log rows (and their minimised payloads) older than this are deleted."),
			"mcp_rate_per_minute":            intProp(1, 10000, "MCP requests per API key per minute (429 above)."),
			"mcp_ip_rate_per_minute":         globalOnly(intProp(1, 100000, "MCP requests per client address per minute, checked before the API key (global only: a workspace value is refused; 429 above): slows key guessing and floods.")),
			"mcp_max_results":                intProp(1, 200, "Most rows an MCP read tool returns at once."),
			"mcp_confirm_above": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer", "minimum": 0},
				"propertyNames": map[string]any{"pattern": "^[A-Z]{3}$"},
				"description":   "Per currency (ISO code → minor units): an order an AI assistant creates above this total waits as a draft until a person confirms it in the console (NEW-18). 0 = every assistant order waits; a currency not listed always waits."},
			"mcp_confirm_hours": intProp(1, 720, "An assistant's order nobody confirmed in this many hours is cancelled."),
		}}
	props["listing_ai"] = map[string]any{"type": "object", "additionalProperties": false,
		"description": "The AI listing writer (ADR-0025 §5).",
		"properties": map[string]any{
			"max_products":    intProp(1, 50, "Products per generate request."),
			"max_connections": intProp(1, 20, "Connections per generate request."),
		}}
	if spec.Defaults == nil {
		spec.Defaults = map[string]any{}
	}
	spec.Defaults["open_platform"] = map[string]any{"webhook_max_attempts": 12, "webhook_backoff_base_seconds": 30,
		"webhook_backoff_max_seconds": 21600, "webhook_timeout_seconds": 10, "webhook_disable_after_failures": 15,
		"webhook_disable_after_hours": 72, "webhook_max_endpoints": 20, "delivery_retention_days": 30,
		"mcp_rate_per_minute": 120, "mcp_ip_rate_per_minute": 300, "mcp_max_results": 50,
		"mcp_confirm_above": defaultConfirmAbove, "mcp_confirm_hours": 48}
	spec.Defaults["listing_ai"] = map[string]any{"max_products": 10, "max_connections": 8}
	return spec
}

// openSettings are the open platform's settings (decoded from the module's effective settings).
type openSettings struct {
	OpenPlatform struct {
		WebhookMaxAttempts          int `json:"webhook_max_attempts"`
		WebhookBackoffBaseSeconds   int `json:"webhook_backoff_base_seconds"`
		WebhookBackoffMaxSeconds    int `json:"webhook_backoff_max_seconds"`
		WebhookTimeoutSeconds       int `json:"webhook_timeout_seconds"`
		WebhookDisableAfterFailures int `json:"webhook_disable_after_failures"`
		WebhookDisableAfterHours    int `json:"webhook_disable_after_hours"`
		WebhookMaxEndpoints         int `json:"webhook_max_endpoints"`
		DeliveryRetentionDays       int `json:"delivery_retention_days"`
		MCPRatePerMinute            int `json:"mcp_rate_per_minute"`
		MCPIPRatePerMinute          int `json:"mcp_ip_rate_per_minute"`
		MCPMaxResults               int `json:"mcp_max_results"`
		// MCPConfirmAbove: currency → minor units above which an assistant's order waits for a person (mcp_confirm.go)
		MCPConfirmAbove map[string]int64 `json:"mcp_confirm_above"`
		MCPConfirmHours int              `json:"mcp_confirm_hours"`
	} `json:"open_platform"`
	ListingAI struct {
		MaxProducts    int `json:"max_products"`
		MaxConnections int `json:"max_connections"`
	} `json:"listing_ai"`
}

func orInt(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

func (s *service) openSettings(ctx context.Context, tid uuid.UUID) (openSettings, error) {
	var cfg openSettings
	if err := s.d.Settings.Decode(ctx, tid, ModuleID, &cfg); err != nil {
		return cfg, err
	}
	o := &cfg.OpenPlatform
	o.WebhookMaxAttempts = orInt(o.WebhookMaxAttempts, 12)
	o.WebhookBackoffBaseSeconds = orInt(o.WebhookBackoffBaseSeconds, 30)
	o.WebhookBackoffMaxSeconds = orInt(o.WebhookBackoffMaxSeconds, 21600)
	o.WebhookTimeoutSeconds = orInt(o.WebhookTimeoutSeconds, 10)
	o.WebhookDisableAfterFailures = orInt(o.WebhookDisableAfterFailures, 15)
	o.WebhookDisableAfterHours = max(o.WebhookDisableAfterHours, 0)
	o.WebhookMaxEndpoints = orInt(o.WebhookMaxEndpoints, 20)
	o.DeliveryRetentionDays = orInt(o.DeliveryRetentionDays, 30)
	o.MCPRatePerMinute = orInt(o.MCPRatePerMinute, 120)
	o.MCPIPRatePerMinute = orInt(o.MCPIPRatePerMinute, 300)
	o.MCPMaxResults = orInt(o.MCPMaxResults, 50)
	cfg.ListingAI.MaxProducts = orInt(cfg.ListingAI.MaxProducts, 10)
	cfg.ListingAI.MaxConnections = orInt(cfg.ListingAI.MaxConnections, 8)
	return cfg, nil
}

func openPlatformActions() []module.ActionSpec {
	return []module.ActionSpec{
		{Key: ActionReplayDelivery, Title: "Replay an outbound webhook delivery", Scope: module.ScopeTenant,
			Description: "Sends one delivery of the workspace's outbound webhooks again (a new delivery with the same X-Owletly-Event-Id, so receivers can dedupe). The endpoint must be enabled.",
			InputSchema: objectSchema([]any{"delivery_id"}, map[string]any{"delivery_id": uuidProp})},
		{Key: ActionDisableEndpoint, Title: "Disable an outbound webhook endpoint", Scope: module.ScopeTenant,
			Description: "Stops deliveries to one endpoint of the workspace (pending deliveries are cancelled; nothing is deleted). The owner can enable it again from the console.",
			InputSchema: objectSchema([]any{"endpoint_id"}, map[string]any{"endpoint_id": uuidProp, "reason": map[string]any{"type": "string", "maxLength": 200}})},
	}
}

// openPlatformInit wires the open platform (called from Init after the module's own jobs).
func (m *Module) openPlatformInit(d *module.Deps) {
	m.op = &openPlatform{m: m, s: m.svc, d: d, httpClient: webhookHTTPClient}
	q := d.Jobs
	q.Register(JobDeliverWebhook, m.op.runDelivery, jobs.WithMaxAttempts(60), jobs.WithTimeout(2*time.Minute))
	q.Register(JobOpenSweep, m.op.runSweep, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
	q.Register(JobGenerateListings, m.svc.runListingJob, jobs.WithMaxAttempts(5), jobs.WithTimeout(30*time.Minute))
	q.Every(JobOpenSweep, time.Minute)
}

// openPlatformRoutes mounts the open platform's tenant API under /v1/connect.
func (m *Module) openPlatformRoutes(r chi.Router) {
	wread, wmanage := httpx.Require(PermWebhookRead), httpx.Require(PermWebhookManage)
	read, manage := httpx.Require(PermRead), httpx.Require(PermManage)
	r.With(wread).Get("/webhook-events", httpx.H(m.listWebhookEventTypes))
	r.With(wread).Get("/webhook-endpoints", httpx.H(m.listWebhookEndpoints))
	r.With(wmanage).Post("/webhook-endpoints", httpx.H(m.createWebhookEndpoint))
	r.With(wread).Get("/webhook-endpoints/{id}", httpx.H(m.getWebhookEndpoint))
	r.With(wmanage).Patch("/webhook-endpoints/{id}", httpx.H(m.patchWebhookEndpoint))
	r.With(wmanage).Delete("/webhook-endpoints/{id}", httpx.H(m.deleteWebhookEndpoint))
	r.With(wmanage).Post("/webhook-endpoints/{id}/rotate-secret", httpx.H(m.rotateWebhookSecret))
	r.With(wmanage).Post("/webhook-endpoints/{id}/test", httpx.H(m.testWebhookEndpoint))
	r.With(wread).Get("/webhook-endpoints/{id}/deliveries", httpx.H(m.listWebhookDeliveries))
	r.With(wread).Get("/webhook-deliveries/{id}", httpx.H(m.getWebhookDelivery))
	r.With(wmanage).Post("/webhook-deliveries/{id}/replay", httpx.H(m.replayWebhookDelivery))
	r.With(read).Get("/listing-drafts", httpx.H(m.listListingDrafts))
	r.With(manage).Post("/listing-drafts/generate", httpx.H(m.generateListingDrafts))
	r.With(read).Get("/listing-drafts/{id}", httpx.H(m.getListingDraft))
	r.With(manage).Patch("/listing-drafts/{id}", httpx.H(m.patchListingDraft))
	r.With(manage).Post("/listing-drafts/{id}/approve", httpx.H(m.approveListingDraft))
	r.With(manage).Post("/listing-drafts/{id}/reject", httpx.H(m.rejectListingDraft))
	r.With(manage).Post("/listing-drafts/{id}/publish", httpx.H(m.publishListingDraft))
	r.With(read).Get("/listing-jobs", httpx.H(m.listListingJobs))
	r.With(read).Get("/listing-jobs/{id}", httpx.H(m.getListingJobRoute))
	r.With(read).Get("/mcp/tools", httpx.H(m.listMCPTools))
	m.mcpConfirmRoutes(r) // assistant orders above the amount, waiting for a person (mcp_confirm.go)
}

// openPlatformSubscriptions are appended to the module's subscriptions (outbound webhook fan-out).
func (m *Module) openPlatformSubscriptions() []events.Subscription {
	if m.op == nil {
		return nil
	}
	return []events.Subscription{{Name: "webhooks_out", Types: webhookEventTypes(), Handler: m.op.onEvent, MaxAttempts: 10}}
}

// openPlatformStart runs background loops of the open platform (none: deliveries and sweeps are jobs).
func (m *Module) openPlatformStart(context.Context) error { return nil }

// RootRoutes mounts the MCP server at /mcp (outside /v1: it authenticates API keys itself and checks their scopes).
// self returns the app's finished router, which MCP tools call in process. Called by the app wiring.
func (m *Module) RootRoutes(r chi.Router, self func() http.Handler) {
	if m.op == nil {
		return
	}
	m.op.self = self
	r.Handle("/mcp", http.HandlerFunc(m.op.serveMCP))
	// RFC 9728 metadata of the MCP server (oauth_resource.go): the path-inserted form first, then the root form
	prm := http.HandlerFunc(m.op.serveResourceMetadata)
	r.Get("/.well-known/oauth-protected-resource/mcp", prm)
	r.Options("/.well-known/oauth-protected-resource/mcp", prm)
	r.Get("/.well-known/oauth-protected-resource", prm)
	r.Options("/.well-known/oauth-protected-resource", prm)
}

// openPlatformAction runs the open platform's ops actions (handled = false for every other key). It also re-wraps
// the endpoints' sealed secrets on connect.rewrap_secrets and lets the module's own handler continue.
func (m *Module) openPlatformAction(ctx context.Context, call module.ActionCall) (any, bool, error) {
	if m.op == nil {
		return nil, false, nil
	}
	switch call.Key {
	case ActionRewrapSecrets:
		if _, err := m.op.rewrapEndpointSecrets(ctx); err != nil {
			return nil, true, err
		}
		return nil, false, nil
	case ActionReplayDelivery, ActionDisableEndpoint:
	default:
		return nil, false, nil
	}
	if call.Actor.Type != "" {
		ctx = audit.WithActor(ctx, call.Actor)
	}
	if call.TenantID == nil {
		return nil, true, apperr.BadRequest("tenant_required", "this action runs per workspace; pass tenant_id")
	}
	var in struct {
		DeliveryID uuid.UUID `json:"delivery_id"`
		EndpointID uuid.UUID `json:"endpoint_id"`
		Reason     string    `json:"reason"`
	}
	if err := call.DecodeInput(&in); err != nil {
		return nil, true, apperr.BadRequest("invalid_input", err.Error())
	}
	actor := audit.ActorFrom(ctx).String()
	switch call.Key {
	case ActionReplayDelivery:
		d, err := m.op.Replay(ctx, *call.TenantID, in.DeliveryID, actor)
		return d, true, err
	default:
		e, err := m.op.SetEndpointEnabled(ctx, *call.TenantID, in.EndpointID, false, disabledOps, actor)
		return e, true, err
	}
}

// errOpSkip marks work skipped on purpose (flag off, endpoint gone).
var errOpSkip = errors.New("connect: open platform: skipped")
