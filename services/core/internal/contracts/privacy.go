// Owned by identity (the provider) for ops (the consumer): the operators' view of the privacy requests merchants
// make from the console (E7, 2026-12-23; security.md §6.7, kb/runbooks/privacy.md). Added 2026-12-23; additive.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// ClosureStatus is a workspace closure's status (identity.workspace_closures.status).
type ClosureStatus = string

// Workspace closure statuses.
const (
	ClosurePendingConfirmation ClosureStatus = "pending_confirmation" // requested; the owner has to confirm from the email
	ClosureScheduled           ClosureStatus = "scheduled"            // confirmed; deleted ScheduledFor (30 days later) unless cancelled
	ClosurePurging             ClosureStatus = "purging"              // the day came: access is closed, the purge runs (or waits for the owner connection)
	ClosureDone                ClosureStatus = "done"
	ClosureCancelled           ClosureStatus = "cancelled"
)

// ExportStatus is a workspace export's status (identity.workspace_exports.status).
type ExportStatus = string

// Workspace export statuses.
const (
	ExportPending ExportStatus = "pending"
	ExportRunning ExportStatus = "running"
	ExportReady   ExportStatus = "ready"
	ExportFailed  ExportStatus = "failed"
	ExportExpired ExportStatus = "expired"
)

// WorkspaceClosureView is one workspace closure as operators see it. No personal data: the requester is an id.
type WorkspaceClosureView struct {
	WorkspaceID  uuid.UUID     `json:"workspace_id"`
	Slug         string        `json:"slug"`
	Status       ClosureStatus `json:"status"`
	RequestedBy  uuid.UUID     `json:"requested_by"`
	RequestedAt  time.Time     `json:"requested_at"`
	ConfirmedAt  *time.Time    `json:"confirmed_at,omitempty" ts:"null"`
	ScheduledFor *time.Time    `json:"scheduled_for,omitempty" ts:"null"`
	CancelledAt  *time.Time    `json:"cancelled_at,omitempty" ts:"null"`
	CancelledBy  string        `json:"cancelled_by,omitempty"`
	CancelReason string        `json:"cancel_reason,omitempty"`
	StartedAt    *time.Time    `json:"started_at,omitempty" ts:"null"`
	ExecutedAt   *time.Time    `json:"executed_at,omitempty" ts:"null"`
	RowsDeleted  int64         `json:"rows_deleted"`
	Kept         []string      `json:"kept"` // tables kept for the statutory period
	Reason       string        `json:"reason,omitempty"`
	Error        string        `json:"error,omitempty"` // why the purge is waiting (operators act on it)
	UpdatedAt    time.Time     `json:"updated_at"`
}

// WorkspaceExportView is one workspace export as operators see it (never the link).
type WorkspaceExportView struct {
	ID          uuid.UUID    `json:"id"`
	WorkspaceID uuid.UUID    `json:"workspace_id"`
	Status      ExportStatus `json:"status"`
	RequestedBy uuid.UUID    `json:"requested_by"`
	RequestedAt time.Time    `json:"requested_at"`
	FinishedAt  *time.Time   `json:"finished_at,omitempty" ts:"null"`
	ExpiresAt   *time.Time   `json:"expires_at,omitempty" ts:"null"`
	SizeBytes   int64        `json:"size_bytes"`
	RowCount    int64        `json:"row_count"`
	Modules     []string     `json:"modules"`
	Error       string       `json:"error,omitempty"`
}

// ClosureQuery filters ListWorkspaceClosures.
type ClosureQuery struct {
	Status []ClosureStatus `json:"status,omitempty"` // empty = every status
	Limit  int             `json:"limit,omitempty"`  // default 50, max 200
}

// PrivacyOps is the operators' side of the merchants' privacy requests (ops Privacy page). Platform-wide: the caller
// (ops) authorises platform administrators and audits what changes.
type PrivacyOps interface {
	ListWorkspaceClosures(ctx context.Context, q ClosureQuery) ([]WorkspaceClosureView, error)
	ListWorkspaceExports(ctx context.Context, limit int) ([]WorkspaceExportView, error)
	// CancelWorkspaceClosure cancels a pending or scheduled closure on the owner's request to privacy@ (by names the
	// operator, reason the ticket); 409 closure_not_cancellable once the purge has started.
	CancelWorkspaceClosure(ctx context.Context, workspaceID uuid.UUID, by, reason string) (WorkspaceClosureView, error)
}
