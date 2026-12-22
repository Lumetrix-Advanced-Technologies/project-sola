package payments

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Tenant API /v1/payments (the tenant always comes from the credential).

// Routes implements module.Router.
func (m *Module) Routes(r chi.Router) {
	r.Use(refuseCardPaths)
	read, manage, refund := httpx.Require(PermRead), httpx.Require(PermManage), httpx.Require(PermRefund)
	r.With(read).Get("/providers", httpx.H(m.listProviders))
	r.With(manage).Post("/providers/stripe/connect", httpx.H(m.connectStripe))
	r.With(manage).Delete("/providers/stripe/connect", httpx.H(m.disconnectStripe))
	r.With(manage).Post("/providers/stripe/link", httpx.H(m.linkStripe)) // link an existing Stripe account (C-15)
	r.With(read).Get("/providers/stripe/status", httpx.H(m.stripeStatus))
	r.With(manage).Post("/providers/{name}/enable", httpx.H(m.setProvider(true)))
	r.With(manage).Post("/providers/{name}/disable", httpx.H(m.setProvider(false)))
	r.With(read).Get("/settings", httpx.H(m.getSettings))
	r.With(manage).Put("/settings", httpx.H(m.putSettings))
	r.With(read).Get("/attempts", httpx.H(m.listAttempts))
	r.With(manage).Post("/attempts", httpx.H(m.createAttempt))
	r.With(read).Get("/attempts/{id}", httpx.H(m.getAttempt))
	r.With(manage).Post("/attempts/{id}/cancel", httpx.H(m.cancelAttempt))
	r.With(manage).Post("/attempts/{id}/sync", httpx.H(m.syncAttempt))
	r.With(refund).Post("/attempts/{id}/refund", httpx.H(m.refundAttempt))
	r.With(refund).Post("/refunds/{id}/confirm", httpx.H(m.confirmManualRefund))
	r.With(refund).Post("/refunds/{id}/cancel", httpx.H(m.cancelManualRefund))
	r.With(read).Get("/settlements", httpx.H(m.listSettlements))
	r.With(read).Get("/settlements/{id}", httpx.H(m.getSettlement))
	r.With(read).Get("/disputes", httpx.H(m.listDisputes))
	r.With(read).Get("/webhook-events", httpx.H(m.listWebhookEvents))
	r.With(read).Get("/stats", httpx.H(m.stats))
}

func actorOf(ctx context.Context) string { return audit.ActorFrom(ctx).String() }

func (m *Module) listProviders(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.providerViews(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": v, "simulated": m.svc.d.Integr.Simulated()})
}

func (m *Module) setProvider(enable bool) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		tid, err := httpx.TenantID(r.Context())
		if err != nil {
			return err
		}
		if err := m.svc.SetProviderEnabled(r.Context(), tid, chi.URLParam(r, "name"), enable, actorOf(r.Context())); err != nil {
			return err
		}
		v, err := m.svc.providerViews(r.Context(), tid)
		if err != nil {
			return err
		}
		return httpx.OK(w, map[string]any{"data": v, "simulated": m.svc.d.Integr.Simulated()})
	}
}

func (m *Module) connectStripe(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	res, err := m.svc.ConnectStripe(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) disconnectStripe(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	p, err := m.svc.DisconnectStripe(r.Context(), tid, "disconnected by the merchant")
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) stripeStatus(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	p, err := m.svc.RefreshStripe(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) getSettings(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.settingsView(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) putSettings(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var patch map[string]any
	if err := httpx.Decode(r, &patch); err != nil {
		return err
	}
	v, err := m.svc.UpdateSettings(r.Context(), tid, patch, actorOf(r.Context()))
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// --- attempts -------------------------------------------------------------------------------------------------------

type pageCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

func parseTimeParam(r *http.Request, name string) (*time.Time, error) {
	v := strings.TrimSpace(r.URL.Query().Get(name))
	if v == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			t = t.UTC()
			return &t, nil
		}
	}
	return nil, apperr.Invalid("invalid "+name, apperr.Field(name, "invalid", "RFC 3339 timestamp or YYYY-MM-DD"))
}

func (m *Module) listAttempts(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var after pageCursor
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := AttemptFilter{Provider: q.Get("provider"), Purpose: q.Get("purpose"), RefType: q.Get("ref_type")}
	if st := strings.TrimSpace(q.Get("status")); st != "" {
		f.Status = strings.Split(st, ",")
	}
	if f.RefID, err = httpx.QueryUUID(r, "ref_id"); err != nil {
		return err
	}
	if f.From, err = parseTimeParam(r, "from"); err != nil {
		return err
	}
	if f.To, err = parseTimeParam(r, "to"); err != nil {
		return err
	}
	var ac *pageCursor
	if has {
		ac = &after
	}
	var rows []Attempt
	if err := m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		rows, err = listAttempts(r.Context(), tx, f, ac, limit+1)
		return err
	}); err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(a Attempt) any { return pageCursor{At: a.CreatedAt, ID: a.ID} }))
}

// AttemptDetail is one attempt with its refunds, disputes and webhook trail.
type AttemptDetail struct {
	Attempt
	// RefundMode is how this payment is refunded: api, or manual (Nagad: refund in the Nagad merchant panel, then
	// confirm the pending manual refund here with Nagad's reference). Added 2026-12-02.
	RefundMode string         `json:"refund_mode"`
	Refunds    []Refund       `json:"refunds"`
	Disputes   []Dispute      `json:"disputes"`
	Webhooks   []WebhookEvent `json:"webhooks"`
}

func (m *Module) detail(ctx context.Context, tid, id uuid.UUID) (AttemptDetail, error) {
	var d AttemptDetail
	err := m.svc.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		a, err := getAttempt(ctx, tx, id, false)
		if err != nil {
			return err
		}
		d.Attempt = a
		d.RefundMode = contracts.PaymentRefundModeAPI
		if caps, ok := payment.CapabilitiesOf(a.Provider); ok {
			d.RefundMode = refundModeOf(caps)
		}
		if d.Refunds, err = refundsOf(ctx, tx, id); err != nil {
			return err
		}
		if d.Disputes, err = disputesOf(ctx, tx, &id, "", 50); err != nil {
			return err
		}
		d.Webhooks, err = listWebhookEvents(ctx, tx, &id, 50)
		return err
	})
	if d.Refunds == nil {
		d.Refunds = []Refund{}
	}
	if d.Disputes == nil {
		d.Disputes = []Dispute{}
	}
	if d.Webhooks == nil {
		d.Webhooks = []WebhookEvent{}
	}
	return d, err
}

func (m *Module) getAttempt(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	d, err := m.detail(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, d)
}

// createAttempt opens a payment for a sales order from the console ("send a payment link"). The amount is
// computed from the order (total minus what is already paid online); an amount sent by the client is only
// compared with it (mismatch → 422 amount_mismatch), never used. Where the country allows only a small advance for
// goods not ready to ship, an order with a pre-order line or a merchant whose goods are not ready is refused
// (422 prepayment_not_for_pre_order / prepayment_not_for_goods_not_ready, prepay_rule.go).
func (m *Module) createAttempt(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return err
	}
	var in struct {
		Purpose     string        `json:"purpose"`
		RefType     string        `json:"ref_type"`
		RefID       uuid.UUID     `json:"ref_id"`
		Provider    string        `json:"provider"`
		ReturnURL   string        `json:"return_url"`
		CancelURL   string        `json:"cancel_url"`
		Description string        `json:"description"`
		Amount      *money.Amount `json:"amount"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.Purpose == "" {
		in.Purpose = contracts.PaymentPurposeOrderPrepayment
	}
	if in.RefType == "" {
		in.RefType = "sales.order"
	}
	if in.RefType != "sales.order" || in.Purpose != contracts.PaymentPurposeOrderPrepayment {
		return apperr.Invalid("invalid payment request", apperr.Field("ref_type", "unsupported",
			"the console creates order prepayments for sales orders only (other purposes come from their modules)"))
	}
	orders, err := ports.Get[contracts.Orders](m.svc.d.Ports)
	if err != nil {
		return apperr.Unavailable("orders_unavailable", "orders are not available")
	}
	o, err := orders.GetOrder(ctx, tid, in.RefID)
	if err != nil {
		return err
	}
	// the whole price in advance only for goods ready to ship where the country says so (BUG-1085, BUG-1100)
	if err := m.svc.prepaymentAllowed(ctx, tid, o); err != nil {
		return err
	}
	var paid map[string]int64
	if err := m.svc.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		paid, err = paidForRef(ctx, tx, in.RefType, in.RefID)
		return err
	}); err != nil {
		return err
	}
	due := money.New(o.Totals.Total.Minor-paid[strings.ToUpper(o.Currency)], o.Currency)
	if due.Minor <= 0 {
		return apperr.Unprocessable("nothing_due", "this order is already paid online")
	}
	if in.Amount != nil && (in.Amount.Minor != due.Minor || !strings.EqualFold(in.Amount.Currency, due.Currency)) {
		return apperr.From(contracts.ErrAmountMismatch).WithMessage("the order's amount due online is %s", due.Format()).WithMeta("amount_due", due)
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		key = newID().String()
	}
	desc := in.Description
	if desc == "" {
		desc = "Order " + o.Number
	}
	a, err := m.svc.CreatePayment(ctx, tid, contracts.PaymentRequest{Purpose: in.Purpose, RefType: in.RefType, RefID: in.RefID,
		Amount: due, Description: desc, Customer: contracts.PaymentCustomer{Name: o.Customer.Name, Phone: o.Customer.Phone, Email: o.Customer.Email},
		ReturnURL: in.ReturnURL, CancelURL: in.CancelURL, Provider: in.Provider, IdempotencyKey: "api:" + truncate(key, 190)}, actorOf(ctx))
	if err != nil {
		return err
	}
	return httpx.Created(w, a)
}

func (m *Module) cancelAttempt(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	a, err := m.svc.CancelAttempt(r.Context(), tid, id, in.Reason)
	if err != nil {
		return err
	}
	return httpx.OK(w, a)
}

func (m *Module) syncAttempt(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	a, err := m.svc.GetAttempt(r.Context(), tid, id)
	if err != nil {
		return err
	}
	if _, err := m.svc.syncAttempt(r.Context(), tid, a); err != nil {
		return err
	}
	d, err := m.detail(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, d)
}

func (m *Module) refundAttempt(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		Amount *money.Amount `json:"amount"` // nil = everything still refundable
		Reason string        `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	amount := money.Amount{}
	if in.Amount != nil {
		amount = *in.Amount
	} else {
		a, err := m.svc.GetAttempt(ctx, tid, id)
		if err != nil {
			return err
		}
		amount = a.AmountRefundable
		if amount.Minor <= 0 {
			return apperr.From(contracts.ErrPaymentNotRefundable).WithMessage("nothing left to refund on this payment")
		}
	}
	ref, err := m.svc.Refund(ctx, tid, id, amount, in.Reason, actorOf(ctx))
	if err != nil {
		return err
	}
	status := http.StatusCreated
	if ref.Status == "pending" {
		status = http.StatusAccepted
	}
	return httpx.JSON(w, status, ref)
}

// confirmManualRefund answers POST /v1/payments/refunds/{id}/confirm {external_ref, note}: the merchant made the
// pending manual refund in the provider's merchant panel (Nagad).
func (m *Module) confirmManualRefund(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		ExternalRef string `json:"external_ref"`
		Note        string `json:"note"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	ref, err := m.svc.ConfirmManualRefund(ctx, tid, id, in.ExternalRef, in.Note, actorOf(ctx))
	if err != nil {
		return err
	}
	return httpx.OK(w, ref)
}

// cancelManualRefund answers POST /v1/payments/refunds/{id}/cancel {reason}: the pending manual refund will not be made.
func (m *Module) cancelManualRefund(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	ref, err := m.svc.CancelManualRefund(ctx, tid, id, in.Reason, actorOf(ctx))
	if err != nil {
		return err
	}
	return httpx.OK(w, ref)
}

// --- settlements, disputes, webhook events, stats ------------------------------------------------------------------

func (m *Module) listSettlements(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var after pageCursor
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	provider := r.URL.Query().Get("provider")
	var rows []Settlement
	err = m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		q := `SELECT ` + settlementCols + ` FROM payments.settlements WHERE ($1 = '' OR provider = $1)`
		args := []any{provider}
		if has {
			q += ` AND (coalesce(provider_created_at, recorded_at), id) < ($2, $3)`
			args = append(args, after.At, after.ID)
		}
		args = append(args, limit+1)
		q += ` ORDER BY coalesce(provider_created_at, recorded_at) DESC, id DESC LIMIT $` + itoa(len(args))
		rs, err := tx.Query(r.Context(), q, args...)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			s, err := scanSettlement(rs)
			if err != nil {
				return err
			}
			rows = append(rows, s)
		}
		return rs.Err()
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(s Settlement) any {
		at := s.RecordedAt
		if s.ProviderCreatedAt != nil {
			at = *s.ProviderCreatedAt
		}
		return pageCursor{At: at, ID: s.ID}
	}))
}

func (m *Module) getSettlement(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var s Settlement
	err = m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		s, err = scanSettlement(tx.QueryRow(r.Context(), `SELECT `+settlementCols+` FROM payments.settlements WHERE id=$1`, id))
		if err != nil {
			return err
		}
		s.Lines, err = settlementLines(r.Context(), tx, id)
		return err
	})
	if err != nil {
		return err
	}
	if s.Lines == nil {
		s.Lines = []SettlementLine{}
	}
	return httpx.OK(w, s)
}

func (m *Module) listDisputes(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, _, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var rows []Dispute
	err = m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		rows, err = disputesOf(r.Context(), tx, nil, r.URL.Query().Get("status"), limit)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Dispute]{Data: rows})
}

func (m *Module) listWebhookEvents(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, _, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	attempt, err := httpx.QueryUUID(r, "attempt_id")
	if err != nil {
		return err
	}
	var rows []WebhookEvent
	err = m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		rows, err = listWebhookEvents(r.Context(), tx, attempt, limit)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[WebhookEvent]{Data: rows})
}

func (m *Module) stats(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	to := m.svc.now()
	from := to.AddDate(0, 0, -30)
	if f, err := parseTimeParam(r, "from"); err != nil {
		return err
	} else if f != nil {
		from = *f
	}
	if t, err := parseTimeParam(r, "to"); err != nil {
		return err
	} else if t != nil {
		to = *t
	}
	if !from.Before(to) {
		return apperr.Invalid("invalid range", apperr.Field("from", "invalid", "from must be before to"))
	}
	st, err := m.svc.Stats(r.Context(), tid, from, to)
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
}

func itoa(n int) string {
	const digits = "0123456789"
	if n < 10 {
		return digits[n : n+1]
	}
	return itoa(n/10) + digits[n%10:n%10+1]
}
