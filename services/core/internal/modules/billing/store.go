package billing

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// store is billing's SQL. Every statement filters on tenant_id explicitly, so it is correct both inside a
// tenant transaction (RLS) and inside the few platform transactions billing opens (suspension, reactivation,
// plan label and module enablement changes, which must commit together with platform.tenants).
type store struct{}

const subCols = `id, tenant_id, plan_code, coalesce(pending_plan_code,''), rail, collection, status, currency, amount_minor,
	"interval", current_period_start, current_period_end, trial_end, cancel_at_period_end, cancelled_at,
	coalesce(provider_customer_id,''), coalesce(provider_subscription_id,''), coalesce(checkout_ref,''),
	coalesce(checkout_plan_code,''), past_due_since, grace_until, suspended_at, suspended_by_billing, version,
	created_at, updated_at, coalesce(contingency,''), array_to_string(opted_out, ','), pilot_until,
	coalesce(checkout_session_id,''), coalesce(checkout_url,''), checkout_expires_at, coalesce(checkout_amount_minor,0),
	coalesce(provider_invoice_footer,'')`

func scanSub(row pgx.Row) (Subscription, error) {
	var s Subscription
	err := row.Scan(&s.ID, &s.TenantID, &s.PlanCode, &s.PendingPlanCode, &s.Rail, &s.Collection, &s.Status, &s.Currency,
		&s.AmountMinor, &s.Interval, &s.CurrentPeriodStart, &s.CurrentPeriodEnd, &s.TrialEnd, &s.CancelAtPeriodEnd,
		&s.CancelledAt, &s.ProviderCustomerID, &s.ProviderSubscriptionID, &s.CheckoutRef, &s.CheckoutPlanCode,
		&s.PastDueSince, &s.GraceUntil, &s.SuspendedAt, &s.SuspendedByBilling, &s.Version, &s.CreatedAt, &s.UpdatedAt, &s.Contingency,
		&s.OptedOut, &s.PilotUntil, &s.CheckoutSessionID, &s.CheckoutURL, &s.CheckoutExpiresAt, &s.CheckoutAmountMinor,
		&s.ProviderInvoiceFooter)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subscription{}, apperr.NotFound("subscription", nil)
	}
	return s, err
}

// nullInt is n when set, else NULL.
func nullInt(n int64, set bool) any {
	if !set {
		return nil
	}
	return n
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// subscription loads the tenant's subscription (404 when it has none). lock takes FOR UPDATE.
func (store) subscription(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, lock bool) (Subscription, error) {
	q := `SELECT ` + subCols + ` FROM billing.subscriptions WHERE tenant_id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanSub(tx.QueryRow(ctx, q, tenantID))
}

// insertSubscription inserts a new subscription (409 when the tenant already has one).
func (store) insertSubscription(ctx context.Context, tx pgx.Tx, s Subscription) error {
	_, err := tx.Exec(ctx, `INSERT INTO billing.subscriptions (id, tenant_id, plan_code, pending_plan_code, rail, collection,
		status, currency, amount_minor, "interval", current_period_start, current_period_end, trial_end, cancel_at_period_end,
		cancelled_at, provider_customer_id, provider_subscription_id, checkout_ref, checkout_plan_code, past_due_since,
		grace_until, suspended_at, suspended_by_billing, version, created_at, updated_at, contingency, opted_out, pilot_until,
		provider_invoice_footer)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,1,$24,$24,$25,
		coalesce(string_to_array(nullif($26,''), ','), '{}'), $27, $28)`,
		s.ID, s.TenantID, s.PlanCode, nullStr(s.PendingPlanCode), s.Rail, s.Collection, s.Status, s.Currency, s.AmountMinor,
		s.Interval, s.CurrentPeriodStart, s.CurrentPeriodEnd, s.TrialEnd, s.CancelAtPeriodEnd, s.CancelledAt,
		nullStr(s.ProviderCustomerID), nullStr(s.ProviderSubscriptionID), nullStr(s.CheckoutRef), nullStr(s.CheckoutPlanCode),
		s.PastDueSince, s.GraceUntil, s.SuspendedAt, s.SuspendedByBilling, s.CreatedAt, nullStr(s.Contingency), s.OptedOut, s.PilotUntil,
		nullStr(s.ProviderInvoiceFooter))
	return err
}

// updateSubscription writes every mutable field with optimistic concurrency on version (409 when another
// writer changed the row since it was read; callers hold FOR UPDATE, so this only fires on programming errors).
func (store) updateSubscription(ctx context.Context, tx pgx.Tx, s Subscription, now time.Time) (Subscription, error) {
	tag, err := tx.Exec(ctx, `UPDATE billing.subscriptions SET plan_code=$3, pending_plan_code=$4, rail=$5, collection=$6,
		status=$7, currency=$8, amount_minor=$9, "interval"=$10, current_period_start=$11, current_period_end=$12, trial_end=$13,
		cancel_at_period_end=$14, cancelled_at=$15, provider_customer_id=$16, provider_subscription_id=$17, checkout_ref=$18,
		checkout_plan_code=$19, past_due_since=$20, grace_until=$21, suspended_at=$22, suspended_by_billing=$23,
		version = version + 1, updated_at=$25, contingency=$26, opted_out=coalesce(string_to_array(nullif($27,''), ','), '{}'),
		pilot_until=$28, checkout_session_id=$29, checkout_url=$30, checkout_expires_at=$31, checkout_amount_minor=$32,
		provider_invoice_footer=$33
		WHERE tenant_id=$1 AND id=$2 AND version=$24`,
		s.TenantID, s.ID, s.PlanCode, nullStr(s.PendingPlanCode), s.Rail, s.Collection, s.Status, s.Currency, s.AmountMinor,
		s.Interval, s.CurrentPeriodStart, s.CurrentPeriodEnd, s.TrialEnd, s.CancelAtPeriodEnd, s.CancelledAt,
		nullStr(s.ProviderCustomerID), nullStr(s.ProviderSubscriptionID), nullStr(s.CheckoutRef), nullStr(s.CheckoutPlanCode),
		s.PastDueSince, s.GraceUntil, s.SuspendedAt, s.SuspendedByBilling, s.Version, now, nullStr(s.Contingency), s.OptedOut,
		s.PilotUntil, nullStr(s.CheckoutSessionID), nullStr(s.CheckoutURL), s.CheckoutExpiresAt, nullInt(s.CheckoutAmountMinor, s.CheckoutSessionID != ""),
		nullStr(s.ProviderInvoiceFooter))
	if err != nil {
		return Subscription{}, err
	}
	if tag.RowsAffected() == 0 {
		return Subscription{}, apperr.Conflict("subscription_changed", "the subscription changed concurrently; retry")
	}
	s.Version++
	s.UpdatedAt = now
	return s, nil
}

// --- invoices --------------------------------------------------------------------------------------------------

const invCols = `id, tenant_id, subscription_id, number, rail, kind, plan_code, period_start, period_end, lines, amount_minor,
	currency, status, issued_at, due_at, paid_at, voided_at, coalesce(void_reason,''), legal_issuer, provider,
	coalesce(provider_invoice_id,''), coalesce(payment_attempt_id,''), payment_attempts, coalesce(provider_pay_url,''),
	provider_pay_expires, coalesce(payment_ref,''), created_at, updated_at,
	coalesce(net_minor, amount_minor), tax_minor, tax_status, tax, vds_withheld_minor, vds_status, coalesce(vds_certificate,''),
	vds_certificate_date, action_required_at, coalesce(action_url,'')`

func scanInvoice(row pgx.Row) (Invoice, error) {
	var i Invoice
	var lines, issuer, tax []byte
	err := row.Scan(&i.ID, &i.TenantID, &i.SubscriptionID, &i.Number, &i.Rail, &i.Kind, &i.PlanCode, &i.PeriodStart,
		&i.PeriodEnd, &lines, &i.AmountMinor, &i.Currency, &i.Status, &i.IssuedAt, &i.DueAt, &i.PaidAt, &i.VoidedAt,
		&i.VoidReason, &issuer, &i.Provider, &i.ProviderInvoiceID, &i.PaymentAttemptID, &i.PaymentAttempts,
		&i.ProviderPayURL, &i.ProviderPayExpires, &i.PaymentRef, &i.CreatedAt, &i.UpdatedAt,
		&i.NetMinor, &i.TaxMinor, &i.TaxStatus, &tax, &i.VDSWithheldMinor, &i.VDSStatus, &i.VDSCertificate, &i.VDSCertificateDate,
		&i.ActionRequiredAt, &i.ActionURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return Invoice{}, apperr.NotFound("invoice", nil)
	}
	if err != nil {
		return Invoice{}, err
	}
	if err := json.Unmarshal(lines, &i.Lines); err != nil {
		return Invoice{}, err
	}
	if i.Lines == nil {
		i.Lines = []InvoiceLine{}
	}
	if err := json.Unmarshal(tax, &i.Tax); err != nil {
		return Invoice{}, err
	}
	if i.Tax.Status == "" {
		i.Tax.Status = i.TaxStatus
	}
	i.AmountDueMinor = i.AmountMinor - i.VDSWithheldMinor
	return i, json.Unmarshal(issuer, &i.LegalIssuer)
}

func scanInvoices(rows pgx.Rows) ([]Invoice, error) {
	defer rows.Close()
	out := []Invoice{}
	for rows.Next() {
		inv, err := scanInvoice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

// nextNumber takes the next gapless number of (prefix, year) inside tx (rolled back with it).
func (store) nextNumber(ctx context.Context, tx pgx.Tx, prefix string, year int) (string, error) {
	var seq int64
	err := tx.QueryRow(ctx, `INSERT INTO billing.invoice_sequences (prefix, year, last_value) VALUES ($1, $2, 1)
		ON CONFLICT (prefix, year) DO UPDATE SET last_value = billing.invoice_sequences.last_value + 1
		RETURNING last_value`, prefix, year).Scan(&seq)
	if err != nil {
		return "", err
	}
	return invoiceNumber(prefix, year, seq), nil
}

func (store) insertInvoice(ctx context.Context, tx pgx.Tx, i Invoice) error {
	lines, err := json.Marshal(i.Lines)
	if err != nil {
		return err
	}
	issuer, err := json.Marshal(issuerRecord(i.LegalIssuer)) // the full snapshot, legal entity included (never served)
	if err != nil {
		return err
	}
	tax, err := json.Marshal(i.Tax)
	if err != nil {
		return err
	}
	status := orStr(i.TaxStatus, TaxLegacy)
	var net any
	if status != TaxLegacy {
		net = i.NetMinor
	}
	var regime, country, code, customer any
	var rate, inclusive any
	if status != TaxLegacy {
		regime, country, customer = nullStr(i.Tax.Regime), nullStr(i.Tax.Country), nullStr(i.Tax.Buyer.Country)
		code, rate, inclusive = nullStr(i.Tax.Code), i.Tax.RateBps, i.Tax.Inclusive
	}
	_, err = tx.Exec(ctx, `INSERT INTO billing.invoices (id, tenant_id, subscription_id, number, rail, kind, plan_code,
		period_start, period_end, lines, amount_minor, currency, status, issued_at, due_at, paid_at, voided_at, void_reason,
		legal_issuer, provider, provider_invoice_id, payment_attempt_id, payment_attempts, provider_pay_url,
		provider_pay_expires, payment_ref, created_at, updated_at,
		net_minor, tax_minor, tax_status, tax_regime, tax_country, customer_country, tax_code, tax_rate_bps, tax_inclusive, tax,
		vds_withheld_minor, vds_status)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$27,
		$28,$29,$30,$31,$32,$33,$34,$35,$36,$37,$38,$39)`,
		i.ID, i.TenantID, i.SubscriptionID, i.Number, i.Rail, i.Kind, i.PlanCode, i.PeriodStart, i.PeriodEnd, lines,
		i.AmountMinor, i.Currency, i.Status, i.IssuedAt, i.DueAt, i.PaidAt, i.VoidedAt, nullStr(i.VoidReason), issuer,
		i.Provider, nullStr(i.ProviderInvoiceID), nullStr(i.PaymentAttemptID), i.PaymentAttempts, nullStr(i.ProviderPayURL),
		i.ProviderPayExpires, nullStr(i.PaymentRef), i.CreatedAt,
		net, i.TaxMinor, status, regime, country, customer, code, rate, inclusive, tax,
		i.VDSWithheldMinor, orStr(i.VDSStatus, VDSNone))
	return err
}

func (store) invoice(ctx context.Context, tx pgx.Tx, tenantID, id uuid.UUID, lock bool) (Invoice, error) {
	q := `SELECT ` + invCols + ` FROM billing.invoices WHERE tenant_id = $1 AND id = $2`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanInvoice(tx.QueryRow(ctx, q, tenantID, id))
}

func (store) invoiceByProviderID(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, provider, providerID string) (Invoice, error) {
	return scanInvoice(tx.QueryRow(ctx, `SELECT `+invCols+` FROM billing.invoices
		WHERE tenant_id = $1 AND provider = $2 AND provider_invoice_id = $3 FOR UPDATE`, tenantID, provider, providerID))
}

// openInvoices lists the tenant's open invoices, oldest due first (kind "" = any).
func (store) openInvoices(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, kind string) ([]Invoice, error) {
	rows, err := tx.Query(ctx, `SELECT `+invCols+` FROM billing.invoices
		WHERE tenant_id = $1 AND status = 'open' AND ($2 = '' OR kind = $2) ORDER BY due_at, issued_at, id`, tenantID, kind)
	if err != nil {
		return nil, err
	}
	return scanInvoices(rows)
}

// listInvoices pages invoices newest first (keyset on issued_at, id).
func (store) listInvoices(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, hasCursor bool, at time.Time, id uuid.UUID, limit int) ([]Invoice, error) {
	rows, err := tx.Query(ctx, `SELECT `+invCols+` FROM billing.invoices WHERE tenant_id = $1
		AND (NOT $2 OR (issued_at, id) < ($3, $4)) ORDER BY issued_at DESC, id DESC LIMIT $5`, tenantID, hasCursor, at, id, limit)
	if err != nil {
		return nil, err
	}
	return scanInvoices(rows)
}

// updateInvoice writes the mutable invoice fields. A paid or voided invoice no longer waits for the customer: its
// action fields are cleared whatever the caller left in them.
func (store) updateInvoice(ctx context.Context, tx pgx.Tx, i Invoice, now time.Time) error {
	if i.Status != InvoiceOpen {
		i.ActionRequiredAt, i.ActionURL = nil, ""
	}
	_, err := tx.Exec(ctx, `UPDATE billing.invoices SET status=$3, paid_at=$4, voided_at=$5, void_reason=$6,
		payment_attempt_id=$7, payment_attempts=$8, provider_pay_url=$9, provider_pay_expires=$10, payment_ref=$11,
		provider_invoice_id=$12, updated_at=$13, vds_status=$14, vds_certificate=$15, vds_certificate_date=$16,
		provider=coalesce(nullif($17, ''), provider), action_required_at=$18, action_url=$19
		WHERE tenant_id=$1 AND id=$2`,
		i.TenantID, i.ID, i.Status, i.PaidAt, i.VoidedAt, nullStr(i.VoidReason), nullStr(i.PaymentAttemptID),
		i.PaymentAttempts, nullStr(i.ProviderPayURL), i.ProviderPayExpires, nullStr(i.PaymentRef),
		nullStr(i.ProviderInvoiceID), now, orStr(i.VDSStatus, VDSNone), nullStr(i.VDSCertificate), i.VDSCertificateDate, i.Provider,
		i.ActionRequiredAt, nullStr(i.ActionURL))
	return err
}

// --- dunning events and notifications ---------------------------------------------------------------------------

// recordDunning inserts a dunning event once per dedupe key; it reports whether it was new.
func (store) recordDunning(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, e DunningEvent, dedupe string) (bool, error) {
	details, err := json.Marshal(orEmpty(e.Details))
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO billing.dunning_events (id, tenant_id, subscription_id, invoice_id, kind, step,
		dedupe_key, details, occurred_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT (tenant_id, dedupe_key) DO NOTHING`,
		ids.New(), tenantID, e.SubscriptionID, e.InvoiceID, e.Kind, e.Step, dedupe, details, e.OccurredAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// sentReminders returns the reminder days already recorded for an invoice.
func (store) sentReminders(ctx context.Context, tx pgx.Tx, tenantID, invoiceID uuid.UUID) (map[int]bool, error) {
	rows, err := tx.Query(ctx, `SELECT step FROM billing.dunning_events WHERE tenant_id=$1 AND invoice_id=$2 AND kind='reminder'`,
		tenantID, invoiceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]bool{}
	for rows.Next() {
		var d int
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out[d] = true
	}
	return out, rows.Err()
}

func (store) dunningEvents(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, limit int) ([]DunningEvent, error) {
	rows, err := tx.Query(ctx, `SELECT id, subscription_id, invoice_id, kind, step, details, occurred_at
		FROM billing.dunning_events WHERE tenant_id=$1 ORDER BY occurred_at DESC, id DESC LIMIT $2`, tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DunningEvent{}
	for rows.Next() {
		var e DunningEvent
		var details []byte
		if err := rows.Scan(&e.ID, &e.SubscriptionID, &e.InvoiceID, &e.Kind, &e.Step, &details, &e.OccurredAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(details, &e.Details); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// insertNotification stores a notification once per dedupe key ("" = always).
func (store) insertNotification(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, n Notification) (bool, error) {
	if n.Recipients == nil {
		n.Recipients = []uuid.UUID{}
	}
	tag, err := tx.Exec(ctx, `INSERT INTO billing.notifications (id, tenant_id, kind, severity, title, body, invoice_id,
		recipients, dedupe_key, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT DO NOTHING`,
		n.ID, tenantID, n.Kind, n.Severity, n.Title, n.Body, n.InvoiceID, n.Recipients, nullStr(n.dedupe), n.CreatedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (store) notifications(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, includeDismissed bool, limit int) ([]Notification, error) {
	rows, err := tx.Query(ctx, `SELECT id, kind, severity, title, body, invoice_id, recipients, created_at, dismissed_at
		FROM billing.notifications WHERE tenant_id=$1 AND ($2 OR dismissed_at IS NULL)
		ORDER BY created_at DESC, id DESC LIMIT $3`, tenantID, includeDismissed, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Notification{}
	for rows.Next() {
		var n Notification
		if err := rows.Scan(&n.ID, &n.Kind, &n.Severity, &n.Title, &n.Body, &n.InvoiceID, &n.Recipients, &n.CreatedAt, &n.DismissedAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (store) dismissNotification(ctx context.Context, tx pgx.Tx, tenantID, id uuid.UUID, now time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE billing.notifications SET dismissed_at = coalesce(dismissed_at, $3)
		WHERE tenant_id=$1 AND id=$2`, tenantID, id, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("notification", id)
	}
	return nil
}

// dismissKind dismisses the tenant's open notifications of kind (BUG-0989: an outdated trial_ending notice leaves
// with the transition that made it wrong).
func (store) dismissKind(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, kind string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE billing.notifications SET dismissed_at=$3
		WHERE tenant_id=$1 AND kind=$2 AND dismissed_at IS NULL`, tenantID, kind, now)
	return err
}

// --- webhook dedupe ----------------------------------------------------------------------------------------------

// webhookSeen reports whether a provider event was already processed.
func (store) webhookSeen(ctx context.Context, tx pgx.Tx, provider, eventID string) (bool, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM billing.webhook_events WHERE provider=$1 AND event_id=$2`, provider, eventID).Scan(&n)
	return n > 0, err
}

// recordWebhook stores a processed provider event once (false when it was already stored).
func (store) recordWebhook(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, provider, eventID, typ, outcome string, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO billing.webhook_events (id, tenant_id, provider, event_id, type, outcome, received_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (provider, event_id) DO NOTHING`,
		ids.New(), tenantID, provider, eventID, typ, outcome, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
