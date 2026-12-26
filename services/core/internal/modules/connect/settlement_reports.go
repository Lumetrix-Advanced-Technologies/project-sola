package connect

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Gateways' settlement reports (P2h; NEW-12, D-1075; 2026-12-07). Orders a payment gateway collects on a channel (a
// bKash or SSLCOMMERZ app on Shopify, a WooCommerce gateway) stay in the connection's clearing account until the
// gateway settles them. Before, the owner booked each settlement by hand (POST …/clearing/settle). Now:
//
//   - Import. A settlement report (one gateway settlement: its lines name the orders — sale, refund, fee, adjustment)
//     arrives from the adapter where the gateway has an API (commerce.SettlementReporter, pulled after each orders
//     poll at most every payouts_poll_interval_minutes) or as a CSV the owner uploads (POST
//     /connections/{id}/settlements/import {csv}). Idempotent per (connection, settlement id).
//   - Matching. Each order's lines are matched to its order link: the report's sale less refunds must equal what the
//     channel collected (total − reduced), the order must be channel-collected, recorded and unsettled. Matched orders
//     are booked in one entry: Cr clearing (what was owed, less fees already booked at payment), Dr fees, Dr bank
//     (the net), adjustments to other income / misc expense; the orders are settled ("gateway").
//   - Fees kept on refunds. An order the channel refunded before (settlement "refunded": its payment was already
//     refunded out of clearing) whose report keeps the gateway's fee books that fee as an expense automatically (Dr
//     fees / Cr bank, inside the same entry) — the merchant bears it.
//   - Reconciliation queue (human in the loop). Everything that does not match becomes an item: no_order (the order
//     is unknown or its import failed), amount_mismatch, refund_unrecorded (the report refunds what owletly did not
//     record), already_settled, not_collected, currency_mismatch, unknown_line. The owner (or the accountant) accepts
//     one (booked as reported, the difference to other income / misc expense), ignores it with a reason, or retries
//     it; recovery: retrying (one item, POST /settlements/{id}/rerun for an import, and automatically on every API
//     pull) matches items whose cause was fixed meanwhile (the failed import fixed, the refund recorded). Audited.

// FlagSettlementReports switches the automatic pull of adapters' settlement reports (CSV imports always work).
const FlagSettlementReports = "connect.settlement_reports"

// reconStatus is one of the constants below.
type reconStatus = string

const (
	reconOpen     reconStatus = "open"
	reconAccepted reconStatus = "accepted"
	reconIgnored  reconStatus = "ignored"
	reconResolved reconStatus = "resolved"
	csvMaxBytes               = 1 << 20
	reportMaxRows             = 2000
)

// SettlementImport is one imported settlement report.
type SettlementImport struct {
	ID           uuid.UUID `json:"id"`
	ConnectionID uuid.UUID `json:"connection_id"`
	Source       string    `json:"source" ts:"'api' | 'csv'"` // api | csv
	ExternalID   string    `json:"external_id"`
	Currency     string    `json:"currency"`
	SettledAt    time.Time `json:"settled_at"`
	Lines        int       `json:"lines"`
	GrossMinor   int64     `json:"gross_minor"`
	FeesMinor    int64     `json:"fees_minor"`
	RefundsMinor int64     `json:"refunds_minor"`
	NetMinor     int64     `json:"net_minor"`
	Matched      int       `json:"matched"`
	Queued       int       `json:"queued"`
	BookedMinor  int64     `json:"booked_minor"`
	Status       string    `json:"status" ts:"'booked' | 'partial' | 'queued'"` // booked | partial | queued
	CreatedBy    string    `json:"created_by,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// ReconciliationItem is a settlement line owletly could not book by itself.
type ReconciliationItem struct {
	ID              uuid.UUID   `json:"id"`
	ConnectionID    uuid.UUID   `json:"connection_id"`
	ImportID        uuid.UUID   `json:"import_id"`
	ExternalOrderID string      `json:"external_order_id,omitempty"`
	Reason          string      `json:"reason" ts:"'already_settled' | 'amount_mismatch' | 'currency_mismatch' | 'no_order' | 'not_collected' | 'refund_unrecorded' | 'unknown_line'"`
	Detail          string      `json:"detail,omitempty"`
	GrossMinor      int64       `json:"gross_minor"`
	FeeMinor        int64       `json:"fee_minor"`
	RefundMinor     int64       `json:"refund_minor"`
	ExpectedMinor   *int64      `json:"expected_minor,omitempty"`
	Currency        string      `json:"currency"`
	Status          reconStatus `json:"status"` // open | accepted | ignored | resolved
	Resolution      string      `json:"resolution,omitempty"`
	DecidedBy       string      `json:"decided_by,omitempty"`
	DecidedAt       *time.Time  `json:"decided_at,omitempty"`
	JournalEntryID  *uuid.UUID  `json:"journal_entry_id,omitempty"`
	Attempts        int         `json:"attempts"`
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
}

const importCols = `id, connection_id, source, external_id, currency, settled_at, lines, gross_minor, fees_minor, refunds_minor, net_minor,
	matched, queued, booked_minor, status, created_by, created_at`

func scanImport(row pgx.Row) (SettlementImport, error) {
	var x SettlementImport
	err := row.Scan(&x.ID, &x.ConnectionID, &x.Source, &x.ExternalID, &x.Currency, &x.SettledAt, &x.Lines, &x.GrossMinor, &x.FeesMinor,
		&x.RefundsMinor, &x.NetMinor, &x.Matched, &x.Queued, &x.BookedMinor, &x.Status, &x.CreatedBy, &x.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return x, apperr.NotFound("settlement import", nil)
	}
	return x, err
}

const reconCols = `id, connection_id, import_id, external_order_id, reason, detail, gross_minor, fee_minor, refund_minor, expected_minor,
	currency, status, resolution, decided_by, decided_at, journal_entry_id, attempts, created_at, updated_at`

func scanRecon(row pgx.Row) (ReconciliationItem, error) {
	var x ReconciliationItem
	err := row.Scan(&x.ID, &x.ConnectionID, &x.ImportID, &x.ExternalOrderID, &x.Reason, &x.Detail, &x.GrossMinor, &x.FeeMinor,
		&x.RefundMinor, &x.ExpectedMinor, &x.Currency, &x.Status, &x.Resolution, &x.DecidedBy, &x.DecidedAt, &x.JournalEntryID,
		&x.Attempts, &x.CreatedAt, &x.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return x, apperr.NotFound("reconciliation item", nil)
	}
	return x, err
}

// orderGroup is one order's lines in a report.
type orderGroup struct {
	ExternalOrderID         string
	Sale, Refund, Fee, Adj  int64 // magnitudes (Adj signed)
	Lines                   int
	HasSale, HasRefund, Odd bool
}

func groupReport(r commerce.SettlementReport) ([]orderGroup, []commerce.SettlementLine) {
	by := map[string]*orderGroup{}
	var loose []commerce.SettlementLine
	for _, l := range r.Lines {
		ext := strings.TrimSpace(l.ExternalOrderID)
		if ext == "" {
			loose = append(loose, l)
			continue
		}
		g := by[ext]
		if g == nil {
			g = &orderGroup{ExternalOrderID: ext}
			by[ext] = g
		}
		g.Lines++
		a := l.Amount.Minor
		switch l.Type {
		case commerce.SettlementSale:
			g.Sale += a
			g.HasSale = true
		case commerce.SettlementRefund:
			g.Refund += -a
			g.HasRefund = true
		case commerce.SettlementFee:
			g.Fee += -a
		case commerce.SettlementAdjustment:
			g.Adj += a
		default:
			g.Odd = true
		}
	}
	out := make([]orderGroup, 0, len(by))
	for _, g := range by {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ExternalOrderID < out[j].ExternalOrderID })
	return out, loose
}

// matchResult is a group's outcome under the lock.
type matchResult struct {
	ok             bool
	reason, detail string
	expected       *int64
	clearingCredit int64 // what leaves the clearing account
	feeDebit       int64 // fee booked now (expense)
	keptOnRefund   bool
	settle         bool // the link becomes settled ("gateway")
}

// matchGroup decides whether a report group can be booked against its order link (tx holds the fee lock).
func matchGroup(ctx context.Context, tx pgx.Tx, connID uuid.UUID, cur string, g orderGroup) (matchResult, error) {
	if g.Odd {
		return matchResult{reason: "unknown_line", detail: "a line type the report format does not define"}, nil
	}
	l, ok, err := orderLinkByExternal(ctx, tx, connID, g.ExternalOrderID, true)
	if err != nil {
		return matchResult{}, err
	}
	if !ok || l.State != "imported" {
		return matchResult{reason: "no_order", detail: "the order is not imported in Owletly (unknown, or its import failed)"}, nil
	}
	if l.Currency != "" && !strings.EqualFold(l.Currency, cur) {
		return matchResult{reason: "currency_mismatch", detail: "the order is in " + l.Currency + ", the settlement in " + cur}, nil
	}
	if !l.PlatformCollected || !l.PaymentRecorded {
		return matchResult{reason: "not_collected", detail: "Owletly has no collected payment for this order"}, nil
	}
	if l.Settlement == "refunded" { // paid back to the buyer before this settlement: only a kept fee remains
		if g.Sale-g.Refund != 0 {
			e := int64(0)
			return matchResult{reason: "amount_mismatch", expected: &e, detail: "the order was refunded in Owletly; the report still pays it"}, nil
		}
		return matchResult{ok: true, feeDebit: g.Fee, keptOnRefund: g.Fee > 0}, nil
	}
	if l.SettledAt != nil {
		return matchResult{reason: "already_settled", detail: "the order was settled already (" + l.Settlement + ")"}, nil
	}
	gross := l.TotalMinor - l.ReducedMinor
	if g.HasRefund && l.RefundRecordedAt == nil && g.Sale-g.Refund != gross {
		return matchResult{reason: "refund_unrecorded", expected: &gross, detail: "the report refunds money Owletly did not record as refunded"}, nil
	}
	if g.Sale-g.Refund != gross {
		return matchResult{reason: "amount_mismatch", expected: &gross,
			detail: "the report settles " + money.New(g.Sale-g.Refund, cur).Format() + ", Owletly expected " + money.New(gross, cur).Format()}, nil
	}
	fee := g.Fee - l.FeeMinor // a fee the channel kept at payment was booked already
	if fee < 0 {
		return matchResult{reason: "amount_mismatch", expected: &gross, detail: "the report's fee is lower than the fee booked at payment"}, nil
	}
	return matchResult{ok: true, clearingCredit: gross - l.FeeMinor, feeDebit: fee, settle: true}, nil
}

// ImportSettlementReport books a settlement report: matched orders at once, the rest into the reconciliation queue.
func (s *service) ImportSettlementReport(ctx context.Context, tid, connID uuid.UUID, r commerce.SettlementReport, source string) (SettlementImport, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return SettlementImport{}, err
	}
	r.ExternalID, r.Currency = cleanText(r.ExternalID, 200), strings.ToUpper(strings.TrimSpace(r.Currency))
	var fes []apperr.FieldError
	if r.ExternalID == "" {
		fes = append(fes, apperr.Field("settlement_id", "required", "the gateway's settlement id"))
	}
	if len(r.Currency) != 3 {
		fes = append(fes, apperr.Field("currency", "invalid", "an ISO 4217 code"))
	}
	if len(r.Lines) == 0 || len(r.Lines) > reportMaxRows {
		fes = append(fes, apperr.Field("lines", "invalid", fmt.Sprintf("1 to %d lines", reportMaxRows)))
	}
	if len(fes) > 0 {
		return SettlementImport{}, apperr.Invalid("invalid settlement report", fes...)
	}
	c, err := s.getConnection(ctx, tid, connID)
	if err != nil {
		return SettlementImport{}, err
	}
	var existing SettlementImport
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		existing, err = scanImport(tx.QueryRow(ctx, `SELECT `+importCols+` FROM connect.settlement_imports WHERE connection_id=$1 AND external_id=$2`,
			c.ID, r.ExternalID))
		return err
	}); err == nil {
		return existing, nil // idempotent: a settlement is imported once
	} else if !apperr.IsNotFound(err) {
		return SettlementImport{}, err
	}
	led, err := ports.Get[contracts.Ledger](s.d.Ports)
	if err != nil {
		return SettlementImport{}, err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return SettlementImport{}, err
	}
	clearing := c.ClearingAccountCode
	if clearing == "" {
		if clearing, err = s.ensureClearing(ctx, tid, c); err != nil {
			return SettlementImport{}, err
		}
	}
	if err := s.ensureMoneyAccounts(ctx, led, tid, cfg); err != nil {
		return SettlementImport{}, err
	}
	at := r.SettledAt
	if at.IsZero() {
		at = s.now()
	}
	groups, loose := groupReport(r)
	imp := SettlementImport{ID: ids.New(), ConnectionID: c.ID, Source: source, ExternalID: r.ExternalID, Currency: r.Currency, SettledAt: at.UTC(),
		Lines: len(r.Lines), CreatedBy: audit.ActorFrom(ctx).String(), CreatedAt: s.now()}
	for _, l := range r.Lines {
		a := l.Amount.Minor
		switch l.Type {
		case commerce.SettlementSale:
			imp.GrossMinor += a
		case commerce.SettlementRefund:
			imp.RefundsMinor += -a
		case commerce.SettlementFee:
			imp.FeesMinor += -a
		}
		imp.NetMinor += a
	}
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := lockFees(ctx, tx, c.ID); err != nil {
			return err
		}
		now := s.now()
		if _, err := tx.Exec(ctx, `INSERT INTO connect.settlement_imports (id, tenant_id, connection_id, source, external_id, currency, settled_at,
			lines, gross_minor, fees_minor, refunds_minor, net_minor, status, created_by, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'queued',left($13,200),$14,$14)`, imp.ID, tid, c.ID, source, imp.ExternalID, imp.Currency,
			imp.SettledAt, imp.Lines, imp.GrossMinor, imp.FeesMinor, imp.RefundsMinor, imp.NetMinor, imp.CreatedBy, now); err != nil {
			return err
		}
		var credit, fees, adj, kept int64
		var settled []string
		for _, g := range groups {
			m, err := matchGroup(ctx, tx, c.ID, imp.Currency, g)
			if err != nil {
				return err
			}
			if !m.ok {
				if err := insertRecon(ctx, tx, tid, c.ID, imp.ID, g, m, imp.Currency, now); err != nil {
					return err
				}
				imp.Queued++
				continue
			}
			imp.Matched++
			credit += m.clearingCredit
			fees += m.feeDebit
			adj += g.Adj
			if m.keptOnRefund {
				kept += m.feeDebit
			}
			if m.settle {
				settled = append(settled, g.ExternalOrderID)
			}
		}
		for _, l := range loose { // lines naming no order: the owner decides
			g := orderGroup{Odd: l.Type != commerce.SettlementAdjustment}
			switch l.Type {
			case commerce.SettlementFee:
				g.Fee = -l.Amount.Minor
			default:
				g.Adj = l.Amount.Minor
			}
			if err := insertRecon(ctx, tx, tid, c.ID, imp.ID, g, matchResult{reason: "unknown_line", detail: cleanText(orDefault(l.Description, "a line without an order"), 300)},
				imp.Currency, now); err != nil {
				return err
			}
			imp.Queued++
		}
		if imp.Matched > 0 {
			net := credit - fees + adj
			entry, err := s.postSettlement(db.WithTx(ctx, tx), led, tid, c, cfg, clearing, imp, credit, fees, adj, kept, "settlement:"+c.ID.String()+":"+imp.ExternalID)
			if err != nil {
				return err
			}
			imp.BookedMinor = net
			if len(settled) > 0 {
				if _, err := settleOrderLinks(ctx, tx, c.ID, settled, nil, "gateway", now); err != nil {
					return err
				}
			}
			if err := s.audit(ctx, tx, "connect.settlement.booked", "connect.settlement_import", imp.ID.String(), nil,
				map[string]any{"settlement_id": imp.ExternalID, "orders": imp.Matched, "net_minor": net, "fees_minor": fees,
					"fees_kept_on_refunds_minor": kept, "journal_entry_id": entry}); err != nil {
				return err
			}
		}
		imp.Status = "queued"
		switch {
		case imp.Queued == 0:
			imp.Status = "booked"
		case imp.Matched > 0:
			imp.Status = "partial"
		}
		_, err := tx.Exec(ctx, `UPDATE connect.settlement_imports SET matched=$2, queued=$3, booked_minor=$4, status=$5, updated_at=$6 WHERE id=$1`,
			imp.ID, imp.Matched, imp.Queued, imp.BookedMinor, imp.Status, now)
		return err
	})
	if err != nil {
		return SettlementImport{}, err
	}
	if imp.Queued > 0 {
		s.notifyRecon(ctx, tid, c, imp)
	}
	return imp, nil
}

func insertRecon(ctx context.Context, tx pgx.Tx, tid, connID, importID uuid.UUID, g orderGroup, m matchResult, cur string, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO connect.reconciliation_items (id, tenant_id, connection_id, import_id, external_order_id, reason, detail,
		gross_minor, fee_minor, refund_minor, expected_minor, currency, status, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,left($7,500),$8,$9,$10,$11,$12,'open',$13,$13)`, ids.New(), tid, connID, importID, g.ExternalOrderID,
		m.reason, m.detail, g.Sale+g.Adj, g.Fee, g.Refund, m.expected, cur, now)
	return err
}

// ensureMoneyAccounts makes sure the fee, other-income and misc-expense accounts exist.
func (s *service) ensureMoneyAccounts(ctx context.Context, led contracts.Ledger, tid uuid.UUID, cfg Settings) error {
	for _, a := range []contracts.AccountSpec{
		{Code: cfg.Accounts.Fees, Name: "Marketplace & platform fees", Type: contracts.AccountExpense, Subtype: "platform_fees"},
		{Code: cfg.Accounts.Other, Name: "Other income", Type: contracts.AccountIncome, Subtype: "other_income"},
		{Code: cfg.Accounts.Misc, Name: "Miscellaneous expenses", Type: contracts.AccountExpense, Subtype: "misc_expense"},
	} {
		if _, err := led.EnsureAccount(ctx, tid, a); err != nil {
			return err
		}
	}
	return nil
}

// postSettlement books matched orders: Cr clearing, Dr fees (fees kept on refunds included), Dr/Cr bank (net),
// adjustments to other income / misc expense.
func (s *service) postSettlement(ctx context.Context, led contracts.Ledger, tid uuid.UUID, c Connection, cfg Settings, clearing string,
	imp SettlementImport, credit, fees, adj, kept int64, ref string) (uuid.UUID, error) {
	cur := imp.Currency
	m := func(v int64) money.Amount { return money.New(v, cur) }
	var ls []contracts.JournalLine
	add := func(code string, debit, credit int64, memo string) {
		switch {
		case debit > 0:
			ls = append(ls, contracts.JournalLine{AccountCode: code, Debit: m(debit), Memo: memo})
		case credit > 0:
			ls = append(ls, contracts.JournalLine{AccountCode: code, Credit: m(credit), Memo: memo})
		}
	}
	net := credit - fees + adj
	if net >= 0 {
		add(cfg.Accounts.Bank, net, 0, "gateway settlement "+imp.ExternalID)
	} else {
		add(cfg.Accounts.Bank, 0, -net, "gateway settlement "+imp.ExternalID+" (debit)")
	}
	if fees-kept > 0 {
		add(cfg.Accounts.Fees, fees-kept, 0, "gateway fees")
	}
	if kept > 0 {
		add(cfg.Accounts.Fees, kept, 0, "fees kept on refunds")
	}
	if adj > 0 {
		add(cfg.Accounts.Other, 0, adj, "settlement adjustments")
	} else if adj < 0 {
		add(cfg.Accounts.Misc, -adj, 0, "settlement adjustments")
	}
	if credit > 0 {
		add(clearing, 0, credit, "settled by the gateway")
	} else if credit < 0 {
		add(clearing, -credit, 0, "taken back by the gateway")
	}
	return led.Post(ctx, tid, contracts.JournalEntryInput{Date: imp.SettledAt, Currency: cur, SourceModule: ModuleID, SourceRef: ref,
		Memo: "Gateway settlement " + imp.ExternalID + " for " + c.Platform + " orders", Lines: ls})
}

func (s *service) notifyRecon(ctx context.Context, tid uuid.UUID, c Connection, imp SettlementImport) {
	n, err := ports.Get[contracts.Notifier](s.d.Ports)
	if err != nil {
		return
	}
	body := fmt.Sprintf("Settlement %s for %s: %d order(s) booked, %d line(s) need your review before they reach your books.",
		imp.ExternalID, orDefault(c.DisplayName, platformName(c.Platform)), imp.Matched, imp.Queued)
	_, _ = n.Notify(ctx, tid, contracts.Notice{Template: "generic_alert", DedupeKey: "settlement:" + imp.ID.String(),
		Data: map[string]string{"title": "A settlement needs your review", "title_bn": "একটি সেটেলমেন্ট আপনার পর্যালোচনা চায়", "body": body,
			"body_bn": body, "action_path": "/apps/connections/" + c.ID.String() + "?tab=money", "action_label": "Review"}})
}

// --- the queue (human in the loop) ------------------------------------------------------------------------------

// ListReconciliation lists queue items (status filter optional; connection optional).
func (s *service) ListReconciliation(ctx context.Context, tid uuid.UUID, connID *uuid.UUID, status string) ([]ReconciliationItem, error) {
	out := []ReconciliationItem{}
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+reconCols+` FROM connect.reconciliation_items WHERE ($1::uuid IS NULL OR connection_id=$1)
			AND ($2 = '' OR status=$2) ORDER BY created_at DESC, id DESC LIMIT 500`, connID, status)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanRecon(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

// ListSettlementImports lists a connection's imported settlements (newest first).
func (s *service) ListSettlementImports(ctx context.Context, tid, connID uuid.UUID) ([]SettlementImport, error) {
	out := []SettlementImport{}
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+importCols+` FROM connect.settlement_imports WHERE connection_id=$1 ORDER BY settled_at DESC, id DESC LIMIT 200`, connID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanImport(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

// ResolveReconciliation is the human decision on an item: accept (book as reported), ignore (nothing booked) or
// retry (match it again: the recovery once its cause was fixed).
func (s *service) ResolveReconciliation(ctx context.Context, tid, id uuid.UUID, decision, note string) (ReconciliationItem, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return ReconciliationItem{}, err
	}
	note = cleanText(note, 500)
	switch decision {
	case "retry":
	case "accept", "ignore":
		if len([]rune(note)) < 3 {
			return ReconciliationItem{}, apperr.Invalid("note required", apperr.Field("note", "required", "why (for your accountant)"))
		}
	default:
		return ReconciliationItem{}, apperr.Invalid("invalid decision", apperr.Field("decision", "invalid", "accept, ignore or retry"))
	}
	x, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (ReconciliationItem, error) {
		return scanRecon(tx.QueryRow(ctx, `SELECT `+reconCols+` FROM connect.reconciliation_items WHERE id=$1`, id))
	})
	if err != nil {
		return ReconciliationItem{}, err
	}
	if x.Status != reconOpen {
		return x, apperr.Conflict("item_closed", "this item is "+x.Status)
	}
	c, err := s.getConnection(ctx, tid, x.ConnectionID)
	if err != nil {
		return x, err
	}
	led, err := ports.Get[contracts.Ledger](s.d.Ports)
	if err != nil {
		return x, err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return x, err
	}
	if err := s.ensureMoneyAccounts(ctx, led, tid, cfg); err != nil {
		return x, err
	}
	clearing := c.ClearingAccountCode
	if clearing == "" {
		if clearing, err = s.ensureClearing(ctx, tid, c); err != nil {
			return x, err
		}
	}
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := lockFees(ctx, tx, c.ID); err != nil {
			return err
		}
		cur, err := scanRecon(tx.QueryRow(ctx, `SELECT `+reconCols+` FROM connect.reconciliation_items WHERE id=$1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if cur.Status != reconOpen {
			return apperr.Conflict("item_closed", "this item is "+cur.Status)
		}
		var imp SettlementImport
		if imp, err = scanImport(tx.QueryRow(ctx, `SELECT `+importCols+` FROM connect.settlement_imports WHERE id=$1`, cur.ImportID)); err != nil {
			return err
		}
		now := s.now()
		actor := audit.ActorFrom(ctx).String()
		g := orderGroup{ExternalOrderID: cur.ExternalOrderID, Sale: cur.GrossMinor, Fee: cur.FeeMinor, Refund: cur.RefundMinor, HasSale: true,
			HasRefund: cur.RefundMinor > 0}
		status, resolution := "", note
		var entry *uuid.UUID
		switch decision {
		case "ignore":
			status = reconIgnored
		case "retry":
			if cur.ExternalOrderID == "" {
				return apperr.Conflict("not_retryable", "a line without an order cannot be matched; accept or ignore it")
			}
			m, err := matchGroup(ctx, tx, c.ID, cur.Currency, g)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE connect.reconciliation_items SET attempts=attempts+1, reason=CASE WHEN $2 THEN reason ELSE $3 END,
				detail=CASE WHEN $2 THEN detail ELSE left($4,500) END, updated_at=$5 WHERE id=$1`, id, m.ok, orDefault(m.reason, cur.Reason), m.detail, now); err != nil {
				return err
			}
			if !m.ok {
				return nil // still open: the cause is not fixed yet
			}
			ref := "settlement:" + c.ID.String() + ":" + imp.ExternalID + ":" + id.String()
			e, err := s.postSettlement(db.WithTx(ctx, tx), led, tid, c, cfg, clearing, imp, m.clearingCredit, m.feeDebit, 0, map[bool]int64{true: m.feeDebit}[m.keptOnRefund], ref)
			if err != nil {
				return err
			}
			entry = &e
			if m.settle {
				if _, err := settleOrderLinks(ctx, tx, c.ID, []string{cur.ExternalOrderID}, nil, "gateway", now); err != nil {
					return err
				}
			}
			status, resolution = reconResolved, orDefault(note, "matched on retry")
		case "accept":
			if cur.Reason == "currency_mismatch" || cur.Reason == "already_settled" {
				return apperr.Conflict("not_acceptable", "this item cannot be booked as reported ("+cur.Reason+"): ignore it, or fix the cause and retry")
			}
			// as reported: the order's outstanding amount leaves clearing (if Owletly expected one), the rest of the
			// reported money is other income / misc expense
			credit, fee := int64(0), cur.FeeMinor
			var settle bool
			if cur.ExternalOrderID != "" {
				if l, ok, err := orderLinkByExternal(ctx, tx, c.ID, cur.ExternalOrderID, true); err != nil {
					return err
				} else if ok && l.State == "imported" && l.PlatformCollected && l.PaymentRecorded && l.SettledAt == nil &&
					strings.EqualFold(orDefault(l.Currency, cur.Currency), cur.Currency) {
					credit, settle = l.TotalMinor-l.FeeMinor-l.ReducedMinor, true
					// a fee the channel kept at payment was expensed then (and is already out of clearing): only the
					// report's fee beyond it is booked now, as matchGroup does
					fee = max(cur.FeeMinor-l.FeeMinor, 0)
				}
			}
			reported := cur.GrossMinor - cur.RefundMinor - cur.FeeMinor
			adj := reported - (credit - fee)
			ref := "settlement:" + c.ID.String() + ":" + imp.ExternalID + ":" + id.String()
			e, err := s.postSettlement(db.WithTx(ctx, tx), led, tid, c, cfg, clearing, imp, credit, fee, adj, 0, ref)
			if err != nil {
				return err
			}
			entry = &e
			if settle {
				if _, err := settleOrderLinks(ctx, tx, c.ID, []string{cur.ExternalOrderID}, nil, "gateway", now); err != nil {
					return err
				}
			}
			status = reconAccepted
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.reconciliation_items SET status=$2, resolution=$3, decided_by=left($4,200), decided_at=$5,
			journal_entry_id=$6, updated_at=$5 WHERE id=$1`, id, status, resolution, actor, now, entry); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.settlement_imports SET queued = (SELECT count(*) FROM connect.reconciliation_items
			WHERE import_id=$1 AND status='open'), status = CASE WHEN (SELECT count(*) FROM connect.reconciliation_items WHERE import_id=$1
			AND status='open') = 0 THEN 'booked' ELSE status END, updated_at=$2 WHERE id=$1`, cur.ImportID, now); err != nil {
			return err
		}
		return s.audit(ctx, tx, "connect.reconciliation."+decision, "connect.reconciliation_item", id.String(),
			map[string]any{"reason": cur.Reason, "status": cur.Status}, map[string]any{"status": status, "note": note, "journal_entry_id": entry})
	})
	if err != nil {
		return x, err
	}
	err = s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		x, err = scanRecon(tx.QueryRow(ctx, `SELECT `+reconCols+` FROM connect.reconciliation_items WHERE id=$1`, id))
		return err
	})
	return x, err
}

// RerunImport retries every open item of an import (recovery); returns how many resolved.
func (s *service) RerunImport(ctx context.Context, tid, importID uuid.UUID) (int, error) {
	items, err := s.openItems(ctx, tid, "import_id", importID)
	if err != nil {
		return 0, err
	}
	return s.retryItems(ctx, tid, items)
}

func (s *service) openItems(ctx context.Context, tid uuid.UUID, col string, id uuid.UUID) ([]ReconciliationItem, error) {
	var out []ReconciliationItem
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		if col == "import_id" {
			if _, err := scanImport(tx.QueryRow(ctx, `SELECT `+importCols+` FROM connect.settlement_imports WHERE id=$1`, id)); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, `SELECT `+reconCols+` FROM connect.reconciliation_items WHERE `+col+`=$1 AND status='open'
			AND external_order_id <> '' ORDER BY created_at, id LIMIT 500`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanRecon(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

func (s *service) retryItems(ctx context.Context, tid uuid.UUID, items []ReconciliationItem) (int, error) {
	n := 0
	for _, x := range items {
		got, err := s.ResolveReconciliation(ctx, tid, x.ID, "retry", "")
		if err != nil {
			return n, err
		}
		if got.Status == reconResolved {
			n++
		}
	}
	return n, nil
}

// PullSettlements imports the gateway settlement reports an adapter offers (commerce.SettlementReporter), at most
// every payouts_poll_interval_minutes, then retries the connection's open items (recovery).
func (s *service) PullSettlements(ctx context.Context, tid uuid.UUID, c Connection, p commerce.Provider) error {
	rep, ok := p.(commerce.SettlementReporter)
	if !ok {
		return nil
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	var cursor string
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		cursor, err = getCursor(ctx, tx, c.ID, "settlements")
		return err
	}); err != nil {
		return err
	}
	since := c.ConnectedAt.Add(-30 * 24 * time.Hour)
	var last time.Time
	if cursor != "" {
		if t, err := time.Parse(time.RFC3339Nano, cursor); err == nil {
			since = t
		}
	}
	reports, err := rep.ListSettlementReports(ctx, since)
	if errors.Is(err, commerce.ErrUnsupported) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, r := range reports {
		if _, err := s.ImportSettlementReport(audit.WithActor(ctx, audit.System("connect:settlements")), tid, c.ID, r, "api"); err != nil &&
			!apperr.IsConflict(err) {
			return err
		}
		if r.SettledAt.After(last) {
			last = r.SettledAt
		}
	}
	_ = cfg
	if !last.IsZero() {
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return setCursor(ctx, tx, tid, c.ID, "settlements", last.UTC().Format(time.RFC3339Nano), s.now())
		}); err != nil {
			return err
		}
	}
	items, err := s.openItems(ctx, tid, "connection_id", c.ID)
	if err != nil {
		return err
	}
	_, err = s.retryItems(audit.WithActor(ctx, audit.System("connect:settlements")), tid, items)
	return err
}

// settlementsDue reports whether the connection's settlement reports are due for a pull (and records the check).
func (s *service) settlementsDue(ctx context.Context, tid uuid.UUID, c Connection, cfg Settings) bool {
	now := s.now()
	due := false
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		last, err := getCursor(ctx, tx, c.ID, "settlements_checked")
		if err != nil {
			return err
		}
		if t, perr := time.Parse(time.RFC3339Nano, last); perr == nil && now.Sub(t) < time.Duration(cfg.PayoutsPollMinutes)*time.Minute {
			return nil
		}
		due = true
		return setCursor(ctx, tx, tid, c.ID, "settlements_checked", now.UTC().Format(time.RFC3339Nano), now)
	})
	return due
}

// --- CSV ----------------------------------------------------------------------------------------------------------

// ParseSettlementCSV reads the settlement template: header settlement_id, external_order_id, type (sale | refund |
// fee | adjustment), amount (decimal, major units, signed as the gateway shows it: refunds and fees may be negative
// or positive — they are taken as money out), currency, settled_at (RFC 3339 or YYYY-MM-DD), description. One CSV may
// carry several settlements.
func ParseSettlementCSV(r io.Reader, defaultCurrency string) ([]commerce.SettlementReport, error) {
	cr := csv.NewReader(io.LimitReader(r, csvMaxBytes))
	cr.TrimLeadingSpace = true
	cr.FieldsPerRecord = -1
	head, err := cr.Read()
	if err != nil {
		return nil, apperr.Invalid("invalid CSV", apperr.Field("csv", "invalid", "a header row is required"))
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	for _, need := range []string{"settlement_id", "type", "amount"} {
		if _, ok := col[need]; !ok {
			return nil, apperr.Invalid("invalid CSV", apperr.Field("csv", "missing_column", "column "+need+" is required"))
		}
	}
	get := func(rec []string, name string) string {
		if i, ok := col[name]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	by := map[string]*commerce.SettlementReport{}
	var order []string
	var fes []apperr.FieldError
	row := 1
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		row++
		if err != nil {
			return nil, apperr.Invalid("invalid CSV", apperr.Field("csv", "invalid", fmt.Sprintf("row %d: %v", row, err)))
		}
		if row > reportMaxRows+1 {
			return nil, apperr.Invalid("invalid CSV", apperr.Field("csv", "too_many_rows", fmt.Sprintf("at most %d rows", reportMaxRows)))
		}
		id := get(rec, "settlement_id")
		cur := strings.ToUpper(orDefault(get(rec, "currency"), defaultCurrency))
		typ := strings.ToLower(get(rec, "type"))
		amt, aerr := money.Parse(get(rec, "amount"), cur)
		if id == "" || aerr != nil || len(cur) != 3 {
			fes = append(fes, apperr.Field(fmt.Sprintf("csv[%d]", row), "invalid", "settlement_id, a decimal amount and a currency are required"))
			continue
		}
		switch typ {
		case commerce.SettlementRefund, commerce.SettlementFee:
			if amt.Minor > 0 {
				amt.Minor = -amt.Minor // money out, whichever sign the gateway prints
			}
		case commerce.SettlementSale, commerce.SettlementAdjustment:
		default:
			fes = append(fes, apperr.Field(fmt.Sprintf("csv[%d].type", row), "invalid", "sale, refund, fee or adjustment"))
			continue
		}
		rep := by[id]
		if rep == nil {
			rep = &commerce.SettlementReport{ExternalID: id, Currency: cur}
			by[id] = rep
			order = append(order, id)
		}
		if rep.Currency != cur {
			fes = append(fes, apperr.Field(fmt.Sprintf("csv[%d].currency", row), "mixed", "one settlement has one currency"))
			continue
		}
		if t := parseDay(get(rec, "settled_at")); !t.IsZero() && t.After(rep.SettledAt) {
			rep.SettledAt = t
		}
		rep.Lines = append(rep.Lines, commerce.SettlementLine{ExternalOrderID: get(rec, "external_order_id"), Type: typ, Amount: amt,
			Description: cleanText(get(rec, "description"), 200)})
	}
	if len(fes) > 0 {
		return nil, apperr.Invalid("invalid CSV", fes...)
	}
	if len(order) == 0 {
		return nil, apperr.Invalid("invalid CSV", apperr.Field("csv", "empty", "no settlement lines"))
	}
	out := make([]commerce.SettlementReport, 0, len(order))
	for _, id := range order {
		out = append(out, *by[id])
	}
	return out, nil
}

func parseDay(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

// --- HTTP ---------------------------------------------------------------------------------------------------------

func (m *Module) importSettlementCSV(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		CSV string `json:"csv"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if len(in.CSV) > csvMaxBytes {
		return apperr.Invalid("invalid CSV", apperr.Field("csv", "too_large", "at most 1 MB"))
	}
	c, err := m.svc.getConnection(r.Context(), tid, id)
	if err != nil {
		return err
	}
	reports, err := ParseSettlementCSV(strings.NewReader(in.CSV), orDefault(c.Currency, "BDT"))
	if err != nil {
		return err
	}
	out := []SettlementImport{}
	for _, rep := range reports {
		x, err := m.svc.ImportSettlementReport(r.Context(), tid, id, rep, "csv")
		if err != nil {
			return err
		}
		out = append(out, x)
	}
	return httpx.Created(w, map[string]any{"data": out})
}

func (m *Module) listSettlementImports(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	v, err := m.svc.ListSettlementImports(r.Context(), tid, id)
	return httpx.Reply(w, httpx.ListOf(v), err)
}

func (m *Module) rerunSettlement(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	n, err := m.svc.RerunImport(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"resolved": n})
}

func (m *Module) listReconciliation(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	var conn *uuid.UUID
	if v := r.URL.Query().Get("connection_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return apperr.Invalid("invalid connection_id", apperr.Field("connection_id", "invalid", "a uuid"))
		}
		conn = &id
	}
	st := r.URL.Query().Get("status")
	switch st {
	case "", reconOpen, reconAccepted, reconIgnored, reconResolved:
	default:
		return apperr.Invalid("invalid status", apperr.Field("status", "invalid", "open, accepted, ignored or resolved"))
	}
	v, err := m.svc.ListReconciliation(r.Context(), tid, conn, st)
	return httpx.Reply(w, httpx.ListOf(v), err)
}

func (m *Module) resolveReconciliation(decision string) func(w http.ResponseWriter, r *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		tid, err := tenant(r)
		if err != nil {
			return err
		}
		id, err := idParam(r)
		if err != nil {
			return err
		}
		var in struct {
			Note string `json:"note"`
		}
		if r.ContentLength != 0 {
			if err := httpx.Decode(r, &in); err != nil {
				return err
			}
		}
		v, err := m.svc.ResolveReconciliation(r.Context(), tid, id, decision, in.Note)
		return httpx.Reply(w, v, err)
	}
}
