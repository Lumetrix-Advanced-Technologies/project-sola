package billing

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// Owletly's own accounts of action tokens (ADR-0027 §9): a pack paid books its net amount to deferred revenue (prepaid
// tokens); tokens spent move deferred revenue to usage revenue at the spending bucket's value per token; a paid bucket's
// remaining value becomes breakage revenue when it expires; a pack refund reverses the deferred revenue of the tokens it
// buys back, and any part of it beyond their unspent value reverses revenue already recognised (revenue_reversal rows).
// Free start, ops grants and plan tokens carry no value (a plan's fee is recognised over its period): they are counted
// as promotional tokens. Every figure is recomputed from the append-only ledger (its value column) and the buckets'
// holder (Lumetrix, the one holder: ADR-0028), settlement account and currency, so the liability at any date = Σ booked −
// Σ recognised − Σ reversed.

// tokenRevenue builds the token part of a revenue report (platform-wide read; the caller authorised a platform admin).
// Each bucket's figures follow its RAIL's bounds of the period (spans by rail; the rail is the bucket's settlement
// account's: bkash and nagad are the Bangladesh rail's, stripe the international rail's; a promotional bucket, which has
// no account, follows its workspace's subscription rail; otherwise the query's From / To): calendar dates are each
// rail's own days, as the rest of the report (BUG-0548). env covers every rail's bounds.
func (s *service) tokenRevenue(ctx context.Context, q contracts.RevenueQuery, spans map[string]reportSpan, env reportSpan) (contracts.TokenRevenue, error) {
	bf, bt := q.From, q.To
	if p, ok := spans[countrypack.RailBkash]; ok {
		bf, bt = p.from, p.to
	}
	sf, st := q.From, q.To
	if p, ok := spans[countrypack.RailStripe]; ok {
		sf, st = p.from, p.to
	}
	out := contracts.TokenRevenue{Rows: []contracts.TokenRevenueRow{}, Promotional: []contracts.TokenPromotionRow{},
		Notes: []string{
			"Prepaid action tokens are deferred revenue until spent (usage revenue) or expired (breakage); the liability is the deferred revenue still held at the period end.",
			"A pack refund reverses the deferred revenue of the tokens it buys back (refunded); any part beyond their unspent value reverses revenue already recognised (revenue reversed): net token revenue = usage + breakage − revenue reversed.",
			"Values are net of VAT / GST: tax was charged when the pack was bought; spending tokens is not a taxable event (CF-T2 pending).",
			"Free start, ops grants and plan tokens carry no value; they are counted as promotional tokens.",
			"Tokens are a prepayment for Owletly's own services only: not money, not transferable, no cash value (D-587).",
		}}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		// $6/$7: the Bangladesh rail's bounds (accounts bkash, nagad); $8/$9: the international rail's (stripe)
		rows, err := tx.Query(ctx, `SELECT coalesce(b.holder,''), coalesce(b.account,''), b.currency,
			coalesce(sum(l.value_minor)  FILTER (WHERE l.kind = 'grant'  AND l.at >= p.f AND l.at < p.t), 0),
			coalesce(sum(l.value_minor)  FILTER (WHERE l.kind IN ('consume', 'settle') AND l.at >= p.f AND l.at < p.t), 0),
			coalesce(sum(l.value_minor)  FILTER (WHERE l.kind = 'expire' AND l.at >= p.f AND l.at < p.t), 0),
			coalesce(-sum(l.value_minor) FILTER (WHERE l.kind = 'refund' AND l.action <> 'revenue_reversal' AND l.at >= p.f AND l.at < p.t), 0),
			coalesce(-sum(l.value_minor) FILTER (WHERE l.kind = 'refund' AND l.action = 'revenue_reversal' AND l.at >= p.f AND l.at < p.t), 0),
			coalesce(sum(CASE WHEN l.kind = 'grant' THEN l.value_minor WHEN l.kind = 'refund' AND l.action <> 'revenue_reversal' THEN l.value_minor
				WHEN l.kind IN ('consume', 'settle', 'expire') THEN -l.value_minor ELSE 0 END) FILTER (WHERE l.at < p.t), 0),
			coalesce(sum(l.tokens)  FILTER (WHERE l.kind = 'grant' AND l.at >= p.f AND l.at < p.t), 0),
			coalesce(-sum(l.tokens) FILTER (WHERE l.kind IN ('consume', 'settle') AND l.at >= p.f AND l.at < p.t), 0),
			coalesce(-sum(l.tokens) FILTER (WHERE l.kind = 'expire' AND l.at >= p.f AND l.at < p.t), 0)
			FROM billing.token_ledger l JOIN billing.token_buckets b ON b.tenant_id = l.tenant_id AND b.id = l.bucket_id
			CROSS JOIN LATERAL (SELECT CASE b.account WHEN 'bkash' THEN $6::timestamptz WHEN 'nagad' THEN $6::timestamptz WHEN 'stripe' THEN $8::timestamptz ELSE $1::timestamptz END AS f,
				CASE b.account WHEN 'bkash' THEN $7::timestamptz WHEN 'nagad' THEN $7::timestamptz WHEN 'stripe' THEN $9::timestamptz ELSE $2::timestamptz END AS t) p
			WHERE b.value_minor > 0 AND l.at < $10
			  AND ($3 = '' OR b.holder = $3) AND ($4 = '' OR b.account = $4) AND ($5 = '' OR b.currency = $5)
			GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, q.From, q.To, q.Holder, q.Account, q.Currency, bf, bt, sf, st, env.to)
		if err != nil {
			return err
		}
		for rows.Next() {
			var r contracts.TokenRevenueRow
			if err := rows.Scan(&r.Holder, &r.Account, &r.Currency, &r.DeferredInMinor, &r.UsageRevenueMinor, &r.BreakageMinor, &r.RefundedMinor,
				&r.RevenueReversedMinor, &r.LiabilityMinor, &r.TokensSold, &r.TokensUsed, &r.TokensExpired); err != nil {
				rows.Close()
				return err
			}
			out.Rows = append(out.Rows, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		// promotional buckets carry no account (no money): they follow their workspace's subscription rail
		prom, err := tx.Query(ctx, `SELECT b.source, coalesce(b.grant_kind,''), count(*), coalesce(sum(b.tokens_granted), 0)
			FROM billing.token_buckets b LEFT JOIN billing.subscriptions s ON s.tenant_id = b.tenant_id
			CROSS JOIN LATERAL (SELECT CASE WHEN b.account IN ('bkash', 'nagad') THEN $7 WHEN b.account = 'stripe' THEN $8 ELSE s.rail END AS rail) w
			WHERE b.value_minor = 0
			  AND b.created_at >= CASE w.rail WHEN $7 THEN $3::timestamptz WHEN $8 THEN $5::timestamptz ELSE $1::timestamptz END
			  AND b.created_at < CASE w.rail WHEN $7 THEN $4::timestamptz WHEN $8 THEN $6::timestamptz ELSE $2::timestamptz END
			GROUP BY 1, 2 ORDER BY 1, 2`, q.From, q.To, bf, bt, sf, st, countrypack.RailBkash, countrypack.RailStripe)
		if err != nil {
			return err
		}
		defer prom.Close()
		for prom.Next() {
			var r contracts.TokenPromotionRow
			if err := prom.Scan(&r.Source, &r.GrantKind, &r.Buckets, &r.Tokens); err != nil {
				return err
			}
			out.Promotional = append(out.Promotional, r)
		}
		return prom.Err()
	})
	return out, err
}
