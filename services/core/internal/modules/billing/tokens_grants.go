package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// --- grants and debts ---------------------------------------------------------------------------------------------------

// grantBucket inserts a bucket with its grant row (deferred revenue for a paid bucket) and repays debts from it. It
// returns false when the bucket exists already (its free start, plan period, invoice or dedupe key).
func (s *service) grantBucket(ctx context.Context, tx pgx.Tx, op tokenOp, b Bucket) (bool, error) {
	if err := s.st.lockTokens(ctx, tx, b.TenantID); err != nil {
		return false, err
	}
	b.TokensLeft, b.ValueLeftMinor = b.TokensGranted, b.ValueMinor
	if b.CreatedAt.IsZero() {
		b.CreatedAt = op.now
	}
	if b.CreatedBy == "" {
		b.CreatedBy = op.actor
	}
	ok, err := s.st.insertBucket(ctx, tx, b)
	if err != nil || !ok {
		return false, err
	}
	id := b.ID
	if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: b.TenantID, At: op.now, Kind: LedgerGrant, ActionID: b.ID.String(),
		BucketID: &id, Tokens: b.TokensGranted, ValueMinor: b.ValueMinor, Currency: b.Currency, Source: b.Source, Actor: b.CreatedBy,
		Reason: b.Reason}); err != nil {
		return false, err
	}
	if err := s.repayDebts(ctx, tx, b.TenantID, op); err != nil {
		return false, err
	}
	return true, s.publish(ctx, tx, b.TenantID, EventTokensGranted, b.ID.String(), tokenBucketEvent(b, ""))
}

// repayDebts takes outstanding debts (oldest first) from the tokens not held by reservations. A debt may be repaid in
// parts, several from the same bucket (a reservation holds part of it), so every repayment has its own action id
// (repaymentID): the ledger's idempotency key is per row, and repayDebts itself needs none (it runs under the workspace's
// lock and recomputes what is owed each time).
func (s *service) repayDebts(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, op tokenOp) error {
	debts, err := s.st.debts(ctx, tx, tenantID)
	if err != nil || len(debts) == 0 {
		return err
	}
	left, held, err := s.st.totals(ctx, tx, tenantID, op.now)
	if err != nil {
		return err
	}
	free := left - held
	for _, d := range debts {
		if free <= 0 {
			return nil
		}
		got, err := s.spend(ctx, tx, tenantID, op, LedgerConsume, actionOverdraft, repaymentID(d.ID), min(d.Owed, free))
		if err != nil {
			return err
		}
		free -= got
	}
	return nil
}

// repaymentID is the action id of one repayment of debt row debtID: "<debt id>:<repayment id>" (debts() sums the
// repayments of a debt by its id prefix).
func repaymentID(debtID uuid.UUID) string {
	return debtID.String() + ":" + ids.New().String()
}

// TokenBucketEvent is the payload of billing.tokens.granted and billing.tokens.expired (counts and ids only).
type TokenBucketEvent struct {
	BucketID  uuid.UUID `json:"bucket_id"`
	Source    string    `json:"source"`
	Product   string    `json:"product,omitempty"`
	Tier      string    `json:"tier,omitempty"`
	Pack      string    `json:"pack,omitempty"`
	GrantKind string    `json:"grant_kind,omitempty"`
	Tokens    int64     `json:"tokens"`
	ExpiresAt time.Time `json:"expires_at"`
	Reason    string    `json:"reason,omitempty"`
}

func tokenBucketEvent(b Bucket, reason string) TokenBucketEvent {
	return TokenBucketEvent{BucketID: b.ID, Source: b.Source, Product: b.Product, Tier: b.Tier, Pack: b.Pack, GrantKind: b.GrantKind,
		Tokens: b.TokensGranted, ExpiresAt: b.ExpiresAt, Reason: reason}
}

// TokenBalanceEvent is the payload of billing.tokens.low and billing.tokens.empty.
type TokenBalanceEvent struct {
	Mode      string `json:"mode"`
	Available int64  `json:"available"`
	LowAt     int64  `json:"low_at"`
	Allowance int64  `json:"allowance"`
}

// --- fail open ----------------------------------------------------------------------------------------------------------

// retryPayload is a fail-open charge applied later (job billing.tokens_retry).
type retryPayload struct {
	Op         string `json:"op"` // charge | settle | release
	Action     string `json:"action"`
	ActionID   string `json:"action_id"`
	Units      int64  `json:"units,omitempty"`
	ExtraUnits int64  `json:"extra_units,omitempty"`
	// HoldAction / HoldID: a settlement's hold when it is not (Action, ActionID) (a conversation's turn).
	HoldAction string `json:"hold_action,omitempty"`
	HoldID     string `json:"hold_id,omitempty"`
}

// failOpenCostUnknown counts a fail-open action whose cost billing could not read (an AI chat's 15 tokens, the dearest
// conversation).
const failOpenCostUnknown = 15

// failOpen decides what a billing fault means for the caller: an invalid request is returned as is; otherwise the
// action proceeds (fail_open) and the charge is queued, within the workspace's daily cap. Beyond the cap, enforce refuses.
func (s *service) failOpen(ctx context.Context, tenantID uuid.UUID, res contracts.TokenResult, retry retryPayload, cost int64, mode string, cause error) (contracts.TokenResult, error) {
	if k := apperr.From(cause).Kind; k == apperr.KindInvalid || k == apperr.KindNotFound || k == apperr.KindForbidden || contracts.IsTokensExhausted(cause) {
		return res, cause
	}
	s.d.Log.Error("billing: token metering failed; the action proceeds (fail open)", "tenant_id", tenantID, "action", res.Action, "err", cause)
	if cost <= 0 {
		cost = failOpenCostUnknown
	}
	capTokens := int64(3000)
	if ts, err := s.rawTokenSettings(ctx, tenantID); err == nil {
		capTokens = ts.DailyFailOpenCap
		if mode == "" {
			mode, _ = s.tokenMode(ctx, tenantID, ts)
		}
	}
	res.Mode = orStr(res.Mode, mode)
	if !s.failOpenAllowed(tenantID, cost, capTokens, s.now()) {
		if mode == contracts.TokenModeEnforce {
			return res, contracts.ErrTokensExhausted(res.Action, cost, 0)
		}
	}
	res.FailOpen, res.Reason, res.Metered = true, contracts.TokenReasonFailOpen, false
	if retry.Op != "" {
		payload, _ := json.Marshal(retry)
		tid := tenantID
		if _, err := s.d.Jobs.Enqueue(context.WithoutCancel(ctx), jobs.Job{Kind: JobTokensRetry, TenantID: &tid, Payload: payload,
			UniqueKey: "tokens-retry:" + tenantID.String() + ":" + retry.Op + ":" + retry.Action + ":" + retry.ActionID}); err != nil {
			s.d.Log.Error("billing: queue a fail-open token charge", "tenant_id", tenantID, "err", err)
		}
	}
	return res, nil
}

// failOpenBudget counts fail-open tokens per workspace and day in this process.
type failOpenBudget struct {
	mu   sync.Mutex
	day  string
	used map[uuid.UUID]int64
}

var failOpens = &failOpenBudget{used: map[uuid.UUID]int64{}}

func (s *service) failOpenAllowed(tenantID uuid.UUID, cost, capTokens int64, now time.Time) bool {
	f := failOpens
	f.mu.Lock()
	defer f.mu.Unlock()
	day := now.UTC().Format("2006-01-02")
	if f.day != day {
		f.day, f.used = day, map[uuid.UUID]int64{}
	}
	if f.used[tenantID]+cost > capTokens {
		return false
	}
	f.used[tenantID] += cost
	return true
}

// runTokensRetry is job billing.tokens_retry: a fail-open charge applied now (the action already happened).
func (s *service) runTokensRetry(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return nil
	}
	var p retryPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		return nil // a malformed payload is never retried
	}
	ctx = audit.WithActor(ctx, audit.System(JobTokensRetry))
	tid := *j.TenantID
	var err error
	switch p.Op {
	case "charge":
		var op tokenOp
		if op, err = s.prepare(ctx, tid, p.Action); err != nil || op.reason != "" {
			break
		}
		res := contracts.TokenResult{Action: p.Action, ActionID: p.ActionID, Mode: op.mode, Tokens: op.action.cost(op.country) * max(p.Units, 1)}
		_, _, err = s.chargeCore(ctx, tid, op, contracts.TokenCharge{Action: p.Action, ActionID: p.ActionID, Units: p.Units, Started: true}, res)
	case "settle":
		_, err = s.settle(ctx, tid, contracts.TokenSettle{Action: p.Action, ActionID: p.ActionID, Units: p.Units, ExtraUnits: p.ExtraUnits,
			HoldAction: p.HoldAction, HoldID: p.HoldID})
	case "release":
		_, err = s.release(ctx, tid, p.Action, p.ActionID)
	}
	if err != nil && (apperr.From(err).Kind == apperr.KindInvalid || errors.Is(err, context.Canceled)) {
		return nil
	}
	return err
}

// --- notices ------------------------------------------------------------------------------------------------------------

// afterBalance tells the owner when a balance became low or empty (deduplicated per newest bucket and level).
func (s *service) afterBalance(ctx context.Context, tenantID uuid.UUID, op tokenOp, c balanceCross) {
	switch {
	case c.empty():
		s.balanceNotice(ctx, tenantID, op, c.after, "empty")
	case c.low():
		s.balanceNotice(ctx, tenantID, op, c.after, "low")
	}
}

// balanceNotice stores the low / empty notice and event once per level and newest bucket, and emails the owners.
func (s *service) balanceNotice(ctx context.Context, tenantID uuid.UUID, op tokenOp, b contracts.TokenBalance, level string) {
	ctx = context.WithoutCancel(ctx)
	owners := s.ownerIDs(ctx, tenantID)
	created := false
	var title, body string
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		newest, err := s.st.newestBucket(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		kind, sev, typ := "tokens_low", SeverityInfo, EventTokensLow
		title = "Your action tokens are running low"
		body = fmt.Sprintf("%s action tokens left (about %d AI chats). Buy a token pack or a plan in Billing so the AI agent keeps answering.",
			groupThousands(b.Available), b.Available/15)
		if level == "empty" {
			kind, sev, typ = "tokens_empty", SeverityWarning, EventTokensEmpty
			title = "You have no action tokens left"
			body = "Your workspace has used all its action tokens. Orders, checkout and stock sync keep working."
			if op.mode == contracts.TokenModeEnforce {
				body += " The AI agent now hands new chats to your team with a short holding reply, and paid extras pause until you add tokens in Billing."
			} else {
				body += " Nothing is paused yet (tokens are only shown for now); add tokens in Billing before they are enforced."
			}
		}
		dedupe := kind + ":" + newest
		if op.cfg.Tokens.Notify {
			n, err := s.st.insertNotification(ctx, tx, tenantID, Notification{ID: ids.New(), Kind: kind, Severity: sev, Title: title, Body: body,
				Recipients: owners, CreatedAt: op.now, dedupe: dedupe})
			if err != nil || !n {
				return err
			}
			created = true
		}
		return s.publish(ctx, tx, tenantID, typ, tenantID.String(), TokenBalanceEvent{Mode: op.mode, Available: b.Available, LowAt: b.LowAt, Allowance: b.Allowance})
	})
	if err != nil {
		s.d.Log.Warn("billing: token balance notice", "tenant_id", tenantID, "err", err)
		return
	}
	if created {
		s.emailOwners(ctx, tenantID, "tokens:"+level+":"+op.now.Format("2006-01-02"), title, body)
	}
}

// emailOwners sends a billing notice by email through notify (best effort; never charged).
func (s *service) emailOwners(ctx context.Context, tenantID uuid.UUID, key, title, body string) {
	n, err := portNotifier(s)
	if err != nil {
		return
	}
	if _, err := n.Notify(ctx, tenantID, contracts.Notice{Template: "generic_alert", DedupeKey: key,
		Data: map[string]string{"title": title, "body": body, "action_path": "/billing/tokens", "action_label": "Open action tokens"}}); err != nil {
		s.d.Log.Warn("billing: token notice email", "tenant_id", tenantID, "err", err)
	}
}

// groupThousands formats 12345 as 12,345.
func groupThousands(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// tokenFlagSpecs are the meter's flags: the kill switch and one switch per metered action.
func tokenFlagSpecs() []module.FlagSpec {
	out := []module.FlagSpec{{Key: FlagTokensMetering, Default: true,
		Description: "Kill switch of action-token metering (ADR-0027), globally or per workspace: off = nothing is metered (every action proceeds free, nothing is refused). The mode itself is setting tokens.mode (off by default)."}}
	for _, a := range meteredActionFlags {
		out = append(out, module.FlagSpec{Key: flagMeterPrefix + a, Default: true,
			Description: "Meter action " + a + " in action tokens (globally or per workspace). Off: the action is free and never refused."})
	}
	return out
}
