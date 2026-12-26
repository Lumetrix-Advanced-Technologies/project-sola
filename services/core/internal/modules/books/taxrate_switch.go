package books

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// Automatic tax-rate updates with advance notice (founders' P2-11, D-1096, alpha-plan P2t; tax runbook). Before, a
// statutory rate change moved Owletly's billing and sales (the operator override in tax_rate_overrides with its
// effective_from) but not the tax codes stored in merchants' books, and products carrying the old rate stopped being
// orderable until the merchant edited them ("Owletly support will migrate them"). Now the job books.tax_rate_switch:
//
//  1. turns every scheduled override (a rate_bps that differs from the built-in rate, with an effective_from) into a
//     row of the dated table books.tax_rate_changes;
//  2. tax_rate_change_notice_days (30) before the date, tells the owners of every workspace of that country (notify);
//  3. on the date (the country's calendar day), moves each workspace's books tax code from the old rate to the new
//     one and its products from the old numeric rate to the new one (stock's contracts.ProductTaxRates) — products
//     only when the old rate meant this code alone in the regime — audits both, tells the owners, and records counts.
//
// An override removed before its date marks the change cancelled. Every rate change goes through this switch: the
// settings schema refuses a rate_bps without its effective_from (an immediate correction is dated today and applied
// by the next hourly run, or at once with the ops action {"run": true}). An undated change stored before that rule
// (BUG-0555) moves billing, sales and new workspaces but never the codes already in merchants' books: the run logs it
// and the ops action lists it under "undated" until an operator dates it. Nothing here is tax advice: rates are
// operators' data with a cited source (taxpack overrides).

// Tax-rate switch manifest keys.
const (
	JobTaxRateSwitch     = "books.tax_rate_switch"
	ActionTaxRateChanges = "books.tax_rate_changes"
	defaultNoticeDays    = 30
)

// TaxRateChange is one row of books.tax_rate_changes.
type TaxRateChange struct {
	ID              uuid.UUID  `json:"id"`
	Country         string     `json:"country"`
	Code            string     `json:"code"`
	EffectiveFrom   Date       `json:"effective_from"`
	FromBps         int        `json:"from_bps"`
	ToBps           int        `json:"to_bps"`
	Source          string     `json:"source"`
	CreatedAt       time.Time  `json:"created_at"`
	NoticeSentAt    *time.Time `json:"notice_sent_at,omitempty"`
	AppliedAt       *time.Time `json:"applied_at,omitempty"`
	Workspaces      int        `json:"workspaces"`
	CodesUpdated    int        `json:"codes_updated"`
	ProductsUpdated int        `json:"products_updated"`
	ProductsSkipped string     `json:"products_skipped,omitempty"`
	CancelledAt     *time.Time `json:"cancelled_at,omitempty"`
}

const rateChangeCols = `id, country, code, effective_from, from_bps, to_bps, source, created_at, notice_sent_at, applied_at, workspaces,
	codes_updated, products_updated, products_skipped, cancelled_at`

func scanRateChange(row pgx.Row) (TaxRateChange, error) {
	var c TaxRateChange
	var eff time.Time
	err := row.Scan(&c.ID, &c.Country, &c.Code, &eff, &c.FromBps, &c.ToBps, &c.Source, &c.CreatedAt, &c.NoticeSentAt, &c.AppliedAt,
		&c.Workspaces, &c.CodesUpdated, &c.ProductsUpdated, &c.ProductsSkipped, &c.CancelledAt)
	c.EffectiveFrom = DateOf(eff)
	return c, err
}

// scheduledChanges reads the operator overrides that change a built-in rate from a date on, and names the ones that
// change it without a date ("BD.VAT15 15 % → 16 %"): stored before effective_from was required (BUG-0555), they apply
// to billing, sales and new workspaces at once but the switch cannot move merchants' stored codes for them.
func (s *service) scheduledChanges(ctx context.Context) (out []TaxRateChange, undated []string, err error) {
	layer, err := s.d.Settings.Get(ctx, nil, ModuleID)
	if err != nil {
		return nil, nil, err
	}
	ov, err := taxpack.ParseOverrides(layer[taxpack.SettingKey])
	if err != nil {
		return nil, nil, err
	}
	builtin := taxpack.Builtin()
	for _, cc := range slices.Sorted(maps.Keys(ov)) {
		reg := builtin.For(cc)
		for _, code := range slices.Sorted(maps.Keys(ov[cc])) {
			o := ov[cc][code]
			r, ok := reg.Rate(code)
			if !ok || o.RateBps == nil || *o.RateBps == r.RateBps {
				continue
			}
			if o.EffectiveFrom == "" {
				undated = append(undated, fmt.Sprintf("%s.%s %s → %s", cc, code, pct(r.RateBps), pct(*o.RateBps)))
				continue
			}
			eff, err := ParseDate(o.EffectiveFrom)
			if err != nil {
				continue
			}
			out = append(out, TaxRateChange{Country: cc, Code: code, EffectiveFrom: eff, FromBps: r.RateBps, ToBps: *o.RateBps,
				Source: truncate(strings.TrimSpace(o.SourceRef+" "+o.SourceURL), 500)})
		}
	}
	return out, undated, nil
}

// noticeSettings is the platform-wide setting of the advance notice (P2-11).
type noticeSettings struct {
	NoticeDays int `json:"tax_rate_change_notice_days" min:"1" max:"180" global:"true" default:"30" doc:"Owners are told this many days before a scheduled statutory rate change (tax_rate_overrides with effective_from) moves their tax codes and products (founders: automatic, with advance notice)."`
}

func (s *service) noticeDays(ctx context.Context) int {
	var st noticeSettings
	if err := s.d.Settings.Decode(ctx, uuid.Nil, ModuleID, &st); err != nil || st.NoticeDays <= 0 {
		return defaultNoticeDays
	}
	return st.NoticeDays
}

// syncRateChanges records new scheduled changes and cancels the ones whose override disappeared before applying;
// undated lists the rate changes without a date (scheduledChanges), which it cannot record.
func (s *service) syncRateChanges(ctx context.Context) (out []TaxRateChange, undated []string, err error) {
	sched, undated, err := s.scheduledChanges(ctx)
	if err != nil {
		return nil, nil, err
	}
	now := s.now()
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		keep := map[string]bool{}
		for _, c := range sched {
			keep[c.Country+"/"+c.Code+"/"+c.EffectiveFrom.String()] = true
			if _, err := tx.Exec(ctx, `INSERT INTO books.tax_rate_changes (id, country, code, effective_from, from_bps, to_bps, source, created_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT (country, code, effective_from) DO UPDATE SET to_bps=EXCLUDED.to_bps,
				source=EXCLUDED.source, cancelled_at=NULL WHERE books.tax_rate_changes.applied_at IS NULL`,
				ids.New(), c.Country, c.Code, c.EffectiveFrom.Time(), c.FromBps, c.ToBps, c.Source, now); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, `SELECT `+rateChangeCols+` FROM books.tax_rate_changes ORDER BY effective_from, country, code`)
		if err != nil {
			return err
		}
		var all []TaxRateChange
		for rows.Next() {
			c, err := scanRateChange(rows)
			if err != nil {
				rows.Close()
				return err
			}
			all = append(all, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, c := range all {
			if c.AppliedAt == nil && c.CancelledAt == nil && !keep[c.Country+"/"+c.Code+"/"+c.EffectiveFrom.String()] {
				if _, err := tx.Exec(ctx, `UPDATE books.tax_rate_changes SET cancelled_at=$2 WHERE id=$1`, c.ID, now); err != nil {
					return err
				}
				c.CancelledAt = &now
			}
			out = append(out, c)
		}
		return nil
	})
	return out, undated, err
}

// tenantsOf lists the active workspaces of a country (a platform read: the switch serves every workspace).
func (s *service) tenantsOf(ctx context.Context, country string) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM platform.tenants WHERE country=$1 AND status='active' ORDER BY id`, country)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return rows.Err()
	})
	return out, err
}

func (s *service) notifyOwners(ctx context.Context, tenantID uuid.UUID, key, title, body string) {
	n, err := ports.Get[contracts.Notifier](s.d.Ports)
	if err != nil {
		return
	}
	if _, err := n.Notify(ctx, tenantID, contracts.Notice{Template: "generic_alert", DedupeKey: key,
		Data: map[string]string{"title": title, "body": body, "action_path": "/books/taxes", "action_label": "Open tax codes"}}); err != nil {
		s.d.Log.Warn("books: tax rate change notice", "err", err)
	}
}

func pct(bps int) string { return taxpack.PercentLabel(bps) }

// runTaxRateSwitch is the job: notices due now, then switches due now (idempotent: each step is recorded once).
func (s *service) runTaxRateSwitch(ctx context.Context, _ jobs.Job) error {
	ctx = audit.WithActor(ctx, audit.System("books.tax_rate_switch"))
	changes, undated, err := s.syncRateChanges(ctx)
	if err != nil {
		return err
	}
	if len(undated) > 0 {
		s.d.Log.Warn("books: tax rate overrides change a rate without effective_from; merchants' stored tax codes keep the old rate "+
			"until an operator dates them (today for an immediate change)", "overrides", undated)
	}
	today := s.today()
	notice := s.noticeDays(ctx)
	for _, c := range changes {
		if c.AppliedAt != nil || c.CancelledAt != nil {
			continue
		}
		if c.NoticeSentAt == nil && !today.Before(c.EffectiveFrom.AddDays(-notice)) && today.Before(c.EffectiveFrom) {
			if err := s.announceRateChange(ctx, c); err != nil {
				return err
			}
		}
		if !today.Before(c.EffectiveFrom) {
			if err := s.applyRateChange(ctx, c); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *service) announceRateChange(ctx context.Context, c TaxRateChange) error {
	tenants, err := s.tenantsOf(ctx, c.Country)
	if err != nil {
		return err
	}
	body := fmt.Sprintf("From %s the statutory rate of %s changes from %s to %s%s. On that date Owletly updates the %s tax code in your books and every product at %s to the new rate; your prices stay as they are. Review prices before then if you include tax in them.",
		c.EffectiveFrom.Time().Format("2 January 2006"), c.Code, pct(c.FromBps), pct(c.ToBps), sourceNote(c.Source), c.Code, pct(c.FromBps))
	for _, tid := range tenants {
		s.notifyOwners(ctx, tid, "books:tax_rate_notice:"+c.ID.String(), "A tax rate changes on "+c.EffectiveFrom.Time().Format("2 January 2006"), body)
	}
	return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE books.tax_rate_changes SET notice_sent_at=$2, workspaces=$3 WHERE id=$1`, c.ID, s.now(), len(tenants)); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "books.tax_rate_change.announced", Resource: "books.tax_rate_change",
			ResourceID: c.ID.String(), After: map[string]any{"country": c.Country, "code": c.Code, "effective_from": c.EffectiveFrom.String(),
				"from_bps": c.FromBps, "to_bps": c.ToBps, "workspaces": len(tenants)}})
	})
}

func sourceNote(src string) string {
	if src = strings.TrimSpace(src); src != "" {
		return " (" + src + ")"
	}
	return ""
}

func (s *service) applyRateChange(ctx context.Context, c TaxRateChange) error {
	tenants, err := s.tenantsOf(ctx, c.Country)
	if err != nil {
		return err
	}
	// products carry a number: move them only when the old rate meant this code alone in the regime the day before
	dayBefore := c.EffectiveFrom.AddDays(-1).String()
	var same []string
	for _, r := range s.taxRegistry(ctx).For(c.Country).Rates {
		if r.Scope == taxpack.ScopeSales && r.BpsOn(dayBefore) == c.FromBps {
			same = append(same, r.Code)
		}
	}
	skipped := ""
	if len(same) != 1 || same[0] != c.Code {
		skipped = fmt.Sprintf("the old rate %s is shared by %s: products keep it; merchants choose", pct(c.FromBps), strings.Join(same, ", "))
	}
	pt, perr := ports.Get[contracts.ProductTaxRates](s.d.Ports)
	codes, products := 0, 0
	for _, tid := range tenants {
		var n int64
		err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE books.taxes SET rate_bps=$3, updated_at=$4 WHERE code=$1 AND rate_bps=$2 AND archived_at IS NULL`,
				c.Code, c.FromBps, c.ToBps, s.now())
			if err != nil {
				return err
			}
			if n = tag.RowsAffected(); n == 0 {
				return nil
			}
			return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "books.tax.rate_switched", Resource: "books.tax", ResourceID: c.Code,
				After: map[string]any{"from_bps": c.FromBps, "to_bps": c.ToBps, "effective_from": c.EffectiveFrom.String(), "change_id": c.ID}})
		})
		if err != nil {
			return err
		}
		codes += int(n)
		moved := 0
		if skipped == "" && perr == nil {
			if moved, err = pt.ReplaceTaxRate(ctx, tid, c.FromBps, c.ToBps, "statutory rate change "+c.Code+" from "+c.EffectiveFrom.String()); err != nil {
				return err
			}
			products += moved
		}
		if n > 0 || moved > 0 {
			s.notifyOwners(ctx, tid, "books:tax_rate_applied:"+c.ID.String(), "Your tax rates were updated",
				fmt.Sprintf("The statutory rate of %s is %s from today (it was %s). Owletly updated your %s tax code and %d product(s).",
					c.Code, pct(c.ToBps), pct(c.FromBps), c.Code, moved))
		}
	}
	if perr != nil && skipped == "" {
		skipped = "stock is not loaded: products were not moved"
	}
	return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE books.tax_rate_changes SET applied_at=$2, workspaces=$3, codes_updated=$4, products_updated=$5,
			products_skipped=$6 WHERE id=$1 AND applied_at IS NULL`, c.ID, s.now(), len(tenants), codes, products, truncate(skipped, 300)); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "books.tax_rate_change.applied", Resource: "books.tax_rate_change",
			ResourceID: c.ID.String(), After: map[string]any{"country": c.Country, "code": c.Code, "workspaces": len(tenants),
				"codes_updated": codes, "products_updated": products, "products_skipped": skipped}})
	})
}

// taxRateActionSpec lists the dated rate table for ops (global).
func taxRateActionSpec() module.ActionSpec {
	return module.ActionSpec{Key: ActionTaxRateChanges, Title: "Scheduled tax-rate changes (P2-11)", Scope: module.ScopeGlobal,
		Description: "The dated table of statutory rate changes taken from tax_rate_overrides (rate_bps + effective_from): when owners were told and when each workspace's tax codes and products were moved. Also runs the switch now (idempotent). \"undated\" lists overrides that change a rate without effective_from (stored before it was required): date them (today for an immediate change) so the switch moves merchants' stored codes.",
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
			"run": map[string]any{"type": "boolean", "default": false}}}}
}

func (s *service) taxRateChangesAction(ctx context.Context, run bool) (map[string]any, error) {
	if run {
		if err := s.runTaxRateSwitch(ctx, jobs.Job{}); err != nil {
			return nil, err
		}
	}
	changes, undated, err := s.syncRateChanges(ctx)
	if err != nil {
		return nil, err
	}
	if changes == nil {
		changes = []TaxRateChange{}
	}
	if undated == nil {
		undated = []string{}
	}
	return map[string]any{"changes": changes, "undated": undated, "notice_days": s.noticeDays(ctx)}, nil
}
