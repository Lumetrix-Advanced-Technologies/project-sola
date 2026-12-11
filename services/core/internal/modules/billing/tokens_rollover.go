package billing

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// Plan token rollover (founders' D-1131 of 2026-12-11, Q-T2; pricing-v2.json buckets.plan_rollover). Exactly:
//
//   - WHEN: a plan bucket expires at the end of the plan period it was granted for (job billing.tokens_expire). The
//     workspace's tiers are re-derived first (the grant job's resync), so a plan that ended with the period (cancelled,
//     downgraded to Free start or Pay as you go, a lapsed pilot) is seen as ended.
//   - WHAT: the unused tokens of that product's plan buckets for that period (the period's grant and any upgrade top-up)
//     carry over when the workspace still holds a PLAN tier of the product; otherwise they expire as before.
//   - HOW MUCH: at most cap_months (1) × the monthly allowance of the plan held at that moment (tokens_per_period ×
//     quantity); the rest expires.
//   - ONCE: they go into one ROLLOVER bucket (source plan, marked by its dedupe key "rollover:<product>:<period start>")
//     that expires at the end of the following period (one month after the period it came from ended) and never rolls
//     over again. Within the plan source it is spent before the new period's tokens (it expires first or together).
//   - LEDGER: each source bucket gives its carried tokens with an adjust row of action "rollover" (no value); the rollover
//     bucket gets its grant row. The balance never jumps: carried tokens stay spendable.
//   - VALUE (deferred revenue follows the tokens): plan tokens carry no value while their period runs (the plan fee is
//     the period's revenue). When the period was PAID by an invoice with a line for the tier (a product plan bought or
//     renewed, ADR-0027 §3), the carried tokens take the token share of that period's net fee: net fee × carried ÷ tokens
//     granted for the period, at most carried × the biggest pack's net price per token. That share moves to deferred
//     revenue (the rollover bucket's grant row books it) and is recognised when the tokens are spent (usage) or expire
//     (breakage). An unpaid period (the pilot before charging, the alpha, an operator's tier, a v1 module subscription)
//     carries no value.

// actionRollover is the action of the adjust rows that move carried tokens out of a plan bucket.
const actionRollover = "rollover"

// rolloverKeyPrefix marks a rollover bucket (its dedupe key).
const rolloverKeyPrefix = "rollover:"

// isRollover reports whether a bucket holds rolled-over plan tokens.
func (b Bucket) isRollover() bool {
	return b.Source == SourcePlan && strings.HasPrefix(b.DedupeKey, rolloverKeyPrefix)
}

// rolloverKey is the dedupe key of the rollover bucket of a product's period.
func rolloverKey(product string, periodStart time.Time) string {
	return rolloverKeyPrefix + product + ":" + periodStart.UTC().Format(time.RFC3339)
}

// rolloverGroup is one product's plan buckets of one period expiring together.
type rolloverGroup struct {
	product     string
	periodStart time.Time
	periodEnd   time.Time
	buckets     []int // indexes into the due buckets
	left        int64
	granted     int64
	tiers       []string
}

// rolloverCandidates groups the due plan buckets that may roll over (not rollover buckets themselves, with tokens left
// and a period), by product and period.
func rolloverCandidates(bs []Bucket) []*rolloverGroup {
	byKey := map[string]*rolloverGroup{}
	var out []*rolloverGroup
	for i, b := range bs {
		if b.Source != SourcePlan || b.isRollover() || b.PeriodStart == nil || b.PeriodEnd == nil || b.State != BucketOpen {
			continue
		}
		k := b.Product + "|" + b.PeriodStart.UTC().Format(time.RFC3339)
		g, ok := byKey[k]
		if !ok {
			g = &rolloverGroup{product: b.Product, periodStart: *b.PeriodStart, periodEnd: *b.PeriodEnd}
			byKey[k] = g
			out = append(out, g)
		}
		g.buckets = append(g.buckets, i)
		g.left += b.TokensLeft
		g.granted += b.TokensGranted
		if b.PeriodEnd.After(g.periodEnd) {
			g.periodEnd = *b.PeriodEnd
		}
		if !slices.Contains(g.tiers, b.Tier) {
			g.tiers = append(g.tiers, b.Tier)
		}
	}
	return out
}

// rolloverCap is how many tokens of a product's period may carry over given the tier the workspace holds now (0 when it
// holds no plan of the product, or rollover is off).
func rolloverCap(pr PricingSettings, held []WorkspaceTier, product string) (int64, string) {
	r := pr.Buckets.PlanRollover
	if !r.Enabled {
		return 0, ""
	}
	for _, wt := range held {
		if wt.Product != product || wt.Kind != TierPlan {
			continue
		}
		t, _, ok := pr.tier(wt.Tier)
		if !ok || t.Kind != TierPlan {
			return 0, ""
		}
		return t.TokensPerPeriod * int64(max(wt.Quantity, 1)) * int64(max(r.CapMonths, 1)), wt.Tier
	}
	return 0, ""
}

// dueRolloverExists reports whether the workspace has a plan bucket due to expire that may roll over (the expiry job then
// re-derives its tiers first).
func (s *service) dueRolloverExists(ctx context.Context, tenantID uuid.UUID, now time.Time) (bool, error) {
	var ok bool
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM billing.token_buckets WHERE tenant_id=$1 AND state='open' AND source='plan'
			AND expires_at <= $2 AND tokens_left > 0 AND period_start IS NOT NULL AND coalesce(dedupe_key,'') NOT LIKE 'rollover:%')`,
			tenantID, now).Scan(&ok)
	})
	return ok, err
}

// rollOver carries the due plan buckets' unused tokens into rollover buckets inside the expiry transaction (bs are the
// due buckets, locked; their TokensLeft is lowered by what carried over, so the caller expires only the rest).
func (s *service) rollOver(ctx context.Context, tx pgx.Tx, op tokenOp, tenantID uuid.UUID, bs []Bucket) error {
	if !op.cfg.Pricing.Buckets.PlanRollover.Enabled {
		return nil
	}
	groups := rolloverCandidates(bs)
	if len(groups) == 0 {
		return nil
	}
	held, err := s.st.tiers(ctx, tx, tenantID, false)
	if err != nil {
		return err
	}
	for _, g := range groups {
		capTokens, tier := rolloverCap(op.cfg.Pricing, held, g.product)
		carry := min(g.left, capTokens)
		if carry <= 0 {
			continue
		}
		val, err := s.rolloverValue(ctx, tx, op.cfg.Pricing, tenantID, g, carry)
		if err != nil {
			return err
		}
		nb := Bucket{ID: ids.New(), TenantID: tenantID, Source: SourcePlan, Product: g.product, Tier: tier, TokensGranted: carry,
			ValueMinor: val.value, Currency: val.currency, Holder: val.holder, Account: val.account, InvoiceID: nil,
			ExpiresAt: g.periodEnd.AddDate(0, 1, 0), DedupeKey: rolloverKey(g.product, g.periodStart), CreatedBy: "system:plan_rollover",
			Reason: fmt.Sprintf("rolled over from the plan period ending %s (D-1131)", g.periodEnd.UTC().Format(time.DateOnly))}
		if nb.ValueMinor == 0 {
			nb.Currency, nb.Holder, nb.Account = "", "", ""
		}
		if !nb.ExpiresAt.After(op.now) { // a period found very late: the carried tokens still get their following period
			nb.ExpiresAt = op.now.AddDate(0, 1, 0)
		}
		ok, err := s.grantBucket(ctx, tx, op, nb)
		if err != nil {
			return err
		}
		if !ok {
			continue // rolled over already (a retried run)
		}
		// take the carried tokens from the period's buckets, the soonest expiring first
		idx := slices.Clone(g.buckets)
		sort.SliceStable(idx, func(i, j int) bool { return bs[idx[i]].ExpiresAt.Before(bs[idx[j]].ExpiresAt) })
		rest := carry
		for _, i := range idx {
			if rest <= 0 {
				break
			}
			b := &bs[i]
			move := min(b.TokensLeft, rest)
			if move <= 0 {
				continue
			}
			b.TokensLeft -= move
			b.ValueLeftMinor = heldValue(b.TokensLeft, b.ValueLeftMinor, b.TokensLeft+move)
			if err := s.st.updateBucket(ctx, tx, *b, op.now); err != nil {
				return err
			}
			id := b.ID
			if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: LedgerAdjust, Action: actionRollover,
				ActionID: nb.ID.String(), BucketID: &id, Tokens: -move, Source: b.Source, Actor: op.actor,
				Reason: "rolled over into the following period"}); err != nil {
				return err
			}
			rest -= move
		}
		if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "billing.tokens.rolled_over", "billing.token_bucket", nb.ID.String(),
			map[string]any{"product": g.product, "unused_tokens": g.left, "period_end": g.periodEnd},
			map[string]any{"carried_tokens": carry, "cap_tokens": capTokens, "expired_tokens": g.left - carry, "expires_at": nb.ExpiresAt,
				"value_minor": nb.ValueMinor, "currency": nb.Currency})); err != nil {
			return err
		}
	}
	return nil
}

// rolloverVal is the deferred value carried tokens take from their paid period.
type rolloverVal struct {
	value                     int64
	currency, holder, account string
}

// rolloverValue is the token share of the period's net plan fee for carried tokens (see the file comment): the paid
// invoices with a line of one of the group's tiers whose period covers the plan period's start; each line's net amount
// counts for the share of its invoice period the plan period covers (a yearly invoice pays twelve monthly periods).
func (s *service) rolloverValue(ctx context.Context, tx pgx.Tx, pr PricingSettings, tenantID uuid.UUID, g *rolloverGroup, carry int64) (rolloverVal, error) {
	if g.granted <= 0 {
		return rolloverVal{}, nil
	}
	rows, err := tx.Query(ctx, `SELECT `+invCols+` FROM billing.invoices WHERE tenant_id = $1 AND status = 'paid' AND plan_code = $2
		AND kind IN ('subscribe', 'renewal', 'upgrade') AND period_start <= $3 AND period_end > $3 ORDER BY paid_at DESC, id`,
		tenantID, PlanModules, g.periodStart)
	if err != nil {
		return rolloverVal{}, err
	}
	invs, err := scanInvoices(rows)
	if err != nil {
		return rolloverVal{}, err
	}
	var out rolloverVal
	var net, taxNum, taxDen int64
	for _, inv := range invs {
		span := inv.PeriodEnd.Sub(inv.PeriodStart)
		part := g.periodEnd.Sub(g.periodStart)
		if span <= 0 || part <= 0 {
			continue
		}
		for _, l := range inv.Lines {
			t, ok := tierOfItem(l.Code)
			if !ok || !slices.Contains(g.tiers, t) || l.AmountMinor <= 0 {
				continue
			}
			lineNet := l.NetMinor
			if lineNet <= 0 && inv.AmountMinor > 0 {
				lineNet = heldValue(l.AmountMinor, inv.NetMinor, inv.AmountMinor)
			}
			if part >= span {
				net += lineNet
			} else {
				net += heldValue(int64(part/time.Second), lineNet, int64(span/time.Second))
			}
			if out.currency == "" {
				out.currency, taxNum, taxDen = inv.Currency, inv.NetMinor, inv.AmountMinor
				out.account = accountOf(inv)
				out.holder = contracts.HolderOfAccount(out.account)
			}
		}
	}
	if net <= 0 || out.currency == "" {
		return rolloverVal{}, nil
	}
	value := heldValue(carry, net, g.granted)
	if big, ok := pr.biggestPack(); ok && big.Tokens > 0 {
		if price := big.Prices[out.currency]; price > 0 {
			// the biggest pack's NET price per token, with the same tax share as the plan's fee
			packNet := heldValue(carry, price, big.Tokens)
			if taxDen > 0 && taxNum > 0 {
				packNet = heldValue(packNet, taxNum, taxDen)
			}
			value = min(value, packNet)
		}
	}
	if out.holder == "" {
		out.account = ""
	}
	out.value = max(value, 0)
	return out, nil
}
