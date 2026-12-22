// Owned by module connect. Added 2026-12-05 (owletly connect run 4: ops read APIs); additive.

package contracts

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// ConnectOps is provided by connect: the read-only views the ops control plane shows (GET /ops/v1/connect/* and
// /ops/v1/tenants/{tid}/connect/*). ops authorises platform administrators and audits every read of one
// workspace's data (ops.tenant_data.viewed with the operator's access reason) before relaying the view; it never
// computes connect data itself. Views are connect's own JSON (the shapes documented in
// kb/architecture/modules/connect.md §5 and §7.1), relayed as is: no secret, token or buyer contact detail is in
// them (secrets appear as masked hints only).
type ConnectOps interface {
	// OpsPlatforms lists every platform profile with its pinned API version, live gate, docs, capabilities,
	// rate-limit notes, whether a live adapter is registered, whether owletly's app is configured, the platform flag
	// and live connection counts across workspaces. Global (no workspace data).
	OpsPlatforms(ctx context.Context) (json.RawMessage, error)
	// OpsAppCredentials lists owletly's app at each platform: whether the server environment configures it (D-1676),
	// its client id, masked secret hints with the OWLETLY_<PLATFORM>_* variable each comes from, the environment
	// section's variable names (set or not), the operator's public extras (masked) and api_version, updated at / by.
	OpsAppCredentials(ctx context.Context) (json.RawMessage, error)
	// OpsConnections lists one workspace's connections (disconnected ones too when asked) with their health.
	OpsConnections(ctx context.Context, tenantID uuid.UUID, includeDisconnected bool) (json.RawMessage, error)
	// OpsConnection is one connection (disconnected included): credentials view (hints), health, settings, the
	// privacy review flag and counts (order links by state, listing links by status, open alerts, privacy requests).
	OpsConnection(ctx context.Context, tenantID, connectionID uuid.UUID) (json.RawMessage, error)
	// OpsSyncRuns pages a connection's sync runs (error text and item errors included), newest first.
	OpsSyncRuns(ctx context.Context, tenantID, connectionID uuid.UUID, q ConnectOpsQuery) (json.RawMessage, error)
	// OpsWebhooks pages a connection's webhook inbox (status, topic, attempts, error, replay eligibility).
	OpsWebhooks(ctx context.Context, tenantID, connectionID uuid.UUID, q ConnectOpsQuery) (json.RawMessage, error)
	// OpsPrivacyReviews lists connections flagged for an operator's privacy review across workspaces (ids, platform,
	// status and the request reference only), optionally for one reference (a Meta data deletion confirmation code).
	OpsPrivacyReviews(ctx context.Context, ref string, limit int) ([]ConnectPrivacyReview, error)

	// Added 2026-12-05 (review fixes; additive).

	// OpsOrderLinks pages a connection's order links (Status = state: imported | failed | skipped; default failed),
	// newest first: the channel's order id and number, the import error, attempts, dismissal, fulfillment and
	// ready-to-ship state. Never buyer data. Ops dismisses a failed import with the action connect.dismiss_import.
	OpsOrderLinks(ctx context.Context, tenantID, connectionID uuid.UUID, q ConnectOpsQuery) (json.RawMessage, error)
	// OpsAllConnections lists connections across every workspace, disconnected ones included, newest first (Kind =
	// platform, Status = connection status): ids, platform, mode, status, dates, the last error code, the ops kill
	// switch and the count of failed imports. No names or other workspace data (the workspace read has them).
	OpsAllConnections(ctx context.Context, q ConnectOpsQuery) (json.RawMessage, error)
}

// ConnectOpsQuery pages and filters an ops list (Status / Kind: the list's own values; Cursor: next_cursor).
type ConnectOpsQuery struct {
	Status string
	Kind   string
	Cursor string
	Limit  int // 1..200 (default 50)
}

// ConnectPrivacyReview is a connection waiting for an operator's privacy review.
type ConnectPrivacyReview struct {
	TenantID     uuid.UUID  `json:"tenant_id"`
	ConnectionID uuid.UUID  `json:"connection_id"`
	Platform     string     `json:"platform"`
	Status       string     `json:"status"`
	Reason       string     `json:"reason"` // meta_data_deletion
	Ref          string     `json:"ref"`    // the request's confirmation code
	At           *time.Time `json:"at,omitempty"`
	// Added 2026-12-07 (P2i, NEW-16; additive): the review's deadline, whether it is past, and when the catalog was
	// disconnected automatically (nil: still connected — the automatic disconnect was off).
	DueAt          *time.Time `json:"due_at,omitempty"`
	Overdue        bool       `json:"overdue"`
	DisconnectedAt *time.Time `json:"disconnected_at,omitempty"`
}

// APIKeyDirectory is provided by identity (added 2026-12-05): a workspace's API keys for the ops control plane
// (prefix, scopes, roles, created, last used, revoked — never the secret or its hash). The caller authorises platform
// administrators and audits the read.
type APIKeyDirectory interface {
	WorkspaceAPIKeys(ctx context.Context, tenantID uuid.UUID) ([]APIKeySummary, error)
}

// APIKeySummary is one API key as ops sees it.
type APIKeySummary struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Scopes     []string   `json:"scopes"`
	Roles      []string   `json:"roles"`
	CreatedBy  *uuid.UUID `json:"created_by,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"` // null = never used
	// ExpiresAt is always nil today: owletly API keys do not expire (they are revoked).
	ExpiresAt *time.Time `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at"` // null = active
}
