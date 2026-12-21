package books

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Demo data for "Dhaka Threads Ltd." (`owletly seed`). Idempotent: every document and entry carries a
// deterministic source_ref "seed:<key>" (source_module books), FX rates are inserted only when missing, the bank
// statement is keyed by its name and the period lock is applied once. Running the seeder twice changes nothing.
//
// Story (dates are relative to the seed day, clamped after the opening date = start of the BD fiscal year
// (Jul–Jun) that contains "seed day − 140 days"):
//   - opening balances (cash, bank, bKash, Nagad, courier COD receivable, inventory, fixed assets, payables,
//     VAT payable, a working-capital loan, owner's capital, retained earnings);
//   - every month: warehouse rent, salaries, Meta ads (rising into the winter season), utilities, software,
//     packaging, depreciation, bKash → bank sweep, wallet gateway fees, bank charges;
//   - wholesale (B2B) invoices to crm's demo resellers 36 "Rangdhonu Boutique", 37 "Nakshi Kantha House" and lead
//     38 "Chittagong Fashion Hub" (15 % VAT, net 30): one paid, one partly paid, one overdue with a partial credit
//     note for damaged shawls, one with a 30 % bKash advance, one current, one draft;
//   - a VAT-inclusive cash/bKash sale at the Dhaka Winter Fair stall;
//   - vendor bills from crm contact 39 "Tangail Tant Weavers Co." (input VAT 15 %; one paid by bank, one open)
//     and an exempt packaging bill paid in cash;
//   - FX rates USD/EUR → BDT; a Dhaka Bank statement of the last ~5 weeks, auto-matched, one bank charge
//     reconciled to 6320 and one interest line left for the demo;
//   - the first closed month locked (fiscal periods) once it is ~100 days old.
//
// COD social-commerce revenue (courier receivables, COGS, RTO losses, advances) arrives through the events sales,
// stock and shield seed (sales.order.*, stock.*, shield.*), which books consumes like any other event.

// crmSeedNamespace is crm's documented UUIDv5 namespace for demo ids (kb/architecture/modules/crm.md §4.1):
// contact NN = uuid.NewSHA1(ns, "<tenant_id>:contact:NN"). Copied (not imported) — modules never import each other.
var crmSeedNamespace = uuid.MustParse("6f0c7f4e-2c1b-5a7d-9e1f-63726d736565")

// seedContactID returns crm's deterministic id of demo contact n (1–40).
func seedContactID(tid uuid.UUID, n int) *uuid.UUID {
	id := uuid.NewSHA1(crmSeedNamespace, []byte(fmt.Sprintf("%s:contact:%02d", tid, n)))
	return &id
}

// tk converts whole taka to minor units (paisa).
func tk(taka int64) int64 { return taka * 100 }

const (
	seedActor        = "books.seed"
	seedStatementTag = "Dhaka Bank current a/c"
)

// seedTaxRegistration declares the demo company VAT-registered (Mushak-6.3 invoices, VAT15 default) with the same
// fictional BIN identity seeds, once: a status already declared is never overwritten. Bangladeshi demo tenants only.
func (s *service) seedTaxRegistration(ctx context.Context, tid uuid.UUID, name string) error {
	return s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE books.companies SET tax_status = 'registered_vat', tax_id = '004587219-0101',
			legal_name = CASE WHEN legal_name = '' THEN $1 ELSE legal_name END,
			address = CASE WHEN address = '' THEN 'House 12, Road 5, Dhanmondi, Dhaka 1205' ELSE address END, updated_at = $2
			WHERE is_default AND country = 'BD' AND tax_status = ''`, truncate(name, 200), s.now())
		return err
	})
}

type seeder struct {
	s     *service
	tid   uuid.UUID
	c     Company
	today Date
	open  Date // opening-balance date (fiscal year start)
}

func (s *service) seed(ctx context.Context, tid uuid.UUID) error {
	ctx = audit.WithActor(ctx, audit.System(seedActor))
	name := "Dhaka Threads Ltd."
	if s.d.Platform != nil && s.d.Platform.Tenancy != nil {
		if t, err := s.d.Platform.Tenancy.GetTenant(ctx, tid); err == nil && strings.TrimSpace(t.Name) != "" {
			name = t.Name
		}
	}
	if _, err := s.Provision(ctx, tid, name); err != nil {
		return fmt.Errorf("books seed: provision: %w", err)
	}
	if err := s.seedTaxRegistration(ctx, tid, name); err != nil {
		return fmt.Errorf("books seed: tax registration: %w", err)
	}
	sd := &seeder{s: s, tid: tid, today: s.today()}
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		sd.c = c
		sd.open, _ = FiscalYearRange(FiscalYear(sd.today.AddDays(-140), c.FiscalYearStartMonth), c.FiscalYearStartMonth)
		for fy := FiscalYear(sd.open, c.FiscalYearStartMonth); fy <= FiscalYear(sd.today, c.FiscalYearStartMonth); fy++ {
			if err := ensurePeriods(ctx, tx, tid, c, fy, s.now()); err != nil {
				return err
			}
		}
		steps := []func(context.Context, pgx.Tx) error{sd.opening, sd.monthly, sd.wholesale, sd.fairSale, sd.vendorBills}
		for _, step := range steps {
			if err := step(ctx, tx); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("books seed: documents: %w", err)
	}
	if err := sd.fxRates(ctx); err != nil {
		return fmt.Errorf("books seed: fx rates: %w", err)
	}
	if err := sd.bankStatement(ctx); err != nil {
		return fmt.Errorf("books seed: bank statement: %w", err)
	}
	if err := sd.lock(ctx); err != nil {
		return fmt.Errorf("books seed: lock: %w", err)
	}
	return nil
}

// day returns the date n days before the seed day, never on/before the opening date.
func (sd *seeder) day(n int) Date {
	d := sd.today.AddDays(-n)
	if !d.After(sd.open) {
		d = sd.open.AddDays(1)
	}
	return d
}

func (sd *seeder) entry(ctx context.Context, tx pgx.Tx, key, journal string, date Date, ref, memo, sourceType string, lines ...PostLine) error {
	_, err := sd.s.postTx(ctx, tx, sd.tid, PostInput{CompanyID: sd.c.ID, JournalCode: journal, Date: date, Ref: ref, Memo: memo,
		SourceModule: sourceBooks, SourceType: sourceType, SourceRef: "seed:" + key, CreatedBy: seedActor, Automated: true, Lines: lines})
	if err != nil {
		return fmt.Errorf("entry %s: %w", key, err)
	}
	return nil
}

func seedDr(code string, taka int64, desc string) PostLine {
	return PostLine{AccountCode: code, Debit: tk(taka), Description: desc}
}

func seedCr(code string, taka int64, desc string) PostLine {
	return PostLine{AccountCode: code, Credit: tk(taka), Description: desc}
}

// opening posts the opening balance entry; retained earnings take the balancing figure.
func (sd *seeder) opening(ctx context.Context, tx pgx.Tx) error {
	tangail := seedContactID(sd.tid, 39)
	lines := []PostLine{
		seedDr("1101", 45_000, "Cash in hand (shop till + safe)"),
		seedDr("1102", 5_000, "Petty cash"),
		seedDr("1110", 860_000, "Dhaka Bank current account"),
		seedDr("1150", 125_000, "bKash merchant wallet"),
		seedDr("1151", 38_500, "Nagad merchant wallet"),
		seedDr("1131", 72_400, "Steadfast COD collections not yet paid out"),
		seedDr("1140", 1_240_000, "Opening stock (MAIN + CTG) at cost"),
		seedDr("1190", 150_000, "Warehouse rent deposit"),
		seedDr("1210", 220_000, "Racks, tables, shop fit-out"),
		seedDr("1220", 310_000, "Laptops, label printers, phones"),
		seedCr("1290", 85_000, "Accumulated depreciation b/f"),
		{AccountCode: "2110", Credit: tk(215_000), ContactID: tangail, PartnerName: "Tangail Tant Weavers Co.", Description: "Unpaid fabric bills (June)"},
		seedCr("2210", 48_600, "June VAT (Mushak-9.1) payable"),
		seedCr("2410", 48_000, "June salaries payable"),
		seedCr("2510", 500_000, "Working-capital loan (Dhaka Bank)"),
		seedCr("3100", 1_500_000, "Owner's capital"),
	}
	var dsum, csum int64
	for _, l := range lines {
		dsum += l.Debit
		csum += l.Credit
	}
	lines = append(lines, PostLine{AccountCode: "3300", Credit: dsum - csum, Description: "Retained earnings b/f"})
	return sd.entry(ctx, tx, "opening-balance", "MISC", sd.open, "OPENING", "Opening balances (migrated from the previous accountant's ledger)",
		"opening_balance", lines...)
}

// monthly posts the recurring operating costs of every month since the opening date (only dates ≤ today).
func (sd *seeder) monthly(ctx context.Context, tx pgx.Tx) error {
	tangail := seedContactID(sd.tid, 39)
	// clear the June balances in July
	if d := sd.open.AddDays(5); !d.After(sd.today) {
		if err := sd.entry(ctx, tx, "june-salaries", "BNK", d, "SAL-JUN", "June salaries paid", "manual",
			seedDr("2410", 48_000, "June salaries"), seedCr("1110", 48_000, "Salary transfer")); err != nil {
			return err
		}
	}
	if d := sd.open.AddDays(6); !d.After(sd.today) {
		if err := sd.entry(ctx, tx, "steadfast-june-payout", "BNK", d, "SF-PAYOUT-0607", "Steadfast payout for June parcels", "manual",
			seedDr("1110", 72_400, "Steadfast payout"), seedCr("1131", 72_400, "June COD collections")); err != nil {
			return err
		}
	}
	if d := sd.open.AddDays(14); !d.After(sd.today) {
		if err := sd.entry(ctx, tx, "june-vat", "BNK", d, "MUSHAK-9.1-JUN", "June VAT return paid (Mushak-9.1, e-return)", "manual",
			seedDr("2210", 48_600, "June output VAT"), seedCr("1110", 48_600, "A-challan")); err != nil {
			return err
		}
	}
	if d := sd.open.AddDays(17); !d.After(sd.today) {
		if err := sd.entry(ctx, tx, "tangail-june-bills", "BNK", d, "TT-JUNE", "Tangail Tant Weavers — June bills settled", "manual",
			PostLine{AccountCode: "2110", Debit: tk(215_000), ContactID: tangail, PartnerName: "Tangail Tant Weavers Co.", Description: "June bills"},
			seedCr("1110", 215_000, "Bank transfer (BEFTN)")); err != nil {
			return err
		}
	}
	for i, m := 0, sd.open; !m.After(sd.today); i, m = i+1, m.EndOfMonth().AddDays(1) {
		month := fmt.Sprintf("%04d-%02d", m.Year(), int(m.Month()))
		label := m.Time().Format("Jan 2006")
		at := func(day int) (Date, bool) {
			d := NewDate(m.Year(), m.Month(), day)
			if day > m.EndOfMonth().Day() {
				d = m.EndOfMonth()
			}
			return d, !d.After(sd.today) && d.After(sd.open)
		}
		// costs of a small Dhaka f-commerce shop (3 staff, a shared warehouse room), sized to the revenue the
		// sales / shield seeds produce (UI review 2026-12-01: the old figures drove the bank, cash and bKash
		// accounts below zero and opex to 363 % of revenue)
		meta := int64(14_000 + 4_000*i) // ramps up into the winter season
		type rec struct {
			key, journal  string
			day           int
			ref, memo     string
			debit, credit string
			taka          int64
		}
		recs := []rec{
			{"software", "BNK", 2, "OWL-" + month, "Software subscriptions (Owletly, Canva) " + label, "6450", "1110", 2_900},
			{"rent", "BNK", 5, "RENT-" + month, "Mirpur warehouse & office rent " + label, "6420", "1110", 18_000},
			{"meta-1", "BNK", 10, "META-" + month + "-A", "Meta ads (Facebook/Instagram) — card charge " + label, "6210", "1110", meta / 2},
			{"utilities", "BNK", 12, "DESCO-" + month, "Electricity & internet " + label, "6430", "1110", 4_200},
			{"packaging", "CSH", 15, "PKG-" + month, "Poly mailers, tape, thank-you cards " + label, "6440", "1101", 2_800 + int64(i)*300},
			// the sweep moves only part of the wallet: wallet inflows (advances, wholesale bKash payments) arrive later
			// through events, so a fixed large sweep would overdraw it
			{"bkash-sweep", "BNK", 20, "BKASH-SWEEP-" + month, "bKash merchant wallet → Dhaka Bank " + label, "1110", "1150", 15_000},
			{"meta-2", "BNK", 25, "META-" + month + "-B", "Meta ads (Facebook/Instagram) — card charge " + label, "6210", "1110", meta - meta/2},
			{"gateway", "WAL", 27, "BKASH-FEE-" + month, "bKash merchant charges " + label, "6310", "1150", 650 + int64(i)*90},
			{"bank-charges", "BNK", 28, "BANK-CHG-" + month, "Account maintenance & SMS charges " + label, "6320", "1110", 575},
			{"salaries", "BNK", 31, "SAL-" + month, "Salaries " + label + " (3 staff)", "6410", "1110", 48_000},
			{"depreciation", "MISC", 31, "DEP-" + month, "Monthly depreciation " + label, "6510", "1290", 9_000},
		}
		for _, r := range recs {
			d, ok := at(r.day)
			if !ok {
				continue
			}
			// the current month's bank charge is left for the bank statement (reconciled from the statement line)
			if r.key == "bank-charges" && d.After(sd.today.AddDays(-35)) {
				continue
			}
			if err := sd.entry(ctx, tx, r.key+":"+month, r.journal, d, r.ref, r.memo, "manual",
				seedDr(r.debit, r.taka, r.memo), seedCr(r.credit, r.taka, r.memo)); err != nil {
				return err
			}
		}
	}
	return nil
}

// stockPurchase books a seeded supplier line (finished goods bought for resale, no catalog product id) to
// inventory 1140; without it the line fell back to 6900 Miscellaneous expense and the demo P&L showed
// ৳2.16 lakh of stock purchases as overhead (UI review 2026-12-01).
func stockPurchase(l InvoiceLineInput) InvoiceLineInput {
	l.AccountCode = "1140"
	return l
}

func seedLine(kind, sku, desc string, n int64, unitTaka int64, tax string) InvoiceLineInput {
	t := tax
	return InvoiceLineInput{Kind: kind, SKU: sku, Description: desc, Qty: qty.Int(n), UnitPriceMinor: tk(unitTaka), TaxCode: &t}
}

func (sd *seeder) invoice(ctx context.Context, tx pgx.Tx, key string, in InvoiceInput) (Invoice, error) {
	in.sourceModule, in.sourceRef, in.automated = sourceBooks, "seed:"+key, true
	in.CompanyID = &sd.c.ID
	v, _, err := sd.s.createInvoiceTx(ctx, tx, sd.tid, in)
	if err != nil {
		return v, fmt.Errorf("invoice %s: %w", key, err)
	}
	return v, nil
}

func (sd *seeder) payment(ctx context.Context, tx pgx.Tx, key string, in PaymentInput) error {
	in.sourceModule, in.sourceRef, in.automated = sourceBooks, "seed:"+key, true
	if _, _, err := sd.s.recordPaymentTx(ctx, tx, sd.tid, in); err != nil {
		return fmt.Errorf("payment %s: %w", key, err)
	}
	return nil
}

// wholesale seeds B2B invoices to crm's demo resellers (contacts 36–38).
func (sd *seeder) wholesale(ctx context.Context, tx pgx.Tx) error {
	rangdhonu, nakshi, ctgHub := seedContactID(sd.tid, 36), seedContactID(sd.tid, 37), seedContactID(sd.tid, 38)

	// 1. paid in full by bank
	d1 := sd.day(124)
	inv1, err := sd.invoice(ctx, tx, "wholesale-1", InvoiceInput{Kind: KindOutInvoice, ContactID: rangdhonu, PartnerName: "Rangdhonu Boutique",
		IssueDate: d1, DueDate: d1.AddDays(30), Ref: "PO RB-0712", Notes: "Wholesale — Tangail taant sarees (Eid-ul-Adha restock)", Post: true,
		Lines: []InvoiceLineInput{seedLine("product", "DT-SAREE-001", "Tangail taant saree — assorted colours", 60, 1_400, "VAT15")}})
	if err != nil {
		return err
	}
	if err := sd.payment(ctx, tx, "wholesale-1:pay", PaymentInput{Method: MethodBank, AmountMinor: inv1.TotalMinor, Date: sd.day(101),
		InvoiceID: &inv1.ID, Ref: "BEFTN-RB-0809", Memo: "Rangdhonu Boutique — bank transfer"}); err != nil {
		return err
	}

	// 2. partly paid (bKash), ~3 months old → 61–90 bucket
	d2 := sd.day(88)
	inv2, err := sd.invoice(ctx, tx, "wholesale-2", InvoiceInput{Kind: KindOutInvoice, ContactID: nakshi, PartnerName: "Nakshi Kantha House",
		IssueDate: d2, DueDate: d2.AddDays(30), Ref: "WA order 22-Aug", Notes: "Wholesale — Puja jamdani collection", Post: true,
		Lines: []InvoiceLineInput{
			seedLine("product", "DT-SAREE-002", "Puja jamdani saree", 40, 1_800, "VAT15"),
			seedLine("delivery", "", "Sundarban Courier — Sylhet (bulk)", 1, 1_200, ""),
		}})
	if err != nil {
		return err
	}
	if err := sd.payment(ctx, tx, "wholesale-2:pay", PaymentInput{Method: MethodBkash, AmountMinor: tk(40_000), Date: sd.day(74),
		InvoiceID: &inv2.ID, Ref: "BK8FJ2K91Q", Memo: "Nakshi Kantha House — part payment via bKash"}); err != nil {
		return err
	}

	// 3. overdue, with a partial credit note (4 shawls damaged in transit)
	d3 := sd.day(55)
	inv3, err := sd.invoice(ctx, tx, "wholesale-3", InvoiceInput{Kind: KindOutInvoice, ContactID: rangdhonu, PartnerName: "Rangdhonu Boutique",
		IssueDate: d3, DueDate: d3.AddDays(30), Ref: "PO RB-0925", Notes: "Wholesale — winter shawls & mufflers", Post: true,
		Lines: []InvoiceLineInput{
			seedLine("product", "DT-WINT-004", "Kashmiri-style winter shawl", 80, 1_050, "VAT15"),
			seedLine("product", "DT-WINT-005", "Hand-knitted muffler", 40, 380, "VAT15"),
		}})
	if err != nil {
		return err
	}
	if _, err := sd.invoice(ctx, tx, "wholesale-3:credit", InvoiceInput{Kind: KindOutRefund, OriginInvoiceID: &inv3.ID, IssueDate: sd.day(48),
		Ref: "RMA RB-1002", Notes: "4 shawls damaged in transit (water)", Post: true,
		Lines: []InvoiceLineInput{seedLine("product", "DT-WINT-004", "Kashmiri-style winter shawl — damaged, returned", 4, 1_050, "VAT15")}}); err != nil {
		return err
	}

	// 4. 30 % advance by bKash, balance on delivery (open)
	d4 := sd.day(20)
	inv4, err := sd.invoice(ctx, tx, "wholesale-4", InvoiceInput{Kind: KindOutInvoice, ContactID: rangdhonu, PartnerName: "Rangdhonu Boutique",
		IssueDate: d4, DueDate: d4.AddDays(30), Ref: "PO RB-1030", Notes: "Wholesale — winter panjabi range. 30% advance, balance on delivery.", Post: true,
		Lines: []InvoiceLineInput{
			seedLine("product", "DT-PANJ-001", "Cotton panjabi — winter range", 50, 1_600, "VAT15"),
			seedLine("product", "DT-PANJ-002", "Silk panjabi", 10, 3_450, "VAT15"),
		}})
	if err != nil {
		return err
	}
	if err := sd.payment(ctx, tx, "wholesale-4:advance", PaymentInput{Method: MethodBkash, AmountMinor: inv4.TotalMinor * 30 / 100,
		Date: sd.day(20), InvoiceID: &inv4.ID, Ref: "BK9TX4M27C", Memo: "Rangdhonu Boutique — 30% advance"}); err != nil {
		return err
	}

	// 5. current, unpaid (new reseller)
	d5 := sd.day(7)
	if _, err := sd.invoice(ctx, tx, "wholesale-5", InvoiceInput{Kind: KindOutInvoice, ContactID: ctgHub, PartnerName: "Chittagong Fashion Hub",
		IssueDate: d5, DueDate: d5.AddDays(15), Ref: "Trial order", Notes: "First trial order — three-piece sets", Post: true,
		Lines: []InvoiceLineInput{seedLine("product", "DT-3PC-001", "Lawn three-piece set", 30, 1_250, "VAT15")}}); err != nil {
		return err
	}

	// 6. draft for review
	d6 := sd.day(1)
	_, err = sd.invoice(ctx, tx, "wholesale-6", InvoiceInput{Kind: KindOutInvoice, ContactID: nakshi, PartnerName: "Nakshi Kantha House",
		IssueDate: d6, DueDate: d6.AddDays(30), Ref: "Quote NKH-11", Notes: "Draft — waiting for the buyer to confirm quantities",
		Lines: []InvoiceLineInput{
			seedLine("product", "DT-SAREE-003", "Katan silk saree (wedding season)", 15, 4_200, "VAT15"),
			seedLine("product", "DT-WINT-004", "Kashmiri-style winter shawl", 30, 1_050, "VAT15"),
		}})
	return err
}

// fairSale seeds a VAT-inclusive retail sale at a fair stall, paid in cash and bKash.
func (sd *seeder) fairSale(ctx context.Context, tx pgx.Tx) error {
	incl := true
	d := sd.day(12)
	v, err := sd.invoice(ctx, tx, "winter-fair", InvoiceInput{Kind: KindOutInvoice, PartnerName: "Walk-in customers — Dhaka Winter Fair stall",
		IssueDate: d, DueDate: d, TaxInclusive: &incl, Ref: "FAIR-DAY-1", Notes: "Dhaka Winter Fair (ICCB) — day 1 stall sales, MRP incl. VAT", Post: true,
		Lines: []InvoiceLineInput{
			seedLine("product", "DT-WINT-002", "Fleece hoodie", 12, 1_850, "VAT15"),
			seedLine("product", "DT-WINT-005", "Hand-knitted muffler", 8, 650, "VAT15"),
			seedLine("product", "DT-KIDS-003", "Kids winter romper", 5, 990, "VAT15"),
		}})
	if err != nil {
		return err
	}
	bkash := tk(14_000)
	if bkash > v.TotalMinor {
		bkash = v.TotalMinor / 2
	}
	if err := sd.payment(ctx, tx, "winter-fair:bkash", PaymentInput{Method: MethodBkash, AmountMinor: bkash, Date: d, InvoiceID: &v.ID,
		Ref: "BKFAIR1201", Memo: "Stall bKash QR collections"}); err != nil {
		return err
	}
	return sd.payment(ctx, tx, "winter-fair:cash", PaymentInput{Method: MethodCash, AmountMinor: v.TotalMinor - bkash, Date: d, InvoiceID: &v.ID,
		Ref: "FAIR-CASH-1", Memo: "Stall cash takings"})
}

// vendorBills seeds supplier bills (input VAT) and their payments.
func (sd *seeder) vendorBills(ctx context.Context, tx pgx.Tx) error {
	tangail := seedContactID(sd.tid, 39)
	d1 := sd.day(106)
	b1, err := sd.invoice(ctx, tx, "bill-1", InvoiceInput{Kind: KindInInvoice, SupplierID: tangail, PartnerName: "Tangail Tant Weavers Co.",
		IssueDate: d1, DueDate: d1.AddDays(30), Ref: "TTW/INV/2026/0811", Notes: "Handloom saree fabric — Puja season", Post: true,
		Lines: []InvoiceLineInput{stockPurchase(seedLine("product", "DT-SAREE-001", "Taant saree (finished, wholesale)", 100, 1_200, "VAT15P"))}})
	if err != nil {
		return err
	}
	if err := sd.payment(ctx, tx, "bill-1:pay", PaymentInput{Direction: DirOutbound, Method: MethodBank, AmountMinor: b1.TotalMinor,
		Date: sd.day(78), InvoiceID: &b1.ID, Ref: "BEFTN-TTW-0904", Memo: "Tangail Tant Weavers — bill TTW/INV/2026/0811"}); err != nil {
		return err
	}
	d2 := sd.day(30)
	if _, err := sd.invoice(ctx, tx, "bill-2", InvoiceInput{Kind: KindInInvoice, SupplierID: tangail, PartnerName: "Tangail Tant Weavers Co.",
		IssueDate: d2, DueDate: d2.AddDays(30), Ref: "TTW/INV/2026/1020", Notes: "Winter restock — shawls (net 30)", Post: true,
		Lines: []InvoiceLineInput{stockPurchase(seedLine("product", "DT-WINT-004", "Winter shawl (wholesale)", 120, 800, "VAT15P"))}}); err != nil {
		return err
	}
	d3 := sd.day(66)
	b3, err := sd.invoice(ctx, tx, "bill-3", InvoiceInput{Kind: KindInInvoice, PartnerName: "Dhaka Packaging Supplies",
		IssueDate: d3, DueDate: d3, Ref: "DPS-5521", Notes: "Branded shopping bags (exempt)", Post: true,
		Lines: []InvoiceLineInput{{Kind: "other", Description: "Branded kraft shopping bags × 2,000", Qty: qty.Int(1),
			UnitPriceMinor: tk(22_000), AccountCode: "6440", TaxCode: ptr("VATEXP")}}})
	if err != nil {
		return err
	}
	return sd.payment(ctx, tx, "bill-3:pay", PaymentInput{Direction: DirOutbound, Method: MethodCash, AmountMinor: b3.TotalMinor, Date: d3,
		InvoiceID: &b3.ID, Ref: "DPS-5521-CASH", Memo: "Paid on delivery"})
}

// fxRates seeds weekly USD/EUR → BDT rates (only missing dates; no event for existing ones).
func (sd *seeder) fxRates(ctx context.Context) error {
	usd := []string{"121.8500", "121.9200", "122.0500", "122.1000", "122.0800", "122.2500", "122.3100", "122.4500"}
	eur := []string{"131.4000", "131.9500", "132.2000", "131.8800", "132.4100", "132.9000", "133.1500", "133.0200"}
	for i := range usd {
		d := sd.today.AddDays(-7 * (len(usd) - 1 - i))
		for _, r := range []struct{ from, rate string }{{"USD", usd[i]}, {"EUR", eur[i]}} {
			var exists bool
			if err := sd.s.readTx(ctx, sd.tid, func(ctx context.Context, tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM books.fx_rates WHERE from_currency = $1 AND to_currency = $2 AND rate_date = $3)`,
					r.from, sd.c.BaseCurrency, d).Scan(&exists)
			}); err != nil {
				return err
			}
			if exists {
				continue
			}
			rate, err := ParseRate(r.rate)
			if err != nil {
				return err
			}
			if _, err := sd.s.SetFXRate(ctx, sd.tid, FXRateInput{Date: d, FromCurrency: r.from, ToCurrency: sd.c.BaseCurrency, Rate: rate,
				Source: "Bangladesh Bank (seed)"}); err != nil {
				return err
			}
		}
	}
	return nil
}

// bankStatement imports a Dhaka Bank statement for the last ~5 weeks built from the posted bank lines, plus a
// bank charge (reconciled to 6320 here) and an interest credit (left for the demo), then auto-matches it.
func (sd *seeder) bankStatement(ctx context.Context) error {
	if !sd.s.d.Flags.Enabled(ctx, sd.tid, FlagBankReconcilation) {
		return nil
	}
	from, to := sd.today.AddDays(-35), sd.today.AddDays(-1)
	if !from.After(sd.open) {
		from = sd.open.AddDays(1)
	}
	name := fmt.Sprintf("%s — %s to %s", seedStatementTag, from, to)
	var exists bool
	var start int64
	var lines []StatementLineInput
	err := sd.s.readTx(ctx, sd.tid, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM books.bank_statements s JOIN books.accounts a ON a.id = s.account_id
			WHERE a.company_id = $1 AND a.code = '1110' AND s.name LIKE $2)`, sd.c.ID, seedStatementTag+"%").Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(l.debit_minor - l.credit_minor), 0)::bigint
			FROM books.journal_lines l JOIN books.journal_entries e ON e.id = l.entry_id JOIN books.accounts a ON a.id = l.account_id
			WHERE a.company_id = $1 AND a.code = '1110' AND l.entry_date < $2`, sd.c.ID, from).Scan(&start); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT l.id, e.entry_date, l.debit_minor - l.credit_minor, COALESCE(NULLIF(e.ref, ''), e.number), e.memo
			FROM books.journal_lines l JOIN books.journal_entries e ON e.id = l.entry_id JOIN books.accounts a ON a.id = l.account_id
			WHERE a.company_id = $1 AND a.code = '1110' AND l.entry_date BETWEEN $2 AND $3
			  AND NOT EXISTS (SELECT 1 FROM books.bank_statement_lines b WHERE b.journal_line_id = l.id)
			ORDER BY e.entry_date, e.number, l.id`, sd.c.ID, from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var l StatementLineInput
			if err := rows.Scan(&id, &l.Date, &l.AmountMinor, &l.Ref, &l.Description); err != nil {
				return err
			}
			l.ExternalID = "seed-" + id.String()
			l.Description = truncate(l.Description, 500)
			lines = append(lines, l)
		}
		return rows.Err()
	})
	if err != nil || exists {
		return err
	}
	lines = append(lines,
		StatementLineInput{Date: to.AddDays(-3), AmountMinor: -tk(575), Ref: "CHG/SMS", Description: "Account maintenance fee + SMS alert charges",
			ExternalID: "seed-bank-charge-" + to.String()},
		StatementLineInput{Date: to, AmountMinor: 31_240, Ref: "INT/CR", Description: "Interest credited (SND balance)",
			ExternalID: "seed-interest-" + to.String()},
	)
	res, err := sd.s.ImportStatement(ctx, sd.tid, StatementImport{AccountCode: "1110", Name: name, StatementDate: to,
		StartingBalanceMinor: &start, Lines: lines, AutoMatch: true})
	if err != nil {
		if apperr.HasCode(err, "statement_exists") || apperr.HasCode(err, "statement_empty") {
			return nil
		}
		return err
	}
	stmt, err := sd.s.GetStatement(ctx, sd.tid, res.Statement.ID)
	if err != nil {
		return err
	}
	for _, l := range stmt.Lines {
		if l.State == "unmatched" && strings.HasPrefix(l.ExternalID, "seed-bank-charge-") {
			if _, err := sd.s.Reconcile(ctx, sd.tid, l.ID, ReconcileInput{CounterpartAccountCode: "6320",
				Description: "Bank charges (from statement)"}); err != nil {
				return err
			}
		}
	}
	return nil
}

// lock hard-locks the first closed month once it is ~100 days old (demo of period locking).
func (sd *seeder) lock(ctx context.Context) error {
	through := sd.today.AddDays(-100).StartOfMonth().AddDays(-1)
	if through.Before(sd.open) || (!sd.c.LockDate.IsZero() && !through.After(sd.c.LockDate)) {
		return nil
	}
	if _, err := sd.s.LockPeriod(ctx, sd.tid, sd.c.ID, through); err != nil && !apperr.HasCode(err, "already_locked") {
		return err
	}
	return nil
}
