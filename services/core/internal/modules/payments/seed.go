package payments

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Demo data (`owletly seed`, idempotent): the workspace's country-pack default provider is enabled (Dhaka Threads,
// BD → bKash, in simulator mode on a dev stack) and a few historical attempts are recorded — captured, partly
// and fully refunded, failed then paid — tied to the prepaid orders sales seeded when crm and sales are there
// (resolved through contracts.Contacts / contracts.Orders), otherwise to standalone demo references.
// Historical rows publish no events (books seeds its own history); ids are deterministic (UUIDv5).

var seedNS = uuid.MustParse("3b7f1c52-9e0d-5c4a-8f61-70617967656e")

func seedID(tenantID uuid.UUID, kind string, n int) uuid.UUID {
	return uuid.NewSHA1(seedNS, []byte(fmt.Sprintf("%s:%s:%d", tenantID, kind, n)))
}

// crm's coordination phone of demo contact n (crm.md §4.1).
func seedPhone(n int) string {
	ops := []string{"17", "18", "19", "15", "16", "13"}
	return fmt.Sprintf("+880%s115000%02d", ops[(n-1)%len(ops)], n)
}

// Seed implements module.Seeder.
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	s := m.svc
	if s == nil {
		s = newService(d)
	}
	ctx = audit.WithActor(ctx, audit.System("seed"))
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		d.Log.Info("payments seed: workspace profile unavailable; skipped", "code", err.Error())
		return nil
	}
	provider := prof.Pack.DefaultCheckoutProvider()
	if provider == "" {
		return nil
	}
	if err := s.SetProviderEnabled(ctx, tenantID, provider, true, "seed"); err != nil {
		return fmt.Errorf("payments seed: enable %s: %w", provider, err)
	}
	refs := s.seedRefs(ctx, tenantID, prof)
	return s.seedHistory(ctx, tenantID, provider, prof.Pack.Currency, refs)
}

type seedRef struct {
	purpose string
	refType string
	refID   uuid.UUID
	amount  money.Amount
	at      time.Time
	last4   string
}

// seedRefs finds up to four prepaid orders seeded by sales; standalone references otherwise.
func (s *service) seedRefs(ctx context.Context, tenantID uuid.UUID, prof contracts.WorkspaceProfile) []seedRef {
	var out []seedRef
	contacts, errC := ports.Get[contracts.Contacts](s.d.Ports)
	orders, errO := ports.Get[contracts.Orders](s.d.Ports)
	if errC == nil && errO == nil {
		for n := 1; n <= 39 && len(out) < 4; n++ {
			c, err := contacts.FindByPhone(ctx, tenantID, seedPhone(n))
			if err != nil {
				continue
			}
			list, err := orders.ListOrdersByContact(ctx, tenantID, c.ID, 50)
			if err != nil {
				continue
			}
			slices.SortFunc(list, func(a, b contracts.OrderSnapshot) int { return a.CreatedAt.Compare(b.CreatedAt) })
			for _, o := range list {
				if len(out) == 4 {
					break
				}
				// sales records online prepayments as payment_method prepaid (the whole total) or partial (the
				// delivery charge in advance, the rest cash on delivery)
				purpose, amount := contracts.PaymentPurposeOrderPrepayment, o.Totals.Total
				switch strings.ToLower(o.PaymentMethod) {
				case "prepaid":
				case "partial":
					purpose, amount = contracts.PaymentPurposeAdvanceFee, o.Totals.Delivery
				default:
					continue
				}
				if amount.Minor <= 0 || o.Totals.Paid.Minor < amount.Minor {
					continue
				}
				last4 := ""
				if p := o.Customer.Phone; len(p) >= 4 {
					last4 = p[len(p)-4:]
				}
				out = append(out, seedRef{purpose: purpose, refType: "sales.order", refID: o.ID, amount: amount, at: o.CreatedAt.Add(4 * time.Minute), last4: last4})
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	cur := orDefault(prof.Pack.Currency, "BDT")
	now := s.now()
	for i, minor := range []int64{150000, 89000, 42000, 120000} {
		out = append(out, seedRef{purpose: contracts.PaymentPurposeOrderPrepayment, refType: "payments.demo", refID: seedID(tenantID, "demo-ref", i+1), amount: money.New(minor, cur),
			at: now.AddDate(0, 0, -(12 - i*3)), last4: fmt.Sprintf("%04d", 1001+i*111)})
	}
	return out
}

// seedHistory writes the historical attempts (ON CONFLICT DO NOTHING: a re-run changes nothing).
func (s *service) seedHistory(ctx context.Context, tenantID uuid.UUID, provider, currency string, refs []seedRef) error {
	mode := s.modeOf(provider, Settings{})
	if s.d.Integr.Simulated() {
		mode = contracts.PaymentModeSimulator
	}
	ret := strings.TrimRight(s.d.Config.PublicBaseURL, "/") + "/pay/done"
	type plan struct {
		ref      seedRef
		number   int
		status   string
		refunded int64
		failure  string
	}
	var plans []plan
	for i, r := range refs {
		switch i {
		case 0:
			plans = append(plans, plan{ref: r, number: 1, status: stCaptured})
		case 1:
			plans = append(plans, plan{ref: r, number: 1, status: stPartiallyRefunded, refunded: r.amount.Minor / 5})
		case 2:
			plans = append(plans, plan{ref: r, number: 1, status: stFailed, failure: "insufficient_balance"},
				plan{ref: r, number: 2, status: stCaptured})
		case 3:
			plans = append(plans, plan{ref: r, number: 1, status: stRefunded, refunded: r.amount.Minor})
		}
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		for i, p := range plans {
			kind := "attempt"
			if p.ref.refType == "sales.order" {
				kind = "order-attempt" // distinct ids: a later seed with orders available adds them
			}
			id := seedID(tenantID, kind, i+1)
			at := p.ref.at.Add(time.Duration(p.number-1) * 6 * time.Minute).UTC()
			cur := strings.ToUpper(p.ref.amount.Currency)
			if cur == "" {
				cur = currency
			}
			key, err := payment.IdempotencyKey(tenantID, p.ref.purpose, p.ref.refID.String(), p.number, "")
			if err != nil {
				return err
			}
			var captured, fee int64
			var capturedAt, finishedAt *time.Time
			var method []byte
			if p.status != stFailed {
				captured = p.ref.amount.Minor
				f, _ := p.ref.amount.Percent(150) // bKash merchant fee ≈ 1.5 %
				fee = f.Minor
				c := at.Add(2 * time.Minute)
				capturedAt = &c
				method = jsonOrNil(payment.PaymentMethod{Type: "bkash", Last4: p.ref.last4})
			}
			if p.status == stFailed || p.status == stRefunded {
				f := at.Add(3 * time.Minute)
				finishedAt = &f
			}
			var feePtr, netPtr *int64
			if captured > 0 {
				n := captured - fee
				feePtr, netPtr = &fee, &n
			}
			tag, err := tx.Exec(ctx, `INSERT INTO payments.attempts (id, tenant_id, number, purpose, ref_type, ref_id, provider, mode,
				provider_ref, provider_payment_id, provider_charge_id, status, amount_minor, currency, captured_minor, refunded_minor,
				fee_minor, net_minor, next_action, payment_method, description, return_url, idempotency_key, request_hash,
				provider_idem_key, failure_code, failure_message, expires_at, captured_at, finished_at, last_synced_at, created_by,
				created_at, updated_at)
				VALUES ($1,$2,$3,$29,$4,$5,$6,$7,$8,$8,$9,$10,$11,$12,$13,$14,$15,$16,'{"type":"none"}',$17,$18,$19,
				        $20,'seed',$21,$22,$23,$24,$25,$26,$27,'seed',$28,$28)
				ON CONFLICT (id) DO NOTHING`,
				id, tenantID, p.number, p.ref.refType, p.ref.refID, provider, mode, "simpay_seed_"+strings.ReplaceAll(id.String(), "-", ""),
				nullStr(map[bool]string{true: "simch_seed_" + strings.ReplaceAll(id.String(), "-", "")}[captured > 0]), p.status, p.ref.amount.Minor, cur,
				captured, p.refunded, feePtr, netPtr, method, "Demo payment", ret, "seed:"+id.String(), key,
				nullStr(p.failure), nullStr(map[bool]string{true: "the TEST wallet had insufficient balance"}[p.failure != ""]),
				at.Add(30*time.Minute), capturedAt, finishedAt, at.Add(5*time.Minute), at, p.ref.purpose)
			if err != nil {
				return fmt.Errorf("payments seed: attempt %d: %w", i+1, err)
			}
			if tag.RowsAffected() == 0 || p.refunded == 0 {
				continue
			}
			rAt := at.Add(26 * time.Hour)
			if err := insertRefund(ctx, tx, tenantID, Refund{ID: seedID(tenantID, kind+"-refund", i+1), AttemptID: id, Seq: 1,
				ProviderRefundID: "simref_seed_" + strings.ReplaceAll(id.String(), "-", ""), Amount: money.New(p.refunded, cur), Status: "succeeded", Origin: "owletly",
				Reason: "item out of stock (demo)", RequestedBy: "seed", CreatedAt: rAt, UpdatedAt: rAt, CompletedAt: &rAt}); err != nil {
				return fmt.Errorf("payments seed: refund %d: %w", i+1, err)
			}
		}
		return nil
	})
}
