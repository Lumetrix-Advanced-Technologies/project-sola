package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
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
	Mode string `json:"mode" enum:"off,shadow,enforce" doc:"off: nothing metered. shadow: metered, shown and warned about, never refused. enforce: metered actions stop at zero (order taking never stops)."`
	// LowPercent and LowFloorTokens: the balance is low below max(LowPercent of the allowance, LowFloorTokens).
	LowPercent     int   `json:"low_percent" min:"0" max:"100" doc:"The balance is low below this share of the period's allowance plus packs (or below low_floor_tokens, whichever is higher)."`
	LowFloorTokens int64 `json:"low_floor_tokens" min:"0" max:"10000000" doc:"The balance is always low below this many tokens (1,500 ≈ 100 AI chats)."`
	// Notify: in-app and email notices of a low or empty balance, an expiring pack, unused plan tokens.
	Notify bool `json:"notify" doc:"In-app and email notices: low or empty balance, a pack expiring in 14 days, unused plan tokens 3 days before the period ends."`
	// UnmeteredActions: an operator's kill list (these actions are not metered at once).
	UnmeteredActions []string `json:"unmetered_actions" max:"60" unique:"true" elem.pattern:"^[a-z][a-z0-9_]{1,40}$" doc:"Kill list: these actions are not metered (at once)."`
	// DailyFailOpenCap: tokens per workspace and day that may proceed while billing fails (queued and charged later).
	DailyFailOpenCap int64 `json:"daily_fail_open_cap" min:"0" max:"10000000" doc:"Tokens per workspace and day that may proceed while billing fails; the charges are queued and applied later. Beyond it, enforce refuses."`
	// AlphaMonthlyTokens: the monthly grant of alpha workspaces (kind alpha, never invoiced), so the meter is exercised.
	AlphaMonthlyTokens int64 `json:"alpha_monthly_tokens" min:"0" max:"100000000" doc:"Monthly grant of alpha workspaces (kind alpha, never invoiced) while tokens are metered."`
	// GrantExpiryDays: an ops grant's default validity.
	GrantExpiryDays int `json:"grant_expiry_days" min:"1" max:"3650" doc:"Default validity of an operator's grant."`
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
		if inc, err := s.lockIncluded(ctx, tx, tenantID, op, &res); err != nil || inc {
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
			if err := s.shortfall(ctx, tx, tenantID, op, &res, in.Action, in.ActionID, short); err != nil {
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

// lockIncluded locks the workspace's tokens, then reports whether its tiers include op's action, saying so in res: the
// head of every metering transaction, which stops there for an included action.
func (s *service) lockIncluded(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, op tokenOp, res *contracts.TokenResult) (bool, error) {
	if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
		return false, err
	}
	inc, err := s.included(ctx, tx, tenantID, op)
	if inc && res != nil {
		res.Reason = contracts.TokenReasonIncluded
	}
	return inc, err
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

// shortfall records the short tokens a charge of action could not take: a debt in enforce mode (the action already
// happened), else a would-refuse row (res says which).
func (s *service) shortfall(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, op tokenOp, res *contracts.TokenResult, action, actionID string, short int64) error {
	kind := LedgerWouldRefuse
	if op.mode == contracts.TokenModeEnforce {
		kind, res.Debt = LedgerDebt, short
	} else {
		res.WouldRefuse = true
	}
	_, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: kind, Action: action,
		ActionID: actionID, Tokens: -short, Mode: op.mode, Actor: op.actor, Reason: op.rowReason})
	return err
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
