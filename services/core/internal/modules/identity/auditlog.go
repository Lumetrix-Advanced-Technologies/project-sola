package identity

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// The merchant-facing audit log (public beta E17, 2026-12-23): GET /v1/identity/audit lists what was done in the
// signed-in person's own workspace — the rows of platform.audit_log that carry its tenant_id — newest first, with
// cursor pagination and the actor and action filters of the ops read. It is for owners and admins who are people
// (API keys and connected assistants are refused: a key acts for its creator and the log is about them).
//
// The projection carries no personal data beyond what the Team page already shows: who (the actor's type, id and
// display name; an operator is shown as "Owletly support" without a name), what (the action key), on which resource
// (type and id) and when. The before/after payloads, the client address and the request id stay with the operators'
// read (ops): payloads hold emails, phone numbers and addresses, and a workspace's staff have no business with the
// client addresses of their colleagues. platform.audit_log has no row-level security (a platform table with a nullable
// tenant_id), so the scope is the WHERE clause on the principal's tenant, never a parameter of the request.

// AuditEvent is one row of GET /v1/identity/audit.
type AuditEvent struct {
	ID         uuid.UUID  `json:"id"`
	At         time.Time  `json:"at"`
	Actor      AuditActor `json:"actor"`
	Action     string     `json:"action"`
	Resource   string     `json:"resource"`
	ResourceID string     `json:"resource_id"`
}

// AuditActor is who did it: type user | api_key | system | platform_admin, the id to filter by (a member's user id, an
// API key's id, a job's name; empty for an operator) and a display name.
type AuditActor struct {
	Type audit.ActorType `json:"type"`
	ID   string          `json:"id"`
	Name string          `json:"name"`
}

// AuditFilter is the request's filters (all optional).
type AuditFilter struct {
	// Actor is an actor id as the rows carry it (a member's user id, an API key's id, a system name).
	Actor string
	// Action is a prefix of the action key: "books." for one module, "identity.user.invited" for one action.
	Action string
	Limit  int
	Cursor string
}

var auditActionRe = regexp.MustCompile(`^[a-z0-9_.]{1,80}$`)

// supportActorName stands in for an operator's name in a merchant's log.
const supportActorName = "Owletly support"

// requireAuditReader admits a signed-in owner or admin (a person) of a workspace.
func requireAuditReader(p httpx.Principal) error {
	if p.IsAPIKey() || p.UserID == uuid.Nil {
		return apperr.Forbidden("user_required", "sign in as a person: API keys and connected assistants cannot read the activity log")
	}
	if p.TenantID == uuid.Nil {
		return apperr.Forbidden("tenant_required", "choose a workspace first")
	}
	if !p.HasRole(rbac.Owner) && !p.HasRole(rbac.Admin) {
		return apperr.Forbidden("owner_or_admin_required", "only a workspace owner or admin can read the activity log")
	}
	return nil
}

// ListAudit is GET /v1/identity/audit: the workspace's own rows, projected without personal data.
func (s *service) ListAudit(ctx context.Context, p httpx.Principal, f AuditFilter) ([]AuditEvent, string, error) {
	if err := requireAuditReader(p); err != nil {
		return nil, "", err
	}
	f.Actor, f.Action = strings.TrimSpace(f.Actor), strings.TrimSpace(f.Action)
	if f.Action != "" && !auditActionRe.MatchString(f.Action) {
		return nil, "", apperr.Invalid("invalid action filter", apperr.Field("action", "invalid", "an action key or its prefix, such as identity. or books.invoice.posted"))
	}
	if len(f.Actor) > 80 {
		return nil, "", apperr.Invalid("invalid actor filter", apperr.Field("actor", "invalid", "a member's user id or an API key's id"))
	}
	tid := p.TenantID
	recs, next, err := s.d.Audit.Query(ctx, audit.Filter{TenantID: &tid, ActorID: f.Actor, ActionPrefix: f.Action, Limit: f.Limit, Cursor: f.Cursor})
	if err != nil {
		return nil, "", err
	}
	out := make([]AuditEvent, 0, len(recs))
	for _, r := range recs {
		out = append(out, projectAuditEvent(r))
	}
	return out, next, nil
}

// projectAuditEvent keeps the who, what, which and when of a record and drops the rest.
func projectAuditEvent(r audit.Record) AuditEvent {
	a := AuditActor{Type: r.Actor.Type, ID: r.Actor.ID, Name: r.Actor.Name}
	if a.Type == audit.ActorPlatformAdmin {
		a.ID, a.Name = "", supportActorName
	}
	return AuditEvent{ID: r.ID, At: r.At, Actor: a, Action: r.Action, Resource: r.Resource, ResourceID: r.ResourceID}
}

func (m *Module) listAudit(w http.ResponseWriter, r *http.Request) error {
	limit, cur, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	rows, next, err := m.svc.ListAudit(r.Context(), httpx.MustPrincipal(r.Context()),
		AuditFilter{Actor: q.Get("actor"), Action: q.Get("action"), Limit: limit, Cursor: cur})
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[AuditEvent]{Data: rows, NextCursor: next})
}
