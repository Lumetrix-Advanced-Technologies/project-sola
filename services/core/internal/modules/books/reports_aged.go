package books

import (
	"context"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// --- aged receivables / payables ------------------------------------------------------------------------------------

// AgedBucket is the age of an open document (AgeBucket).
type AgedBucket = string

// The age buckets.
const (
	BucketCurrent AgedBucket = "current"
	Bucket1To30   AgedBucket = "1_30"
	Bucket31To60  AgedBucket = "31_60"
	Bucket61To90  AgedBucket = "61_90"
	Bucket90Plus  AgedBucket = "90_plus"
)

// AgedItem is one open document.
type AgedItem struct {
	InvoiceID      uuid.UUID   `json:"invoice_id"`
	Number         string      `json:"number"`
	Kind           InvoiceKind `json:"kind"`
	ContactID      *uuid.UUID  `json:"contact_id"`
	PartnerName    string      `json:"partner_name"`
	OrderNumber    string      `json:"order_number"`
	IssueDate      Date        `json:"issue_date"`
	DueDate        Date        `json:"due_date"`
	DaysOverdue    int         `json:"days_overdue"`
	Bucket         AgedBucket  `json:"bucket"`
	AmountDueMinor int64       `json:"amount_due_minor"`
}

// AgedPartner aggregates a partner's open documents per bucket.
type AgedPartner struct {
	ContactID   *uuid.UUID       `json:"contact_id"`
	PartnerName string           `json:"partner_name"`
	Buckets     map[string]int64 `json:"buckets" ts:"Record<AgeBucket, number>"`
	TotalMinor  int64            `json:"total_minor"`
}

// AgedReport is GET /reports/aged-receivables (and aged-payables).
type AgedReport struct {
	Kind       string           `json:"kind" ts:"'payable' | 'receivable'"` // receivable | payable
	Currency   string           `json:"currency"`
	AsOf       Date             `json:"as_of"`
	Buckets    []AgedBucket     `json:"buckets"`
	Totals     map[string]int64 `json:"totals" ts:"Record<AgeBucket, number>"`
	TotalMinor int64            `json:"total_minor"`
	Partners   []AgedPartner    `json:"partners"`
	Items      []AgedItem       `json:"items"`
}

// Aged lists open invoices (receivable) or bills (payable) by days past due: current (not yet due), 1–30,
// 31–60, 61–90 and 90+ days (the "0–30" bucket of the spec is current + 1–30). Credit notes not yet applied
// reduce the partner's total.
func (s *service) Aged(ctx context.Context, tid uuid.UUID, kind string, asOf Date) (AgedReport, error) {
	c, err := s.reportCompany(ctx, tid, uuid.Nil)
	if err != nil {
		return AgedReport{}, err
	}
	if asOf.IsZero() {
		asOf = s.today()
	}
	kinds := []string{KindOutInvoice, KindOutRefund}
	if kind == "payable" {
		kinds = []string{KindInInvoice, KindInRefund}
	} else {
		kind = "receivable"
	}
	rep := AgedReport{Kind: kind, Currency: c.BaseCurrency, AsOf: asOf, Buckets: AgeBuckets, Totals: map[string]int64{},
		Partners: []AgedPartner{}, Items: []AgedItem{}}
	for _, b := range AgeBuckets {
		rep.Totals[b] = 0
	}
	err = s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		// What was open AS OF the date: documents issued by then, less the settlements effective by then (an
		// allocation counts from the accounting date of the entry that moved AR/AP — its transfer entry, the
		// payment or the credit note — until the date its reversal took effect). A payment's allocation never
		// counts before the end of one the payment had un-applied before it was made: a refund un-applies a
		// payment on the document's own receivable (no transfer entry) and applies the rest again, and both
		// counted from the payment's date settled the document twice (BUG-0449). An un-apply takes effect on its
		// business date (reversed_on: the refund's date for an allocation without entries, not the day it was
		// recorded; BUG-1017); reversed_at's Dhaka day only dates allocations un-applied before it was stored. Paid
		// documents are included so a past date shows them as open.
		rows, err := tx.Query(ctx, `SELECT i.id, coalesce(i.number, ''), i.kind, coalesce(i.contact_id, i.supplier_id), i.partner_name,
			i.order_number, i.issue_date, i.due_date,
			-- base currency: amounts × the posting rate
			round((i.total_minor - coalesce(st.settled, 0)) * i.fx_rate)::bigint
			FROM books.invoices i
			LEFT JOIN LATERAL (
				SELECT sum(a.amount_minor) AS settled
				  FROM books.payment_allocations a
				  LEFT JOIN books.journal_entries ae ON ae.id = a.entry_id
				  LEFT JOIN books.journal_entries ar ON ar.id = a.reversal_entry_id
				  LEFT JOIN books.payments p ON p.id = a.payment_id
				  LEFT JOIN books.journal_entries pe ON pe.id = p.entry_id
				  LEFT JOIN books.journal_entries pr ON pr.id = pe.reversed_by
				  LEFT JOIN books.invoices cn ON cn.id = a.credit_note_id
				  LEFT JOIN LATERAL (
					SELECT max(coalesce(a2.reversed_on, ar2.entry_date, (a2.reversed_at AT TIME ZONE 'Asia/Dhaka')::date)) AS freed
					  FROM books.payment_allocations a2
					  LEFT JOIN books.journal_entries ar2 ON ar2.id = a2.reversal_entry_id
					 WHERE a2.payment_id = a.payment_id AND a2.id <> a.id AND a2.reversed_at <= a.allocated_at
				  ) fr ON true
				 WHERE CASE WHEN i.kind IN ('out_refund', 'in_refund')
				            THEN a.credit_note_id = i.id OR (a.invoice_id = i.id AND a.payment_id IS NOT NULL)
				            ELSE a.invoice_id = i.id END
				   AND greatest(coalesce(ae.entry_date, pe.entry_date, cn.issue_date), fr.freed) <= $3
				   AND (a.reversed_at IS NULL
				        OR coalesce(a.reversed_on, ar.entry_date, pr.entry_date, (a.reversed_at AT TIME ZONE 'Asia/Dhaka')::date) > $3)
			) st ON true
			WHERE i.company_id = $1 AND i.kind = ANY($2) AND i.state IN ('posted','partial','paid','credited') AND i.issue_date <= $3
			ORDER BY i.due_date, i.number`, c.ID, kinds, asOf)
		if err != nil {
			return err
		}
		items, err := collect(rows, func(r pgx.Row) (AgedItem, error) {
			var it AgedItem
			return it, r.Scan(&it.InvoiceID, &it.Number, &it.Kind, &it.ContactID, &it.PartnerName, &it.OrderNumber, &it.IssueDate,
				&it.DueDate, &it.AmountDueMinor)
		})
		if err != nil {
			return err
		}
		byPartner := map[string]*AgedPartner{}
		var order []string
		for _, it := range items {
			if it.AmountDueMinor == 0 {
				continue
			}
			if IsRefund(it.Kind) {
				it.AmountDueMinor = -it.AmountDueMinor
			}
			it.DaysOverdue = it.DueDate.DaysUntil(asOf)
			it.Bucket = AgeBucket(it.DaysOverdue)
			if it.DaysOverdue < 0 {
				it.DaysOverdue = 0
			}
			rep.Items = append(rep.Items, it)
			rep.Totals[it.Bucket] += it.AmountDueMinor
			rep.TotalMinor += it.AmountDueMinor
			k := it.PartnerName
			if it.ContactID != nil {
				k = it.ContactID.String()
			}
			p := byPartner[k]
			if p == nil {
				p = &AgedPartner{ContactID: it.ContactID, PartnerName: orDefault(it.PartnerName, "(no partner)"), Buckets: map[string]int64{}}
				for _, b := range AgeBuckets {
					p.Buckets[b] = 0
				}
				byPartner[k] = p
				order = append(order, k)
			}
			p.Buckets[it.Bucket] += it.AmountDueMinor
			p.TotalMinor += it.AmountDueMinor
		}
		for _, k := range order {
			rep.Partners = append(rep.Partners, *byPartner[k])
		}
		sort.SliceStable(rep.Partners, func(i, j int) bool { return rep.Partners[i].TotalMinor > rep.Partners[j].TotalMinor })
		return nil
	})
	return rep, err
}
