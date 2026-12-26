package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Action tokens (ADR-0027; founders' D-1124 of 2026-12-11): Owletly sells prepaid action tokens and meters each metered
// action. One balance per workspace, held in BUCKETS (free start, ops grant, plan period, pack) spent in the catalogue's
// order (free start → grants → plan → packs; inside each the bucket that expires first, then the oldest), recorded in an
// APPEND-ONLY ledger (balance derived: a bucket's tokens_left is the sum of its rows), idempotent per (tenant, action,
// action id), serialised per workspace (an advisory lock, then the buckets FOR UPDATE: two parallel actions never spend
// the same token).
//
// Modes (setting tokens.mode, per workspace overridable by an operator): off (nothing metered), shadow (metered, shown,
// warned about, never refused: a refusal that would have happened is a would_refuse row), enforce (refused at zero with
// 422 tokens_exhausted; the calling module runs its at_zero fallback). No overdraft except that an action already
// STARTED completes: its shortfall (at most its own tokens) is a debt row, repaid from the next tokens added.
//
// Fail open: when billing itself fails (not "no tokens"), the action proceeds and the charge is queued (job
// billing.tokens_retry), bounded by tokens.daily_fail_open_cap per workspace and day (per process); beyond it enforce
// refuses. Metering stores action codes, counts and opaque ids only (D-746). Tokens are not money (D-587).

// Token jobs.
const (
	JobTokensGrant   = "billing.tokens_grant_period" // plan periods and their tokens, the alpha grant, workspaces without tiers
	JobTokensExpire  = "billing.tokens_expire"       // expired buckets (breakage) and the pack / plan reminders
	JobTokensLow     = "billing.tokens_low_check"    // low and empty balance notices
	JobTokensSweep   = "billing.tokens_reservations" // expired reservations are released
	JobTokensRetry   = "billing.tokens_retry"        // a fail-open charge applied later
	TokensInterval   = time.Hour
	TokensSweepEvery = 5 * time.Minute
)

// Token events (outbox).
const (
	EventTokensGranted = "billing.tokens.granted"
	EventTokensLow     = "billing.tokens.low"
	EventTokensEmpty   = "billing.tokens.empty"
	EventTokensExpired = "billing.tokens.expired"
)

// Flags of the meter.
const (
	// FlagTokensMetering is the metering kill switch (global or per workspace): off = nothing is metered.
	FlagTokensMetering = "billing.tokens_metering"
	// flagMeterPrefix + action code: per-action switches (off = that action is not metered).
	flagMeterPrefix = "billing.meter."
)

// meteredActionFlags are the actions with a manifest flag (the catalogue may list more; those are switched by the
// tokens.unmetered_actions kill list only).
var meteredActionFlags = []string{contracts.ActionAIChat, contracts.ActionAutoReply, contracts.ActionAIDraft, contracts.ActionConfirmationCall, contracts.ActionSMS,
	contracts.ActionSMSBranded, contracts.ActionWhatsAppUtility, contracts.ActionWhatsAppMarketing, contracts.ActionShieldFullCheck,
	contracts.ActionLiveSession}

// TokenSettings is billing's settings object "tokens" (operators may override it per workspace).
type TokenSettings struct {
	// Mode: off | shadow | enforce.
	Mode string `json:"mode"`
	// LowPercent and LowFloorTokens: the balance is low below max(LowPercent of the allowance, LowFloorTokens).
	LowPercent     int   `json:"low_percent"`
	LowFloorTokens int64 `json:"low_floor_tokens"`
	// Notify: in-app and email notices of a low or empty balance, an expiring pack, unused plan tokens.
	Notify bool `json:"notify"`
	// UnmeteredActions: an operator's kill list (these actions are not metered at once).
	UnmeteredActions []string `json:"unmetered_actions"`
	// DailyFailOpenCap: tokens per workspace and day that may proceed while billing fails (queued and charged later).
	DailyFailOpenCap int64 `json:"daily_fail_open_cap"`
	// AlphaMonthlyTokens: the monthly grant of alpha workspaces (kind alpha, never invoiced), so the meter is exercised.
	AlphaMonthlyTokens int64 `json:"alpha_monthly_tokens"`
	// GrantExpiryDays: an ops grant's default validity.
	GrantExpiryDays int `json:"grant_expiry_days"`
}

func tokensSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false,
		"description": "Action tokens (ADR-0027): how metering runs. Operators may override it per workspace (for example shadow for the alpha, enforce for a pilot).",
		"properties": map[string]any{
			"mode": map[string]any{"type": "string", "enum": []any{contracts.TokenModeOff, contracts.TokenModeShadow, contracts.TokenModeEnforce},
				"description": "off: nothing metered. shadow: metered, shown and warned about, never refused. enforce: metered actions stop at zero (order taking never stops)."},
			"low_percent":      intRange(0, 100, "The balance is low below this share of the period's allowance plus packs (or below low_floor_tokens, whichever is higher)."),
			"low_floor_tokens": map[string]any{"type": "integer", "minimum": 0, "maximum": 10_000_000, "description": "The balance is always low below this many tokens (1,500 ≈ 100 AI chats)."},
			"notify":           map[string]any{"type": "boolean", "description": "In-app and email notices: low or empty balance, a pack expiring in 14 days, unused plan tokens 3 days before the period ends."},
			"unmetered_actions": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 60,
				"items": map[string]any{"type": "string", "pattern": "^[a-z][a-z0-9_]{1,40}$"}, "description": "Kill list: these actions are not metered (at once)."},
			"daily_fail_open_cap":  map[string]any{"type": "integer", "minimum": 0, "maximum": 10_000_000, "description": "Tokens per workspace and day that may proceed while billing fails; the charges are queued and applied later. Beyond it, enforce refuses."},
			"alpha_monthly_tokens": map[string]any{"type": "integer", "minimum": 0, "maximum": 100_000_000, "description": "Monthly grant of alpha workspaces (kind alpha, never invoiced) while tokens are metered."},
			"grant_expiry_days":    intRange(1, 3650, "Default validity of an operator's grant."),
		}}
}

func tokensDefaults() map[string]any {
	return map[string]any{"mode": contracts.TokenModeOff, "low_percent": 20, "low_floor_tokens": 1500, "notify": true,
		"unmetered_actions": []any{}, "daily_fail_open_cap": 3000, "alpha_monthly_tokens": 100_000, "grant_expiry_days": 90}
}

// tokenConfig is the effective token configuration of one workspace.
type tokenConfig struct {
	Tokens  TokenSettings
	Pricing PricingSettings
	modules []string // v1 catalogue module codes (entitlement validation)
}

// tokenSettings reads the workspace's effective tokens settings and the (global) v2 catalogue, validated.
func (s *service) tokenSettings(ctx context.Context, tenantID uuid.UUID) (tokenConfig, error) {
	eff, err := s.d.Settings.Effective(ctx, tenantID, ModuleID)
	if err != nil {
		return tokenConfig{}, err
	}
	part := map[string]any{"tokens": eff["tokens"], "pricing": eff["pricing"], "catalog": eff["catalog"]}
	b, err := json.Marshal(part)
	if err != nil {
		return tokenConfig{}, err
	}
	var v struct {
		Tokens  TokenSettings   `json:"tokens"`
		Pricing PricingSettings `json:"pricing"`
		Catalog CatalogSettings `json:"catalog"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return tokenConfig{}, err
	}
	var mods []string
	for _, m := range v.Catalog.Modules {
		mods = append(mods, m.Code)
	}
	if len(mods) == 0 {
		mods = nil
	}
	if fes, _ := v.Pricing.validate(mods); len(fes) > 0 {
		return tokenConfig{}, apperr.Unavailable("billing_settings_invalid", "billing settings are invalid; fix them in ops").WithMeta("fields", fes)
	}
	return tokenConfig{Tokens: v.Tokens, Pricing: v.Pricing, modules: mods}, nil
}

// rawTokenSettings reads the workspace's tokens settings alone (no catalogue validation: the fail-open path needs the
// mode and the cap even when the catalogue is broken).
func (s *service) rawTokenSettings(ctx context.Context, tenantID uuid.UUID) (TokenSettings, error) {
	eff, err := s.d.Settings.Effective(ctx, tenantID, ModuleID)
	if err != nil {
		return TokenSettings{}, err
	}
	b, err := json.Marshal(eff["tokens"])
	if err != nil {
		return TokenSettings{}, err
	}
	var ts TokenSettings
	return ts, json.Unmarshal(b, &ts)
}

// mode is the workspace's metering mode (the kill switch flag first).
func (s *service) tokenMode(ctx context.Context, tenantID uuid.UUID, ts TokenSettings) (string, string) {
	if !s.d.Flags.Enabled(ctx, tenantID, FlagTokensMetering) {
		return contracts.TokenModeOff, contracts.TokenReasonMeteringPaused
	}
	switch ts.Mode {
	case contracts.TokenModeShadow, contracts.TokenModeEnforce:
		return ts.Mode, ""
	}
	return contracts.TokenModeOff, contracts.TokenReasonModeOff
}

// lowAt is the low-balance threshold.
func (ts TokenSettings) lowAt(allowance int64) int64 {
	pct := int64(ts.LowPercent)
	if pct < 0 || pct > 100 {
		pct = 20
	}
	return max(allowance*pct/100, ts.LowFloorTokens)
}

var actionIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:._@/-]{0,199}$`)

// checkTokenInput validates an action code and id (opaque ids only: no spaces, never content).
func checkTokenInput(action, actionID string, units int64) error {
	var fes []apperr.FieldError
	if !catalogCodeRe.MatchString(action) && action != contracts.ActionCallExtraMinute {
		fes = append(fes, apperr.Field("action", "invalid", "an action code"))
	}
	if !actionIDRe.MatchString(actionID) {
		fes = append(fes, apperr.Field("action_id", "invalid", "an opaque id (letters, digits and :._@/-, at most 200)"))
	}
	if units < 0 || units > 1_000_000 {
		fes = append(fes, apperr.Field("units", "invalid", "0..1000000"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid token request", fes...)
	}
	return nil
}

// tokenOp is what one token operation knows before its transaction (settings, mode, the action, the country).
type tokenOp struct {
	cfg     tokenConfig
	mode    string
	reason  string // not metered: why (mode off, paused)
	action  TokenAction
	country string
	actor   string
	now     time.Time
	// rowReason is written on the rows a charge adds (an upgrade of a conversation: "upgrade from auto_reply").
	rowReason string
}

// prepare reads what a metered call needs before its transaction. A non-nil error is a billing fault (fail open) or an
// invalid request.
func (s *service) prepare(ctx context.Context, tenantID uuid.UUID, action string) (tokenOp, error) {
	cfg, err := s.tokenSettings(ctx, tenantID)
	if err != nil {
		return tokenOp{}, err
	}
	op := tokenOp{cfg: cfg, actor: actorString(ctx), now: s.clock(ctx)}
	op.mode, op.reason = s.tokenMode(ctx, tenantID, cfg.Tokens)
	a, ok := cfg.Pricing.action(action)
	if !ok {
		return tokenOp{}, apperr.Invalid("unknown action", apperr.Field("action", "unknown", "no action "+action+" in the catalogue (setting pricing.actions)"))
	}
	op.action = a
	switch {
	case op.reason != "":
	case a.comingSoon():
		op.reason = contracts.TokenReasonComingSoon
	case slices.Contains(cfg.Tokens.UnmeteredActions, action):
		op.reason = contracts.TokenReasonUnmetered
	case slices.Contains(meteredActionFlags, action) && !s.d.Flags.Enabled(ctx, tenantID, flagMeterPrefix+action):
		op.reason = contracts.TokenReasonUnmetered
	}
	if op.reason == "" {
		if prof, err := s.profile(ctx, tenantID); err == nil {
			op.country = prof.Pack.Country
		} else {
			return tokenOp{}, err
		}
		if err := s.ensureTiers(ctx, tenantID); err != nil {
			return tokenOp{}, err
		}
	}
	return op, nil
}

func actorString(ctx context.Context) string {
	a := audit.ActorFrom(ctx).String()
	if len(a) > 200 {
		a = a[:200]
	}
	return a
}

// --- the port ---------------------------------------------------------------------------------------------------------

// tokensPort implements contracts.Tokens.
type tokensPort struct{ s *service }

var _ contracts.Tokens = tokensPort{}

func (p tokensPort) Charge(ctx context.Context, tenantID uuid.UUID, in contracts.TokenCharge) (contracts.TokenResult, error) {
	return p.s.charge(ctx, tenantID, in)
}

func (p tokensPort) Reserve(ctx context.Context, tenantID uuid.UUID, in contracts.TokenCharge) (contracts.TokenResult, error) {
	return p.s.reserve(ctx, tenantID, in)
}

func (p tokensPort) Settle(ctx context.Context, tenantID uuid.UUID, in contracts.TokenSettle) (contracts.TokenResult, error) {
	return p.s.settle(ctx, tenantID, in)
}

func (p tokensPort) Release(ctx context.Context, tenantID uuid.UUID, action, actionID string) (contracts.TokenResult, error) {
	return p.s.release(ctx, tenantID, action, actionID)
}

func (p tokensPort) Balance(ctx context.Context, tenantID uuid.UUID) (contracts.TokenBalance, error) {
	return p.s.balance(ctx, tenantID)
}

// --- charge -------------------------------------------------------------------------------------------------------------

// countToken counts a metered call's outcome (billing_tokens_metered_total{action, outcome}).
func (s *service) countToken(res contracts.TokenResult, err error) {
	outcome := "charged"
	switch {
	case contracts.IsTokensExhausted(err):
		outcome = "refused"
	case err != nil:
		outcome = "error"
	case res.FailOpen:
		outcome = "fail_open"
	case !res.Metered:
		outcome = orStr(res.Reason, "unmetered")
	case res.Replayed:
		outcome = "replayed"
	case res.WouldRefuse:
		outcome = "would_refuse"
	case res.Debt > 0:
		outcome = "debt"
	}
	inc(s.met.tokens, res.Action, outcome)
}

// charge meters a one-step action (contracts.Tokens.Charge).
func (s *service) charge(ctx context.Context, tenantID uuid.UUID, in contracts.TokenCharge) (res contracts.TokenResult, err error) {
	defer func() { s.countToken(res, err) }()
	res = contracts.TokenResult{Action: in.Action, ActionID: in.ActionID}
	if err := checkTokenInput(in.Action, in.ActionID, in.Units); err != nil {
		return res, err
	}
	op, err := s.prepare(ctx, tenantID, in.Action)
	if err != nil {
		return s.failOpen(ctx, tenantID, res, retryPayload{Op: "charge", Action: in.Action, ActionID: in.ActionID, Units: in.Units}, 0, "", err)
	}
	res.Mode = op.mode
	if op.reason != "" {
		res.Reason = op.reason
		return res, nil
	}
	res.Tokens = op.action.cost(op.country) * max(in.Units, 1)
	var cross balanceCross
	res, cross, err = s.chargeCore(ctx, tenantID, op, in, res)
	if err != nil {
		if contracts.IsTokensExhausted(err) {
			return res, err
		}
		return s.failOpen(ctx, tenantID, res, retryPayload{Op: "charge", Action: in.Action, ActionID: in.ActionID, Units: in.Units}, res.Tokens, op.mode, err)
	}
	s.afterBalance(ctx, tenantID, op, cross)
	return res, nil
}

// balanceCross is how a balance moved across the notice thresholds.
type balanceCross struct {
	before, after contracts.TokenBalance
}

func (c balanceCross) low() bool   { return c.after.Low && !c.before.Low && !c.after.Empty }
func (c balanceCross) empty() bool { return c.after.Empty && !c.before.Empty }

// chargeCore runs a charge in the workspace's transaction. A refusal (enforce, not started) writes nothing.
func (s *service) chargeCore(ctx context.Context, tenantID uuid.UUID, op tokenOp, in contracts.TokenCharge, res contracts.TokenResult) (contracts.TokenResult, balanceCross, error) {
	var cross balanceCross
	refused := false
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		if inc, err := s.included(ctx, tx, tenantID, op); err != nil || inc {
			if inc {
				res.Reason = contracts.TokenReasonIncluded
			}
			return err
		}
		kinds := []string{LedgerConsume, LedgerDebt, LedgerWouldRefuse}
		lower, higher, isPair := op.cfg.Pricing.pair(in.Action)
		if isPair {
			kinds = append(kinds, LedgerSettle) // a conversation settled by a turn is the same charge
		}
		rows, err := s.st.actionRows(ctx, tx, tenantID, in.Action, in.ActionID, kinds...)
		if err != nil {
			return err
		}
		var paid convPaid
		if isPair {
			if paid, err = s.st.conversationPaid(ctx, tx, tenantID, lower.Code, higher.Code, in.ActionID); err != nil {
				return err
			}
		}
		if len(rows) > 0 || (isPair && paid.billed == higher.Code) {
			// a repeat, or an auto-reply of a conversation already charged as an AI chat (never both)
			res = replayed(res, rows)
			res.Billed = paid.billed
			b, err := s.balanceTx(ctx, tx, tenantID, op)
			res.Available = b.Available
			return err
		}
		if isPair && in.Action == higher.Code && paid.billed == lower.Code {
			// an upgrade: the conversation paid the cheaper action already and pays only the difference
			res.Tokens = max(res.Tokens-paid.lowerTokens, 0)
			op.rowReason = reasonUpgradePrefix + lower.Code
		}
		before, err := s.balanceTx(ctx, tx, tenantID, op)
		if err != nil {
			return err
		}
		cost := res.Tokens
		take := min(cost, max(before.Available, 0))
		if take < cost && op.mode == contracts.TokenModeEnforce && !in.Started {
			refused = true
			res.Available = before.Available
			return nil
		}
		res.Metered = true
		got, err := s.spend(ctx, tx, tenantID, op, LedgerConsume, in.Action, in.ActionID, take)
		if err != nil {
			return err
		}
		res.Charged = got
		if short := cost - got; short > 0 {
			kind := LedgerWouldRefuse
			if op.mode == contracts.TokenModeEnforce {
				kind, res.Debt = LedgerDebt, short
			} else {
				res.WouldRefuse = true
			}
			if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: kind, Action: in.Action,
				ActionID: in.ActionID, Tokens: -short, Mode: op.mode, Actor: op.actor, Reason: op.rowReason}); err != nil {
				return err
			}
		}
		if isPair {
			res.Billed = in.Action
		}
		after, err := s.balanceTx(ctx, tx, tenantID, op)
		if err != nil {
			return err
		}
		res.Available, cross = after.Available, balanceCross{before: before, after: after}
		return nil
	})
	if err != nil {
		return res, cross, err
	}
	if refused {
		return res, cross, contracts.ErrTokensExhausted(in.Action, res.Tokens, res.Available)
	}
	return res, cross, nil
}

// replayed rebuilds a result from an action's earlier rows (an idempotent repeat).
func replayed(res contracts.TokenResult, rows []LedgerEntry) contracts.TokenResult {
	res.Replayed, res.Metered = true, true
	for _, r := range rows {
		switch r.Kind {
		case LedgerConsume, LedgerSettle:
			res.Charged += -r.Tokens
		case LedgerDebt:
			res.Debt += -r.Tokens
		case LedgerWouldRefuse:
			res.WouldRefuse = true
		case LedgerReserve:
			res.Held += -r.Tokens
		}
	}
	return res
}

// included reports whether the workspace's tiers include the action (metered_only_without_feature).
func (s *service) included(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, op tokenOp) (bool, error) {
	f := op.action.MeteredOnlyWithoutFeature
	if f == "" {
		return false, nil
	}
	feats, err := s.tierFeatures(ctx, tx, tenantID, op.cfg.Pricing)
	if err != nil {
		return false, err
	}
	return feats[f], nil
}

// tierFeatures is the union of the workspace's tiers' features.
func (s *service) tierFeatures(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, pr PricingSettings) (map[string]bool, error) {
	tiers, err := s.st.tiers(ctx, tx, tenantID, false)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, wt := range tiers {
		if t, _, ok := pr.tier(wt.Tier); ok {
			for _, f := range t.Features {
				out[f] = true
			}
		}
	}
	return out, nil
}

// spend takes up to want tokens from the workspace's buckets in spending order (rows of kind consume or settle),
// recognising each bucket's value per token. It returns the tokens taken.
func (s *service) spend(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, op tokenOp, kind, action, actionID string, want int64) (int64, error) {
	if want <= 0 {
		return 0, nil
	}
	bs, err := s.st.spendable(ctx, tx, tenantID, op.now)
	if err != nil {
		return 0, err
	}
	sortSpending(bs, op.cfg.Pricing)
	var taken int64
	for i := range bs {
		if taken >= want {
			break
		}
		b := &bs[i]
		take := min(b.TokensLeft, want-taken)
		if take <= 0 {
			continue
		}
		recognised := takeFrom(b, take)
		if err := s.st.updateBucket(ctx, tx, *b, op.now); err != nil {
			return taken, err
		}
		id := b.ID
		ok, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: kind, Action: action, ActionID: actionID,
			BucketID: &id, Tokens: -take, ValueMinor: recognised, Currency: b.Currency, Source: b.Source, Mode: modeOrNil(op.mode), Actor: op.actor,
			Reason: op.rowReason})
		if err != nil {
			return taken, err
		}
		if !ok {
			return taken, fmt.Errorf("billing: token ledger row of %s %s already exists", action, actionID)
		}
		taken += take
	}
	return taken, nil
}

func modeOrNil(m string) string {
	if m == contracts.TokenModeShadow || m == contracts.TokenModeEnforce {
		return m
	}
	return ""
}

// sortSpending orders buckets: the catalogue's source order, then rolled-over plan tokens before the period's own (they
// never roll over again; D-1131), then the soonest expiry, then the oldest.
func sortSpending(bs []Bucket, pr PricingSettings) {
	sort.SliceStable(bs, func(i, j int) bool {
		ri, rj := pr.sourceRank(bs[i].Source), pr.sourceRank(bs[j].Source)
		if ri != rj {
			return ri < rj
		}
		if oi, oj := bs[i].isRollover(), bs[j].isRollover(); oi != oj {
			return oi
		}
		if !bs[i].ExpiresAt.Equal(bs[j].ExpiresAt) {
			return bs[i].ExpiresAt.Before(bs[j].ExpiresAt)
		}
		if !bs[i].CreatedAt.Equal(bs[j].CreatedAt) {
			return bs[i].CreatedAt.Before(bs[j].CreatedAt)
		}
		return bs[i].ID.String() < bs[j].ID.String()
	})
}

// takeFrom removes take tokens from b and returns the value recognised: pro rata over what the bucket still holds
// (the deferred value kept is floor(left after × value left / left before)), so the rows of a bucket add up to its value
// exactly, also after a partial refund changed its value per token.
func takeFrom(b *Bucket, take int64) int64 {
	before, left := b.ValueLeftMinor, b.TokensLeft
	b.TokensLeft -= take
	b.ValueLeftMinor = heldValue(b.TokensLeft, before, left)
	return before - b.ValueLeftMinor
}

// heldValue is floor(left × value / granted) without overflow.
func heldValue(left, value, granted int64) int64 {
	if value == 0 || granted <= 0 || left <= 0 {
		return 0
	}
	n := new(big.Int).Mul(big.NewInt(left), big.NewInt(value))
	return n.Quo(n, big.NewInt(granted)).Int64()
}

// --- balance ------------------------------------------------------------------------------------------------------------

// balanceTx computes the workspace's balance inside a token transaction.
func (s *service) balanceTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, op tokenOp) (contracts.TokenBalance, error) {
	left, held, err := s.st.totals(ctx, tx, tenantID, op.now)
	if err != nil {
		return contracts.TokenBalance{}, err
	}
	debts, err := s.st.debts(ctx, tx, tenantID)
	if err != nil {
		return contracts.TokenBalance{}, err
	}
	var debt int64
	for _, d := range debts {
		debt += d.Owed
	}
	allowance, err := s.st.allowance(ctx, tx, tenantID, op.now)
	if err != nil {
		return contracts.TokenBalance{}, err
	}
	b := contracts.TokenBalance{Mode: op.mode, Left: left, Held: held, Debt: debt, Allowance: allowance, Available: max(left-held-debt, 0)}
	b.LowAt = op.cfg.Tokens.lowAt(allowance)
	b.Empty = b.Available <= 0
	b.Low = b.Available < b.LowAt
	return b, nil
}

// balance is contracts.Tokens.Balance.
func (s *service) balance(ctx context.Context, tenantID uuid.UUID) (contracts.TokenBalance, error) {
	cfg, err := s.tokenSettings(ctx, tenantID)
	if err != nil {
		return contracts.TokenBalance{}, err
	}
	op := tokenOp{cfg: cfg, now: s.clock(ctx)}
	op.mode, _ = s.tokenMode(ctx, tenantID, cfg.Tokens)
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (contracts.TokenBalance, error) {
		return s.balanceTx(ctx, tx, tenantID, op)
	})
}

// --- reservations -------------------------------------------------------------------------------------------------------

const (
	defaultReserveTTL = 6 * time.Hour
	maxReserveTTL     = 48 * time.Hour
)

// reserve holds an action's tokens (contracts.Tokens.Reserve).
func (s *service) reserve(ctx context.Context, tenantID uuid.UUID, in contracts.TokenCharge) (res contracts.TokenResult, err error) {
	defer func() { s.countToken(res, err) }()
	res = contracts.TokenResult{Action: in.Action, ActionID: in.ActionID}
	if err := checkTokenInput(in.Action, in.ActionID, in.Units); err != nil {
		return res, err
	}
	holdID := orStr(in.HoldID, in.ActionID) // the reservation's own key (a conversation's turn holds under its own id)
	if err := checkTokenInput(in.Action, holdID, 0); err != nil {
		return res, err
	}
	op, err := s.prepare(ctx, tenantID, in.Action)
	if err != nil {
		// a hold that cannot be made is not queued: the action proceeds and its Settle charges it as started
		return s.failOpen(ctx, tenantID, res, retryPayload{}, 0, "", err)
	}
	res.Mode = op.mode
	if op.reason != "" {
		res.Reason = op.reason
		return res, nil
	}
	units := max(in.Units, 1)
	hold := op.action.holdPerUnit(op.country) * units
	res.Tokens = op.action.cost(op.country) * units
	ttl := in.TTL
	if ttl <= 0 {
		ttl = defaultReserveTTL
	}
	ttl = min(ttl, maxReserveTTL)
	refused := false
	var cross balanceCross
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		if inc, err := s.included(ctx, tx, tenantID, op); err != nil || inc {
			if inc {
				res.Reason = contracts.TokenReasonIncluded
			}
			return err
		}
		if r, err := s.st.reservation(ctx, tx, tenantID, in.Action, holdID, false); err == nil {
			res.Replayed, res.Metered, res.Held = true, true, r.Tokens
			if r.State != ResHeld {
				res.Held = 0
			}
			b, err := s.balanceTx(ctx, tx, tenantID, op)
			res.Available = b.Available
			return err
		} else if !apperr.IsNotFound(err) {
			return err
		}
		if lower, higher, ok := op.cfg.Pricing.pair(in.Action); ok {
			// a customer conversation is charged at the highest type used in it, never both: hold only what it has not paid
			paid, err := s.st.conversationPaid(ctx, tx, tenantID, lower.Code, higher.Code, in.ActionID)
			if err != nil {
				return err
			}
			res.Billed = paid.billed
			switch {
			case paid.billed == in.Action || paid.billed == higher.Code: // paid at this type or above: nothing to hold
				res.Replayed, res.Metered, res.Tokens = true, true, 0
				b, err := s.balanceTx(ctx, tx, tenantID, op)
				res.Available = b.Available
				return err
			case in.Action == higher.Code && paid.billed == lower.Code: // an upgrade holds the difference
				hold, res.Tokens = max(hold-paid.lowerTokens, 0), max(res.Tokens-paid.lowerTokens, 0)
			}
		}
		before, err := s.balanceTx(ctx, tx, tenantID, op)
		if err != nil {
			return err
		}
		held := min(hold, max(before.Available, 0))
		if held < hold {
			if op.mode == contracts.TokenModeEnforce {
				refused, res.Available = true, before.Available
				return nil
			}
			res.WouldRefuse = true
			if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: LedgerWouldRefuse,
				Action: in.Action, ActionID: holdID, Tokens: -(hold - held), Mode: op.mode, Actor: op.actor, Reason: reasonHold}); err != nil {
				return err
			}
		}
		r := Reservation{ID: ids.New(), TenantID: tenantID, Action: in.Action, ActionID: holdID, Units: units, Tokens: held, Mode: op.mode,
			State: ResHeld, ExpiresAt: op.now.Add(ttl), CreatedAt: op.now}
		if err := s.st.insertReservation(ctx, tx, r); err != nil {
			return err
		}
		if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: LedgerReserve, Action: in.Action,
			ActionID: holdID, Tokens: -held, Mode: op.mode, Actor: op.actor}); err != nil {
			return err
		}
		res.Metered, res.Held = true, held
		after, err := s.balanceTx(ctx, tx, tenantID, op)
		res.Available, cross = after.Available, balanceCross{before: before, after: after}
		return err
	})
	if err != nil {
		return s.failOpen(ctx, tenantID, res, retryPayload{}, hold, op.mode, err)
	}
	if refused {
		return res, contracts.ErrTokensExhausted(in.Action, hold, res.Available)
	}
	s.afterBalance(ctx, tenantID, op, cross)
	return res, nil
}

// settle consumes a reservation's actual size (contracts.Tokens.Settle).
func (s *service) settle(ctx context.Context, tenantID uuid.UUID, in contracts.TokenSettle) (res contracts.TokenResult, err error) {
	defer func() { s.countToken(res, err) }()
	res = contracts.TokenResult{Action: in.Action, ActionID: in.ActionID}
	if err := checkTokenInput(in.Action, in.ActionID, in.Units); err != nil {
		return res, err
	}
	if in.ExtraUnits < 0 || in.ExtraUnits > 1_000_000 {
		return res, apperr.Invalid("invalid token request", apperr.Field("extra_units", "invalid", "0..1000000"))
	}
	// the hold this settlement frees: (Action, ActionID) unless the caller held under another key (a conversation's turn)
	holdAction, holdID := orStr(in.HoldAction, in.Action), orStr(in.HoldID, in.ActionID)
	if err := checkTokenInput(holdAction, holdID, 0); err != nil {
		return res, err
	}
	ownKey := holdAction == in.Action && holdID == in.ActionID
	retry := retryPayload{Op: "settle", Action: in.Action, ActionID: in.ActionID, Units: in.Units, ExtraUnits: in.ExtraUnits}
	if !ownKey {
		retry.HoldAction, retry.HoldID = holdAction, holdID
	}
	op, err := s.prepare(ctx, tenantID, in.Action)
	if err != nil {
		return s.failOpen(ctx, tenantID, res, retry, 0, "", err)
	}
	res.Mode = op.mode
	if op.reason != "" {
		res.Reason = op.reason
		// nothing to charge: a hold made for it (or, for a conversation's turn, for the other action of its pair) is freed
		// now rather than when it expires
		if _, err := s.release(ctx, tenantID, holdAction, holdID); err != nil {
			s.d.Log.Warn("billing: free the hold of an unmetered settlement", "tenant_id", tenantID, "action", holdAction, "err", err)
		}
		return res, nil
	}
	var cross balanceCross
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		if inc, err := s.included(ctx, tx, tenantID, op); err != nil || inc {
			if inc {
				res.Reason = contracts.TokenReasonIncluded
			}
			return err
		}
		// a consume row counts too: an action charged in one step and settled later under the same id (an AI chat metered
		// before closer held its chats) is never charged twice
		rows, err := s.st.actionRows(ctx, tx, tenantID, in.Action, in.ActionID, LedgerSettle, LedgerConsume, LedgerDebt, LedgerWouldRefuse)
		if err != nil {
			return err
		}
		r, rerr := s.st.reservation(ctx, tx, tenantID, holdAction, holdID, true)
		if rerr != nil && !apperr.IsNotFound(rerr) {
			return rerr
		}
		var paid convPaid
		lower, higher, isPair := op.cfg.Pricing.pair(in.Action)
		if isPair {
			if paid, err = s.st.conversationPaid(ctx, tx, tenantID, lower.Code, higher.Code, in.ActionID); err != nil {
				return err
			}
			res.Billed = paid.billed
		}
		// already charged: a repeat (its hold settled, or none and rows exist), another turn's hold that finds the action
		// charged under its id, or an auto-reply of a conversation already charged as an AI chat (never both); a hold
		// still held is freed, nothing is charged again
		settledHold := rerr == nil && r.State == ResSettled
		charged := len(rows) > 0 && rerr != nil
		if !ownKey && !charged {
			charged = slices.ContainsFunc(rows, func(e LedgerEntry) bool { return e.Reason != reasonHold })
		}
		superseded := isPair && (paid.billed == higher.Code || paid.billed == in.Action)
		if settledHold || charged || superseded {
			res = replayed(res, rows)
			if rerr == nil && r.State == ResHeld {
				if err := s.freeHold(ctx, tx, op, r, ResReleased, "already charged"); err != nil {
					return err
				}
				if err := s.repayDebts(ctx, tx, tenantID, op); err != nil {
					return err
				}
			}
			b, err := s.balanceTx(ctx, tx, tenantID, op)
			res.Available = b.Available
			return err
		}
		upgradeFrom := int64(0)
		if isPair && in.Action == higher.Code && paid.billed == lower.Code {
			// an upgrade: the conversation paid the cheaper action already and pays only the difference
			upgradeFrom, op.rowReason = paid.lowerTokens, reasonUpgradePrefix+lower.Code
		}
		units := in.Units
		if units <= 0 {
			units = 1
			if rerr == nil {
				units = r.Units
			}
		}
		cost := op.action.cost(op.country) * units
		if in.ExtraUnits > 0 && op.action.Extra != nil {
			cost += op.action.Extra.Tokens * in.ExtraUnits
		}
		cost = max(cost-upgradeFrom, 0)
		res.Tokens = cost
		before, err := s.balanceTx(ctx, tx, tenantID, op)
		if err != nil {
			return err
		}
		own := int64(0) // this reservation's hold is freed by the settlement
		if rerr == nil && r.State == ResHeld && r.ExpiresAt.After(op.now) {
			own = r.Tokens
		}
		avail := max(before.Left-(before.Held-own)-before.Debt, 0)
		res.Metered = true
		got, err := s.spend(ctx, tx, tenantID, op, LedgerSettle, in.Action, in.ActionID, min(cost, avail))
		if err != nil {
			return err
		}
		res.Charged = got
		if short := cost - got; short > 0 {
			kind := LedgerWouldRefuse
			if op.mode == contracts.TokenModeEnforce {
				kind, res.Debt = LedgerDebt, short // the action already happened
			} else {
				res.WouldRefuse = true
			}
			if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: kind, Action: in.Action,
				ActionID: in.ActionID, Tokens: -short, Mode: op.mode, Actor: op.actor, Reason: op.rowReason}); err != nil {
				return err
			}
		}
		if isPair {
			res.Billed = in.Action
		}
		if rerr == nil {
			if r.State == ResHeld {
				if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: LedgerRelease,
					Action: r.Action, ActionID: r.ActionID, Tokens: r.Tokens, Mode: op.mode, Actor: op.actor, Reason: "settled"}); err != nil {
					return err
				}
			}
			r.State, r.SettledTokens = ResSettled, &cost
			if err := s.st.updateReservation(ctx, tx, r, op.now); err != nil {
				return err
			}
		}
		if err := s.repayDebts(ctx, tx, tenantID, op); err != nil {
			return err
		}
		after, err := s.balanceTx(ctx, tx, tenantID, op)
		res.Available, cross = after.Available, balanceCross{before: before, after: after}
		return err
	})
	if err != nil {
		return s.failOpen(ctx, tenantID, res, retry, res.Tokens, op.mode, err)
	}
	s.afterBalance(ctx, tenantID, op, cross)
	return res, nil
}

// release frees a reservation (contracts.Tokens.Release).
func (s *service) release(ctx context.Context, tenantID uuid.UUID, action, actionID string) (contracts.TokenResult, error) {
	res := contracts.TokenResult{Action: action, ActionID: actionID}
	if err := checkTokenInput(action, actionID, 0); err != nil {
		return res, err
	}
	cfg, err := s.tokenSettings(ctx, tenantID)
	if err != nil {
		return s.failOpen(ctx, tenantID, res, retryPayload{Op: "release", Action: action, ActionID: actionID}, 0, "", err)
	}
	op := tokenOp{cfg: cfg, actor: actorString(ctx), now: s.clock(ctx)}
	op.mode, _ = s.tokenMode(ctx, tenantID, cfg.Tokens)
	res.Mode = op.mode
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		r, err := s.st.reservation(ctx, tx, tenantID, action, actionID, true)
		if apperr.IsNotFound(err) {
			return nil // never reserved (or not metered): nothing to free
		}
		if err != nil {
			return err
		}
		res.Metered = true
		if r.State != ResHeld {
			res.Replayed = true
		} else {
			if err := s.freeHold(ctx, tx, op, r, ResReleased, "released"); err != nil {
				return err
			}
			if err := s.repayDebts(ctx, tx, tenantID, op); err != nil {
				return err
			}
		}
		b, err := s.balanceTx(ctx, tx, tenantID, op)
		res.Available = b.Available
		return err
	})
	if err != nil {
		return s.failOpen(ctx, tenantID, res, retryPayload{Op: "release", Action: action, ActionID: actionID}, 0, op.mode, err)
	}
	return res, nil
}

// freeHold ends a held reservation (released or expired) with its release row.
func (s *service) freeHold(ctx context.Context, tx pgx.Tx, op tokenOp, r Reservation, state, reason string) error {
	if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: r.TenantID, At: op.now, Kind: LedgerRelease, Action: r.Action,
		ActionID: r.ActionID, Tokens: r.Tokens, Mode: modeOrNil(r.Mode), Actor: op.actor, Reason: reason}); err != nil {
		return err
	}
	r.State = state
	return s.st.updateReservation(ctx, tx, r, op.now)
}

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
