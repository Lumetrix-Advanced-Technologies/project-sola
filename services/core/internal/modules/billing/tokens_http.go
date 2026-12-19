package billing

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// The action-token API of a workspace (ADR-0027 §11):
//
//	GET  /v1/billing/tokens                         balance, buckets, tiers, the last 30 days by action, packs (read roles)
//	GET  /v1/billing/tokens/usage?from=&to=         per action and day in the workspace's time zone (read roles)
//	GET  /v1/billing/tokens/statement?from=&to=     the ledger rows (read roles)
//	POST /v1/billing/tokens/packs/{code}/checkout   buy a pack: invoice kind tokens + where to pay (owner)
//	POST /v1/billing/tokens/buckets/{id}/refund     refund an untouched pack within 3 business days (owner; D-1133)

func (m *Module) tokenRoutes(r chi.Router) {
	read, manage := gate(PermRead, readRoles), gate(PermManage, manageRoles)
	r.With(read).Get("/tokens", httpx.H(m.getTokens))
	r.With(read).Get("/tokens/usage", httpx.H(m.getTokenUsage))
	r.With(read).Get("/tokens/statement", httpx.H(m.getTokenStatement))
	r.With(manage).Post("/tokens/packs/{code}/checkout", httpx.H(m.postPackCheckout))
	r.With(manage).Post("/tokens/buckets/{id}/refund", httpx.H(m.postPackRefund))
}

// TierHeld is a tier the workspace holds, with its catalogue names.
type TierHeld struct {
	WorkspaceTier
	ProductName     string `json:"product_name"`
	TierName        string `json:"tier_name"`
	TokensPerPeriod int64  `json:"tokens_per_period"`
}

// ActionUsage is one action's use over a span.
type ActionUsage struct {
	Action      string `json:"action"`
	Name        string `json:"name,omitempty"`
	Count       int64  `json:"count"`  // distinct actions metered
	Tokens      int64  `json:"tokens"` // tokens they cost (charged + debt)
	WouldRefuse int64  `json:"would_refuse"`
}

// TokensView answers GET /v1/billing/tokens.
type TokensView struct {
	Mode          string                 `json:"mode"`
	Balance       contracts.TokenBalance `json:"balance"`
	Currency      string                 `json:"currency"`
	CatalogStatus string                 `json:"catalog_status"`
	Tiers         []TierHeld             `json:"tiers"`
	Buckets       []Bucket               `json:"buckets"`
	Last30Days    []ActionUsage          `json:"last_30_days"`
	Packs         []PackView             `json:"packs"`
	// Rules the console shows next to the balance.
	ConsumptionOrder    []string `json:"consumption_order"`
	PackExpiryDays      int      `json:"pack_expiry_days"`
	FreeStartExpiryDays int      `json:"free_start_expiry_days"`
	// PlanRollover: unused plan tokens carry over once (D-1131); PackRefundBusinessDays: an untouched pack is refundable on
	// request within this many business days (D-1133).
	PlanRollover           PlanRollover `json:"plan_rollover"`
	PackRefundBusinessDays int          `json:"pack_refund_business_days"`
	Notes                  []string     `json:"notes"`
}

func (m *Module) getTokens(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.tokensView(r.Context(), tid)
	if err != nil {
		return err
	}
	v.Buckets = publicBuckets(v.Buckets)
	return httpx.OK(w, v)
}

// The workspace's own token views (GET /v1/billing/tokens and its statement) name the Owletly team for what an operator
// did, with a neutral reason: an operator's identity and internal notes stay in ops (billing.token_statement) and the
// audit log (review 2026-12-11).
const teamActor = "Owletly team"

func byOperator(actor string) bool { return strings.HasPrefix(actor, audit.ActorPlatformAdmin+":") }

// publicActor is an actor as the workspace sees it: an operator is the Owletly team, the system is "system".
func publicActor(actor string) string {
	switch {
	case byOperator(actor):
		return teamActor
	case strings.HasPrefix(actor, audit.ActorSystem+":"):
		return audit.ActorSystem
	}
	return actor
}

// publicBuckets hides operators and their reasons from the workspace's buckets.
func publicBuckets(bs []Bucket) []Bucket {
	out := make([]Bucket, len(bs))
	for i, b := range bs {
		if byOperator(b.CreatedBy) {
			b.Reason = "granted by the Owletly team"
			if b.GrantKind != "" {
				b.Reason += " (" + b.GrantKind + ")"
			}
		}
		b.CreatedBy = publicActor(b.CreatedBy)
		out[i] = b
	}
	return out
}

// publicLedger hides operators and their reasons from the workspace's ledger rows.
func publicLedger(rows []LedgerEntry) []LedgerEntry {
	out := make([]LedgerEntry, len(rows))
	for i, r := range rows {
		if byOperator(r.Actor) {
			switch r.Kind {
			case LedgerGrant:
				r.Reason = "granted by the Owletly team"
			case LedgerAdjust:
				r.Reason = "corrected by the Owletly team"
			}
		}
		r.Actor = publicActor(r.Actor)
		out[i] = r
	}
	return out
}

// rolloverAllowance is a plan rollover's cap in words: "one month's allowance", "2 months' allowance" (N-11: the cap is
// the catalogue's buckets.plan_rollover.cap_months, never a fixed month).
func rolloverAllowance(capMonths int) string {
	if capMonths <= 1 {
		return "one month's allowance"
	}
	return fmt.Sprintf("%d months' allowance", capMonths)
}

// businessDaysText writes a refund window: "1 business day", "3 business days" (BUG-0983: the plural was fixed, so a
// one-day window read "1 business days").
func businessDaysText(n int) string {
	if n == 1 {
		return "1 business day"
	}
	return fmt.Sprintf("%d business days", n)
}

// tokensView builds GET /v1/billing/tokens.
func (s *service) tokensView(ctx context.Context, tenantID uuid.UUID) (TokensView, error) {
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil {
		return TokensView{}, err
	}
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return TokensView{}, err
	}
	if op.mode != contracts.TokenModeOff {
		if err := s.ensureTiers(ctx, tenantID); err != nil {
			return TokensView{}, err
		}
	}
	pr := op.cfg.Pricing
	cal, err := s.refundCalendar(ctx, tenantID)
	if err != nil {
		return TokensView{}, err
	}
	v := TokensView{Mode: op.mode, Currency: sub.Currency, CatalogStatus: pr.Status, Tiers: []TierHeld{}, Buckets: []Bucket{},
		Last30Days: []ActionUsage{}, Packs: []PackView{}, ConsumptionOrder: pr.Buckets.ConsumptionOrder,
		PackExpiryDays: pr.Buckets.PackExpiryDays, FreeStartExpiryDays: pr.Buckets.FreeStartExpiryDays,
		PlanRollover:           PlanRollover{Enabled: pr.Buckets.PlanRollover.Enabled, CapMonths: pr.Buckets.PlanRollover.CapMonths},
		PackRefundBusinessDays: pr.Refunds.UnusedPackRefundBusinessDays,
		Notes: []string{
			"Action tokens pay only for Owletly's own services. They are not money: not transferable between workspaces and not redeemable for cash.",
			"Taking orders, checkout pages, stock sync and the basic fraud check never use tokens.",
		}}
	if r := pr.Buckets.PlanRollover; r.Enabled {
		v.Notes = append(v.Notes, fmt.Sprintf("Unused plan tokens carry over once into the next period, up to %s of your plan, and are spent first; then they end.",
			rolloverAllowance(r.CapMonths)))
	}
	if n := pr.Refunds.UnusedPackRefundBusinessDays; n > 0 {
		v.Notes = append(v.Notes, fmt.Sprintf("A token pack you have not used is refundable on request within %s of buying it.", businessDaysText(n)))
	}
	if tc := pr.tokenCatalog(sub.Currency, "", nil); tc != nil {
		v.Packs = tc.Packs
	}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if v.Balance, err = s.balanceTx(ctx, tx, tenantID, op); err != nil {
			return err
		}
		ts, err := s.st.tiers(ctx, tx, tenantID, false)
		if err != nil {
			return err
		}
		for _, t := range ts {
			h := TierHeld{WorkspaceTier: t}
			if ct, p, ok := pr.tier(t.Tier); ok {
				h.ProductName, h.TierName, h.TokensPerPeriod = p.Name, ct.Name, ct.TokensPerPeriod*int64(max(t.Quantity, 1))
			}
			v.Tiers = append(v.Tiers, h)
		}
		if v.Buckets, err = s.st.buckets(ctx, tx, tenantID, false, 50); err != nil {
			return err
		}
		for i := range v.Buckets {
			v.Buckets[i].Rollover = v.Buckets[i].isRollover()
		}
		if err := s.refundablePacks(ctx, tx, tenantID, pr, cal, v.Buckets, op.now); err != nil {
			return err
		}
		days, err := s.st.usage(ctx, tx, tenantID, op.now.AddDate(0, 0, -30), op.now.Add(time.Second), "UTC", pr)
		if err != nil {
			return err
		}
		v.Last30Days = totalsByAction(days, pr)
		return nil
	})
	return v, err
}

// TokenUsageDay is one action on one day.
type TokenUsageDay struct {
	Date string `json:"date"` // YYYY-MM-DD in the workspace's time zone
	ActionUsage
}

// TokenUsageView answers GET /v1/billing/tokens/usage.
type TokenUsageView struct {
	From     time.Time       `json:"from"`
	To       time.Time       `json:"to"`
	Timezone string          `json:"timezone"`
	Days     []TokenUsageDay `json:"days"`
	Totals   []ActionUsage   `json:"totals"`
}

// span parses ?from=&to= (RFC 3339 or YYYY-MM-DD in loc; default the 30 days up to the end of today in loc; at most
// 366 days).
func span(r *http.Request, now time.Time, loc *time.Location) (time.Time, time.Time, error) {
	local := now.In(loc)
	now = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)
	parse := func(key string, def time.Time) (time.Time, error) {
		raw := r.URL.Query().Get(key)
		if raw == "" {
			return def, nil
		}
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			return t, nil
		}
		if t, err := time.ParseInLocation("2006-01-02", raw, loc); err == nil {
			return t, nil
		}
		return time.Time{}, apperr.Invalid("invalid "+key, apperr.Field(key, "invalid", "an RFC 3339 time or a YYYY-MM-DD date"))
	}
	to, err := parse("to", now)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	from, err := parse("from", to.AddDate(0, 0, -30))
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if !from.Before(to) || to.Sub(from) > 366*24*time.Hour {
		return time.Time{}, time.Time{}, apperr.Invalid("invalid span", apperr.Field("from", "invalid", "from before to, at most 366 days"))
	}
	return from, to, nil
}

func (m *Module) getTokenUsage(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	s := m.svc
	cfg, err := s.tokenSettings(r.Context(), tid)
	if err != nil {
		return err
	}
	tz := "UTC"
	if prof, err := s.profile(r.Context(), tid); err == nil && prof.Timezone != "" {
		if _, lerr := time.LoadLocation(prof.Timezone); lerr == nil {
			tz = prof.Timezone
		}
	}
	loc, _ := time.LoadLocation(tz)
	from, to, err := span(r, s.now(), loc)
	if err != nil {
		return err
	}
	v := TokenUsageView{From: from, To: to, Timezone: tz, Days: []TokenUsageDay{}, Totals: []ActionUsage{}}
	err = s.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		days, err := s.st.usage(r.Context(), tx, tid, from, to, tz, cfg.Pricing)
		if err != nil {
			return err
		}
		for i := range days {
			if a, ok := cfg.Pricing.action(days[i].Action); ok {
				days[i].Name = a.Name
			}
		}
		v.Days, v.Totals = days, totalsByAction(days, cfg.Pricing)
		return nil
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// totalsByAction sums days per action (catalogue order, then by code).
func totalsByAction(days []TokenUsageDay, pr PricingSettings) []ActionUsage {
	idx := map[string]int{}
	out := []ActionUsage{}
	for _, d := range days {
		i, ok := idx[d.Action]
		if !ok {
			i = len(out)
			idx[d.Action] = i
			name := ""
			if a, ok := pr.action(d.Action); ok {
				name = a.Name
			}
			out = append(out, ActionUsage{Action: d.Action, Name: name})
		}
		out[i].Count += d.Count
		out[i].Tokens += d.Tokens
		out[i].WouldRefuse += d.WouldRefuse
	}
	return out
}

// usage sums the ledger per day (in tz) and action over [from, to): debt repayments are not usage (their debt was). A
// customer conversation counts once, under what it is billed as (founders, 2026-12-12: the highest type used in it,
// never both): the auto-reply rows of a conversation upgraded to an AI chat are the AI chat's, and the upgrade's rows add
// its tokens without counting the conversation again; a turn's hold refusal (shadow) is not the conversation's.
func (store) usage(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, from, to time.Time, tz string, pr PricingSettings) ([]TokenUsageDay, error) {
	lower, higher := pr.supersedePairs()
	rows, err := tx.Query(ctx, `WITH pairs AS (SELECT * FROM unnest($5::text[], $6::text[]) AS p(lower, higher)),
		r AS (
		  SELECT l.at, l.kind, l.action_id, l.tokens,
		    coalesce((SELECT p.higher FROM pairs p WHERE p.lower = l.action AND EXISTS (SELECT 1 FROM billing.token_ledger u
		        WHERE u.tenant_id = l.tenant_id AND u.kind IN ('consume', 'settle', 'debt', 'would_refuse') AND u.action = p.higher
		          AND u.action_id = l.action_id AND coalesce(u.reason, '') <> $7)), l.action) AS action,
		    EXISTS (SELECT 1 FROM pairs p JOIN billing.token_ledger u ON u.action = p.lower WHERE p.higher = l.action
		        AND u.tenant_id = l.tenant_id AND u.kind IN ('consume', 'settle', 'debt', 'would_refuse') AND u.action_id = l.action_id
		        AND coalesce(u.reason, '') <> $7) AS upgrade,
		    (coalesce(l.reason, '') = $7 AND (l.action = ANY($5) OR l.action = ANY($6))) AS hold
		  FROM billing.token_ledger l
		  WHERE l.tenant_id = $1 AND l.at >= $2 AND l.at < $3 AND l.action <> '' AND l.action <> 'overdraft'
		    AND l.kind IN ('consume', 'settle', 'debt', 'would_refuse'))
		SELECT to_char((at AT TIME ZONE $4)::date, 'YYYY-MM-DD'), action,
		  count(DISTINCT action_id) FILTER (WHERE kind IN ('consume', 'settle', 'debt') AND NOT upgrade),
		  coalesce(-sum(tokens) FILTER (WHERE kind IN ('consume', 'settle', 'debt')), 0),
		  count(DISTINCT action_id) FILTER (WHERE kind = 'would_refuse' AND NOT upgrade AND NOT hold)
		FROM r GROUP BY 1, 2 ORDER BY 1, 2`, tenantID, from, to, tz, lower, higher, reasonHold)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TokenUsageDay{}
	for rows.Next() {
		var d TokenUsageDay
		if err := rows.Scan(&d.Date, &d.Action, &d.Count, &d.Tokens, &d.WouldRefuse); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// TokenStatement answers GET /v1/billing/tokens/statement and the ops action billing.token_statement.
type TokenStatement struct {
	From    time.Time              `json:"from"`
	To      time.Time              `json:"to"`
	Balance contracts.TokenBalance `json:"balance"`
	Rows    []LedgerEntry          `json:"rows"`
}

func (m *Module) getTokenStatement(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	from, to, err := span(r, m.svc.now(), time.UTC)
	if err != nil {
		return err
	}
	limit := 200
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}
	st, err := m.svc.statement(r.Context(), tid, from, to, limit)
	if err != nil {
		return err
	}
	st.Rows = publicLedger(st.Rows)
	return httpx.OK(w, st)
}

// statement lists a workspace's ledger rows with its balance.
func (s *service) statement(ctx context.Context, tenantID uuid.UUID, from, to time.Time, limit int) (TokenStatement, error) {
	b, err := s.balance(ctx, tenantID)
	if err != nil {
		return TokenStatement{}, err
	}
	cfg, err := s.tokenSettings(ctx, tenantID)
	if err != nil {
		return TokenStatement{}, err
	}
	out := TokenStatement{From: from, To: to, Balance: b, Rows: []LedgerEntry{}}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if out.Rows, err = s.st.ledger(ctx, tx, tenantID, from, to, limit); err != nil {
			return err
		}
		return s.annotateConversations(ctx, tx, tenantID, cfg.Pricing, out.Rows)
	})
	return out, err
}

// annotateConversations labels a customer conversation's rows (auto_reply, ai_chat) with what the conversation is billed
// as, the highest type charged for its action id (founders, 2026-12-12: billing history says "Auto-reply" or "AI chat"
// per conversation), and marks the rows that charged only an upgrade's difference.
func (s *service) annotateConversations(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, pr PricingSettings, rows []LedgerEntry) error {
	lower, higher := pr.supersedePairs()
	if len(lower) == 0 {
		return nil
	}
	pairActions := append(append([]string{}, lower...), higher...)
	var ids []string
	for _, r := range rows {
		if slices.Contains(pairActions, r.Action) && r.Reason != reasonHold && !slices.Contains(ids, r.ActionID) {
			ids = append(ids, r.ActionID)
		}
	}
	charged, err := s.st.conversationActions(ctx, tx, tenantID, pairActions, ids)
	if err != nil {
		return err
	}
	for i := range rows {
		r := &rows[i]
		acts, ok := charged[r.ActionID]
		if !ok || !slices.Contains(pairActions, r.Action) || r.Reason == reasonHold {
			continue
		}
		for j := range lower {
			switch {
			case slices.Contains(acts, higher[j]) && (r.Action == higher[j] || r.Action == lower[j]):
				r.Billed = higher[j]
			case slices.Contains(acts, lower[j]) && r.Action == lower[j]:
				r.Billed = lower[j]
			}
		}
		r.Upgrade = strings.HasPrefix(r.Reason, reasonUpgradePrefix)
	}
	return nil
}

func (m *Module) postPackCheckout(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in PackCheckoutInput
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	out, err := m.svc.checkoutPack(r.Context(), tid, chi.URLParam(r, "code"), in)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// PackRefundRequest is POST /v1/billing/tokens/buckets/{id}/refund.
type PackRefundRequest struct {
	Reason string `json:"reason"`
}

func (m *Module) postPackRefund(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		return apperr.Invalid("invalid id", apperr.Field("id", "invalid", "a bucket id"))
	}
	var in PackRefundRequest
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	out, err := m.svc.requestPackRefund(r.Context(), tid, id, in.Reason)
	if err != nil {
		return err
	}
	out.Bucket = publicBuckets([]Bucket{out.Bucket})[0]
	return httpx.OK(w, out)
}
