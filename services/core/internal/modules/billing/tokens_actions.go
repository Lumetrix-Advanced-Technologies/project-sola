package billing

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Ops actions of the action tokens (ADR-0027 §11). Every one needs a reason and is audited (the platform audits the
// call; billing records what changed). A grant above pricing.ops.grant.second_approver_above_tokens waits for a second
// operator (billing.approve_token_grant by someone else); the threshold counts the operators' grants to the workspace
// over the last 24 hours, so a grant split into pieces still needs one. Adjustments only REMOVE tokens from a zero-value
// bucket (never below zero): tokens are added by a grant, never an adjustment (review 2026-12-11: a positive adjustment
// bypassed the second approver). A paid pack is corrected by refunding it (billing.record_refund on its invoice).
const (
	ActionGrantTokens   = "billing.grant_tokens"
	ActionApproveGrant  = "billing.approve_token_grant"
	ActionListGrants    = "billing.list_token_grants"
	ActionAdjustTokens  = "billing.adjust_tokens"
	ActionSetTiers      = "billing.set_tiers"
	ActionMigrateTiers  = "billing.migrate_to_tiers"
	ActionTokenStatemnt = "billing.token_statement"
)

var grantKinds = []any{"goodwill", "compensation", "alpha", "pilot", "correction"}

func tokenActionSpecs() []module.ActionSpec {
	reason := map[string]any{"type": "string", "minLength": 3, "maxLength": 300}
	return []module.ActionSpec{
		{Key: ActionGrantTokens, Title: "Grant action tokens", Scope: module.ScopeTenant,
			Description: "Gives the workspace free action tokens (kind goodwill, compensation, alpha, pilot or correction; no value, never invoiced), valid until expires_at (default grant_expiry_days). When this grant and the operators' other grants to the workspace in the last 24 hours exceed the catalogue's second-approver threshold (50,000 tokens), it waits for a second operator (billing.approve_token_grant). Tokens are not money: never a refund or a payment to anyone. Audited.",
			InputSchema: objectSchema([]any{"tokens", "kind", "reason"}, map[string]any{
				"tokens": map[string]any{"type": "integer", "minimum": 1, "maximum": 10_000_000},
				"kind":   map[string]any{"type": "string", "enum": grantKinds}, "reason": reason,
				"expires_at": map[string]any{"type": "string", "format": "date-time"},
			})},
		{Key: ActionApproveGrant, Title: "Approve a token grant", Scope: module.ScopeTenant,
			Description: "A second operator approves or rejects a grant waiting above the threshold (never the operator who asked for it). Audited.",
			InputSchema: objectSchema([]any{"request_id", "decision"}, map[string]any{
				"request_id": uuidProp, "decision": map[string]any{"type": "string", "enum": []any{"approve", "reject"}},
				"note": map[string]any{"type": "string", "maxLength": 500},
			})},
		{Key: ActionListGrants, Title: "List token grants waiting", Scope: module.ScopeGlobal,
			Description: "Grants waiting for a second operator (or decided ones with status), newest first.",
			InputSchema: objectSchema(nil, map[string]any{
				"status": map[string]any{"type": "string", "enum": []any{"pending", "approved", "rejected"}},
				"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 500},
			})},
		{Key: ActionAdjustTokens, Title: "Adjust a token bucket", Scope: module.ScopeTenant, Dangerous: true,
			Description: "Removes tokens from one free start, grant or plan bucket (tokens is negative; never below zero). Tokens are added by billing.grant_tokens (with its second approver), never by an adjustment. A paid pack is corrected by refunding its invoice instead. Audited with before and after.",
			InputSchema: objectSchema([]any{"bucket_id", "tokens", "reason"}, map[string]any{
				"bucket_id": uuidProp, "tokens": map[string]any{"type": "integer", "minimum": -10_000_000, "maximum": -1},
				"reason": reason,
			})},
		{Key: ActionSetTiers, Title: "Set product tiers", Scope: module.ScopeTenant,
			Description: "Puts the workspace on these v2 tiers now (one per product; e.g. keeper_pro for a pilot) without charging for them (the fee follows the subscription: a workspace buys tiers itself in Billing); tokens follow the tiers (a plan's monthly tokens, the prorated top-up of an upgrade, a product's Free start once). An operator's tiers are never changed by the automatic migration. Audited.",
			InputSchema: objectSchema([]any{"tiers", "reason"}, map[string]any{
				"tiers": map[string]any{"type": "array", "minItems": 1, "maxItems": 20, "uniqueItems": true,
					"items": map[string]any{"type": "string", "pattern": catalogCodeRe.String()}},
				"reason": reason,
			})},
		{Key: ActionMigrateTiers, Title: "Map subscriptions onto tiers", Scope: module.ScopeGlobal,
			Description: "Derives every workspace's v2 tiers from its v1 subscription (modules or a ladder plan: paying, pilot and alpha workspaces hold the plans of their products, others their Free start), or only tenant_id's. The hourly job does this for new and changed workspaces. dry_run lists the changes.",
			InputSchema: objectSchema(nil, map[string]any{
				"tenant_id": map[string]any{"type": "string", "format": "uuid"}, "dry_run": map[string]any{"type": "boolean"},
			})},
		{Key: ActionRefundPack, Title: "Refund an untouched token pack", Scope: module.ScopeTenant, Dangerous: true,
			Description: "On the owner's request (D-1133): refunds a token pack from which no token was used, within 3 business days of its purchase (the workspace's country and time zone; Bangladesh Sunday to Thursday, public holidays from refunds.public_holidays). Its tokens leave the balance at once and the payment is refunded to the wallet or card that paid (job billing.refund; Nagad: refund in the Nagad panel and record it with billing.resolve_refund); a credit note follows. Any other refund of unused tokens only where the law requires it (billing.record_refund). Audited.",
			InputSchema: objectSchema([]any{"bucket_id", "reason"}, map[string]any{"bucket_id": uuidProp, "reason": reason})},
		{Key: ActionTokenStatemnt, Title: "Token statement", Scope: module.ScopeTenant,
			Description: "The workspace's balance, buckets, tiers and ledger rows (from / to, default the last 30 days).",
			InputSchema: objectSchema(nil, map[string]any{
				"from": map[string]any{"type": "string", "format": "date-time"}, "to": map[string]any{"type": "string", "format": "date-time"},
				"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000},
			})},
	}
}

// runTokenAction runs the token actions (ok=false: not one of them).
func (s *service) runTokenAction(ctx context.Context, call module.ActionCall) (any, bool, error) {
	tenant := func() (uuid.UUID, error) {
		if call.TenantID == nil || *call.TenantID == uuid.Nil {
			return uuid.Nil, apperr.Invalid("tenant_id required", apperr.Field("tenant_id", "required", "a workspace"))
		}
		return *call.TenantID, nil
	}
	decode := func(dst any) error {
		if err := call.DecodeInput(dst); err != nil {
			return apperr.BadRequest("invalid_input", err.Error())
		}
		return nil
	}
	switch call.Key {
	case ActionGrantTokens:
		tid, err := tenant()
		if err != nil {
			return nil, true, err
		}
		var in struct {
			Tokens    int64      `json:"tokens"`
			Kind      string     `json:"kind"`
			Reason    string     `json:"reason"`
			ExpiresAt *time.Time `json:"expires_at"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.grantTokens(ctx, tid, in.Tokens, in.Kind, in.Reason, in.ExpiresAt)
		return out, true, err
	case ActionApproveGrant:
		tid, err := tenant()
		if err != nil {
			return nil, true, err
		}
		var in struct {
			RequestID uuid.UUID `json:"request_id"`
			Decision  string    `json:"decision"`
			Note      string    `json:"note"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.decideGrant(ctx, tid, in.RequestID, in.Decision == "approve", in.Note)
		return out, true, err
	case ActionListGrants:
		var in struct {
			Status string `json:"status"`
			Limit  int    `json:"limit"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.listGrantRequests(ctx, orStr(in.Status, "pending"), in.Limit)
		return out, true, err
	case ActionAdjustTokens:
		tid, err := tenant()
		if err != nil {
			return nil, true, err
		}
		var in struct {
			BucketID uuid.UUID `json:"bucket_id"`
			Tokens   int64     `json:"tokens"`
			Reason   string    `json:"reason"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.adjustTokens(ctx, tid, in.BucketID, in.Tokens, in.Reason)
		return out, true, err
	case ActionSetTiers:
		tid, err := tenant()
		if err != nil {
			return nil, true, err
		}
		var in struct {
			Tiers  []string `json:"tiers"`
			Reason string   `json:"reason"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.setTiers(ctx, tid, in.Tiers, in.Reason)
		return map[string]any{"changes": out}, true, err
	case ActionMigrateTiers:
		var in struct {
			TenantID *uuid.UUID `json:"tenant_id"`
			DryRun   bool       `json:"dry_run"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.migrateTiers(ctx, in.TenantID, in.DryRun)
		return out, true, err
	case ActionRefundPack:
		tid, err := tenant()
		if err != nil {
			return nil, true, err
		}
		var in struct {
			BucketID uuid.UUID `json:"bucket_id"`
			Reason   string    `json:"reason"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.requestPackRefund(ctx, tid, in.BucketID, in.Reason)
		return out, true, err
	case ActionTokenStatemnt:
		tid, err := tenant()
		if err != nil {
			return nil, true, err
		}
		var in struct {
			From  *time.Time `json:"from"`
			To    *time.Time `json:"to"`
			Limit int        `json:"limit"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		to := s.now()
		if in.To != nil {
			to = *in.To
		}
		from := to.AddDate(0, 0, -30)
		if in.From != nil {
			from = *in.From
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 200
		}
		st, err := s.statement(ctx, tid, from, to, limit)
		if err != nil {
			return nil, true, err
		}
		v, err := s.tokensView(ctx, tid)
		return map[string]any{"statement": st, "tiers": v.Tiers, "buckets": v.Buckets}, true, err
	}
	return nil, false, nil
}

// GrantResult answers billing.grant_tokens and billing.approve_token_grant.
type GrantResult struct {
	Status  string        `json:"status"` // granted | pending_approval | rejected
	Bucket  *Bucket       `json:"bucket,omitempty"`
	Request *GrantRequest `json:"request,omitempty"`
}

// grantTokens grants now, or files a request for a second approver above the threshold.
func (s *service) grantTokens(ctx context.Context, tenantID uuid.UUID, tokens int64, kind, reason string, expiresAt *time.Time) (GrantResult, error) {
	reason = strings.TrimSpace(reason)
	if tokens <= 0 || len(reason) < 3 {
		return GrantResult{}, apperr.Invalid("invalid grant", apperr.Field("reason", "required", "a reason of at least 3 characters and tokens ≥ 1"))
	}
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil {
		return GrantResult{}, err
	}
	if expiresAt != nil && !expiresAt.After(op.now) {
		return GrantResult{}, apperr.Invalid("invalid grant", apperr.Field("expires_at", "invalid", "in the future"))
	}
	if err := s.requireWorkspace(ctx, tenantID); err != nil {
		return GrantResult{}, err
	}
	threshold := op.cfg.Pricing.Ops.Grant.SecondApproverAboveTokens
	var recent int64
	if threshold > 0 {
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			var err error
			recent, err = s.st.recentOpsGrants(ctx, tx, tenantID, op.now.Add(-24*time.Hour))
			return err
		}); err != nil {
			return GrantResult{}, err
		}
	}
	if threshold > 0 && tokens+recent > threshold {
		g := GrantRequest{ID: ids.New(), TenantID: tenantID, Tokens: tokens, Kind: kind, Reason: reason, ExpiresAt: expiresAt, Status: "pending",
			RequestedBy: op.actor, RequestedAt: op.now}
		err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			if err := s.st.insertGrantRequest(ctx, tx, g); err != nil {
				return err
			}
			return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tenantID, Action: "billing.tokens.grant_requested", Resource: "billing.token_grant_request",
				ResourceID: g.ID.String(), After: g})
		})
		if err != nil {
			return GrantResult{}, err
		}
		return GrantResult{Status: "pending_approval", Request: &g}, nil
	}
	b, err := s.applyGrant(ctx, tenantID, op, tokens, kind, reason, expiresAt, "")
	if err != nil {
		return GrantResult{}, err
	}
	return GrantResult{Status: "granted", Bucket: &b}, nil
}

// requireWorkspace refuses a grant to a workspace billing does not know (404).
func (s *service) requireWorkspace(ctx context.Context, tenantID uuid.UUID) error {
	_, err := s.ensure(ctx, tenantID)
	return err
}

// applyGrant creates an ops grant bucket (no value) and audits it.
func (s *service) applyGrant(ctx context.Context, tenantID uuid.UUID, op tokenOp, tokens int64, kind, reason string, expiresAt *time.Time, approvedBy string) (Bucket, error) {
	exp := op.now.AddDate(0, 0, max(op.cfg.Tokens.GrantExpiryDays, 1))
	if expiresAt != nil {
		exp = *expiresAt
	}
	b := Bucket{ID: ids.New(), TenantID: tenantID, Source: SourceGrant, GrantKind: kind, TokensGranted: tokens, ExpiresAt: exp, Reason: reason}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := s.grantBucket(ctx, tx, op, b); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tenantID, Action: "billing.tokens.granted", Resource: "billing.token_bucket",
			ResourceID: b.ID.String(), After: map[string]any{"tokens": tokens, "kind": kind, "reason": reason, "expires_at": exp, "approved_by": approvedBy}})
	})
	if err != nil {
		return Bucket{}, err
	}
	b.TokensLeft, b.State, b.CreatedBy, b.CreatedAt = tokens, BucketOpen, op.actor, op.now
	return b, nil
}

// decideGrant approves or rejects a waiting grant; the decider must not be the requester.
func (s *service) decideGrant(ctx context.Context, tenantID, requestID uuid.UUID, approve bool, note string) (GrantResult, error) {
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil {
		return GrantResult{}, err
	}
	me := audit.ActorFrom(ctx)
	var g GrantRequest
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if g, err = s.st.grantRequest(ctx, tx, tenantID, requestID, true); err != nil {
			return err
		}
		if g.Status != "pending" {
			return apperr.Conflict("grant_already_decided", "this grant was already "+g.Status)
		}
		if sameActor(g.RequestedBy, me) {
			return apperr.Forbidden("second_approver_required", "a grant above the threshold needs a second operator: you asked for this one")
		}
		now := op.now
		g.DecidedBy, g.DecidedAt, g.Note = op.actor, &now, strings.TrimSpace(note)
		g.Status = "rejected"
		if approve {
			g.Status = "approved"
			exp := op.now.AddDate(0, 0, max(op.cfg.Tokens.GrantExpiryDays, 1))
			if g.ExpiresAt != nil && g.ExpiresAt.After(op.now) {
				exp = *g.ExpiresAt
			}
			b := Bucket{ID: ids.New(), TenantID: tenantID, Source: SourceGrant, GrantKind: g.Kind, TokensGranted: g.Tokens, ExpiresAt: exp,
				Reason: g.Reason, CreatedBy: g.RequestedBy}
			if _, err := s.grantBucket(ctx, tx, op, b); err != nil {
				return err
			}
			g.BucketID = &b.ID
		}
		if err := s.st.decideGrantRequest(ctx, tx, g); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tenantID, Action: "billing.tokens.grant_" + g.Status, Resource: "billing.token_grant_request",
			ResourceID: g.ID.String(), Before: map[string]any{"status": "pending"}, After: g})
	})
	if err != nil {
		return GrantResult{}, err
	}
	out := GrantResult{Status: g.Status, Request: &g}
	if g.Status == "approved" {
		out.Status = "granted"
	}
	return out, nil
}

// sameActor reports whether a stored actor string names actor a.
func sameActor(stored string, a audit.Actor) bool {
	if a.ID == "" {
		return false
	}
	return stored == a.String() || strings.HasPrefix(stored, a.Type+":"+a.ID+" ") || stored == a.Type+":"+a.ID
}

// listGrantRequests lists grant requests across workspaces (ops; platform read).
func (s *service) listGrantRequests(ctx context.Context, status string, limit int) ([]GrantRequest, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	out := []GrantRequest{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+grantReqCols+` FROM billing.token_grant_requests WHERE status = $1 ORDER BY requested_at DESC LIMIT $2`,
			status, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			g, err := scanGrantRequest(rows)
			if err != nil {
				return err
			}
			out = append(out, g)
		}
		return rows.Err()
	})
	return out, err
}

// AdjustResult answers billing.adjust_tokens.
type AdjustResult struct {
	Bucket  Bucket                 `json:"bucket"`
	Balance contracts.TokenBalance `json:"balance"`
}

// adjustTokens removes -delta tokens from a zero-value bucket (never below zero). Tokens are only ever added by a grant.
func (s *service) adjustTokens(ctx context.Context, tenantID, bucketID uuid.UUID, delta int64, reason string) (AdjustResult, error) {
	reason = strings.TrimSpace(reason)
	if delta >= 0 || len(reason) < 3 {
		return AdjustResult{}, apperr.Invalid("invalid adjustment", apperr.Field("tokens", "invalid",
			"a negative correction with a reason (tokens are added by billing.grant_tokens, with its second approver)"))
	}
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil {
		return AdjustResult{}, err
	}
	var out AdjustResult
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		b, err := s.st.bucket(ctx, tx, tenantID, bucketID, true)
		if err != nil {
			return err
		}
		switch {
		case b.ValueMinor > 0:
			return apperr.Unprocessable("bucket_has_value", "this is a paid pack: refund its invoice instead of adjusting it")
		case b.State != BucketOpen:
			return apperr.Conflict("bucket_closed", "the bucket is "+b.State)
		case b.TokensLeft+delta < 0:
			return apperr.Unprocessable("below_zero", "a correction never takes a bucket below zero").WithMeta("tokens_left", b.TokensLeft)
		}
		before := b
		b.TokensLeft += delta
		if err := s.st.updateBucket(ctx, tx, b, op.now); err != nil {
			return err
		}
		id := b.ID
		if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: LedgerAdjust, ActionID: ids.New().String(),
			BucketID: &id, Tokens: delta, Source: b.Source, Actor: op.actor, Reason: reason}); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tenantID, Action: "billing.tokens.adjusted", Resource: "billing.token_bucket",
			ResourceID: b.ID.String(), Before: map[string]any{"tokens_left": before.TokensLeft, "tokens_granted": before.TokensGranted},
			After: map[string]any{"tokens_left": b.TokensLeft, "tokens_granted": b.TokensGranted, "delta": delta, "reason": reason}}); err != nil {
			return err
		}
		if out.Balance, err = s.balanceTx(ctx, tx, tenantID, op); err != nil {
			return err
		}
		out.Bucket, err = s.st.bucket(ctx, tx, tenantID, bucketID, false)
		return err
	})
	return out, err
}

// MigrateTiersResult answers billing.migrate_to_tiers.
type MigrateTiersResult struct {
	DryRun     bool                       `json:"dry_run"`
	Workspaces int                        `json:"workspaces"`
	Changes    map[uuid.UUID][]TierChange `json:"changes"`
	Errors     map[uuid.UUID]string       `json:"errors,omitempty"`
}

// migrateTiers derives the tiers of every workspace (or one) from its v1 subscription.
func (s *service) migrateTiers(ctx context.Context, only *uuid.UUID, dryRun bool) (MigrateTiersResult, error) {
	out := MigrateTiersResult{DryRun: dryRun, Changes: map[uuid.UUID][]TierChange{}, Errors: map[uuid.UUID]string{}}
	var tenants []uuid.UUID
	if only != nil {
		tenants = []uuid.UUID{*only}
	} else if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		tenants, err = scanIDs(tx.Query(ctx, `SELECT tenant_id FROM billing.subscriptions ORDER BY tenant_id`))
		return err
	}); err != nil {
		return out, err
	}
	for _, tid := range tenants {
		ch, err := s.syncTiers(ctx, tid, dryRun)
		if err != nil {
			out.Errors[tid] = err.Error()
			continue
		}
		out.Workspaces++
		if len(ch) > 0 {
			out.Changes[tid] = ch
		}
	}
	return out, nil
}
