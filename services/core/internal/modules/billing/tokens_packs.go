package billing

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Token packs (ADR-0027 §7): prepaid action tokens bought through Owletly's own billing rails — bKash or Nagad in
// Bangladesh (Nagad only for Owletly's own billing, D-1123), a card (Stripe) elsewhere — as an invoice of kind `tokens`
// issued by the rail's legal issuer ("Lumetrix · Owletly team"), tax-inclusive (tax is charged when tokens are bought;
// spending them is not a taxable event). The pack's bucket starts when the invoice is paid: its value is the net amount
// paid (deferred revenue until the tokens are spent or expire). Packs need no plan. Owner only.

// PackCheckoutInput is POST /v1/billing/tokens/packs/{code}/checkout.
type PackCheckoutInput struct {
	// Provider is the payer's choice: bkash | nagad in Bangladesh, stripe (card) elsewhere ("" = the rail's default).
	Provider   string           `json:"provider"`
	TaxProfile *TaxProfileInput `json:"tax_profile,omitempty"`
}

// PackCheckoutResult answers a pack checkout: the invoice and where to pay it.
type PackCheckoutResult struct {
	Pack       PackView   `json:"pack"`
	Invoice    Invoice    `json:"invoice"`
	NextAction NextAction `json:"next_action"`
}

// checkoutPack issues (or reuses) the pack's invoice and opens its payment.
func (s *service) checkoutPack(ctx context.Context, tenantID uuid.UUID, code string, in PackCheckoutInput) (PackCheckoutResult, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return PackCheckoutResult{}, err
	}
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return PackCheckoutResult{}, err
	}
	if err := cfg.pricingErr(); err != nil {
		return PackCheckoutResult{}, err
	}
	pack, ok := cfg.Pricing.pack(code)
	if !ok {
		return PackCheckoutResult{}, apperr.NotFound("token pack", code)
	}
	if err := s.packSaleErr(ctx, cfg, tenantID); err != nil {
		return PackCheckoutResult{}, err
	}
	if in.TaxProfile != nil && !in.TaxProfile.empty() {
		if _, err := s.putTaxProfile(ctx, tenantID, *in.TaxProfile); err != nil {
			return PackCheckoutResult{}, err
		}
	}
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return PackCheckoutResult{}, err
	}
	price, ok := pack.Prices[sub.Currency]
	if !ok || price <= 0 {
		return PackCheckoutResult{}, apperr.Unprocessable("currency_not_offered", "token packs are not sold in "+sub.Currency).
			WithMeta("currency", sub.Currency).WithMeta("offered", cfg.Pricing.currencyList())
	}
	view := PackView{Code: pack.Code, Tokens: pack.Tokens, PriceMinor: price, Per1000: fracMinor(price, 1000, pack.Tokens, sub.Currency),
		ExpiryDays: cfg.Pricing.Buckets.PackExpiryDays}
	var inv Invoice
	found := false
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		open, err := s.st.openInvoices(ctx, tx, tenantID, KindTokens)
		for _, o := range open { // the same pack at the same price: reuse its open invoice (one per pack)
			if len(o.Lines) == 1 && o.Lines[0].Code == pack.Code && o.Lines[0].AmountMinor == price && o.Lines[0].Tokens == pack.Tokens {
				inv, found = o, true
				break
			}
		}
		return err
	}); err != nil {
		return PackCheckoutResult{}, err
	}
	if !found {
		now := s.now()
		line := InvoiceLine{Code: pack.Code, ListAmountMinor: price, Quantity: 1, UnitAmountMinor: price, AmountMinor: price, Tokens: pack.Tokens,
			Description: fmt.Sprintf("Owletly action tokens: %s (prepaid for Owletly's own services; not transferable, no cash value; valid %d days)",
				groupThousands(pack.Tokens), max(view.ExpiryDays, 1))}
		err = s.transition(ctx, tenantID, cfg, func(t *txn) error {
			var err error
			inv, err = t.issueLines(sub, KindTokens, "tokens", []InvoiceLine{line}, now, now, now.AddDate(0, 0, cfg.PaymentTermsDays), nil)
			if err != nil {
				return err
			}
			return t.audit("billing.tokens.pack_ordered", "billing.invoice", inv.ID.String(), nil,
				map[string]any{"pack": pack.Code, "tokens": pack.Tokens, "number": inv.Number, "amount_minor": inv.AmountMinor, "currency": inv.Currency})
		})
		if err != nil {
			return PackCheckoutResult{}, err
		}
	}
	pay, err := s.payInvoice(ctx, tenantID, inv.ID, in.Provider)
	if err != nil {
		return PackCheckoutResult{}, err
	}
	return PackCheckoutResult{Pack: view, Invoice: pay.Invoice, NextAction: pay.NextAction}, nil
}

// packSaleErr refuses to sell a token pack (checkout, or paying an open pack invoice) while the workspace's tokens are not
// metered (tokens.mode off or the kill switch: a pack's expiry would run on tokens that cannot be used), and, when
// billing takes real money, while the v2 prices are a proposal the founders have not approved (review 2026-12-11:
// nothing is charged at proposal prices; sandbox money exercises the flow).
func (s *service) packSaleErr(ctx context.Context, cfg Settings, tenantID uuid.UUID) error {
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil {
		return err
	}
	if op.mode == contracts.TokenModeOff {
		return apperr.Unprocessable("tokens_not_metered", "action tokens are not in use for this workspace yet: token packs go on sale when they are").
			WithMeta("reason", op.reason)
	}
	if cfg.Pricing.Status != CatalogApproved && s.liveMoney(ctx, cfg) {
		return apperr.Unprocessable("pricing_not_approved", "token packs go on sale once the founders approve their prices").
			WithMeta("pricing_status", cfg.Pricing.Status)
	}
	return nil
}

// grantPack starts a paid pack's bucket inside applyInvoicePaid's transition (once per invoice): its tokens, valid
// pack_expiry_days from the payment, valued at the invoice's net amount, in the settlement account that took the money.
func (t *txn) grantPack(inv Invoice) error {
	var tokens int64
	packCode := ""
	for _, l := range inv.Lines {
		tokens += l.Tokens
		if packCode == "" {
			packCode = l.Code
		}
	}
	if tokens <= 0 {
		return fmt.Errorf("billing: token invoice %s carries no tokens", inv.Number)
	}
	net := inv.NetMinor
	if net <= 0 {
		net = inv.AmountMinor - inv.TaxMinor
	}
	account := accountOf(inv)
	op := tokenOp{cfg: tokenConfig{Tokens: t.cfg.Tokens, Pricing: t.cfg.Pricing}, actor: actorString(t.ctx), now: t.now}
	invID := inv.ID
	b := Bucket{ID: ids.New(), TenantID: t.tid, Source: SourcePack, Pack: packCode, TokensGranted: tokens, ValueMinor: max(net, 0),
		Currency: inv.Currency, Holder: contracts.HolderOfAccount(account), Account: account, ExpiresAt: packExpiry(t.cfg.Pricing, t.now),
		InvoiceID: &invID, Reason: "pack " + packCode + " (" + inv.Number + ")"}
	if b.Holder == "" {
		b.Account = ""
	}
	ok, err := t.s.grantBucket(t.ctx, t.tx, op, b)
	if err != nil || !ok {
		return err
	}
	id := inv.ID
	if err := t.notify("tokens_added", SeverityInfo, "Action tokens added",
		fmt.Sprintf("%s action tokens were added to your workspace (invoice %s). They are valid until %s.", groupThousands(tokens), inv.Number,
			b.ExpiresAt.Format("2 January 2006")), &id, "tokens_added:"+inv.ID.String()); err != nil {
		return err
	}
	return t.audit("billing.tokens.pack_paid", "billing.token_bucket", b.ID.String(), nil,
		map[string]any{"pack": packCode, "tokens": tokens, "invoice": inv.Number, "value_minor": b.ValueMinor, "currency": b.Currency, "account": account})
}

// refundPack applies a pack invoice's credit note to its bucket (inside the refund's transition), following the amount
// refunded (review 2026-12-11): the refund's net amount buys back the tokens it paid for at the pack's price
// (floor(net × tokens granted / value), at most what is left) and reverses that much deferred revenue; a refund beyond
// the tokens' unspent value (tokens already spent, a pack already expired or emptied) reverses revenue already
// recognised (a refund row of action revenue_reversal, no tokens). Tokens already spent stay spent. Several partial
// refunds each take their share; the bucket closes (refunded) when no token is left.
func (t *txn) refundPack(inv Invoice, cn CreditNote) error {
	if err := t.s.st.lockTokens(t.ctx, t.tx, t.tid); err != nil {
		return err
	}
	b, err := t.s.st.bucketByInvoice(t.ctx, t.tx, t.tid, inv.ID, true)
	if apperr.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	net := max(cn.NetMinor, 0)
	if net == 0 {
		return nil
	}
	before := b
	var removed, deferred int64
	if b.State == BucketOpen && b.TokensLeft > 0 && b.ValueMinor > 0 && b.TokensGranted > 0 {
		removed = min(b.TokensLeft, heldValue(net, b.TokensGranted, b.ValueMinor))
		deferred = min(net, b.ValueLeftMinor)
		if removed == b.TokensLeft {
			deferred = b.ValueLeftMinor
		}
		b.TokensLeft -= removed
		b.ValueLeftMinor -= deferred
		now := t.now
		if b.TokensLeft == 0 {
			b.ValueLeftMinor, b.State, b.ClosedAt = 0, BucketRefunded, &now
		}
		if err := t.s.st.updateBucket(t.ctx, t.tx, b, now); err != nil {
			return err
		}
	}
	id, actor := b.ID, actorString(t.ctx)
	if removed > 0 || deferred > 0 {
		if _, err := t.s.st.insertLedger(t.ctx, t.tx, LedgerEntry{ID: ids.New(), TenantID: t.tid, At: t.now, Kind: LedgerRefund, ActionID: cn.ID.String(),
			BucketID: &id, Tokens: -removed, ValueMinor: -deferred, Currency: b.Currency, Source: b.Source, Actor: actor,
			Reason: "refund " + cn.Number}); err != nil {
			return err
		}
	}
	var reversed int64
	if excess := net - deferred; excess > 0 {
		recognised, err := t.s.st.recognisedValue(t.ctx, t.tx, t.tid, b.ID)
		if err != nil {
			return err
		}
		if reversed = min(excess, recognised); reversed > 0 {
			if _, err := t.s.st.insertLedger(t.ctx, t.tx, LedgerEntry{ID: ids.New(), TenantID: t.tid, At: t.now, Kind: LedgerRefund,
				Action: actionRevenueReversal, ActionID: cn.ID.String(), BucketID: &id, Tokens: 0, ValueMinor: -reversed, Currency: b.Currency,
				Source: b.Source, Actor: actor, Reason: "refund " + cn.Number + " of revenue already recognised"}); err != nil {
				return err
			}
		}
	}
	return t.audit("billing.tokens.pack_refunded", "billing.token_bucket", b.ID.String(),
		map[string]any{"tokens_left": before.TokensLeft, "value_left_minor": before.ValueLeftMinor},
		map[string]any{"tokens_left": b.TokensLeft, "value_left_minor": b.ValueLeftMinor, "tokens_removed": removed, "deferred_reversed_minor": deferred,
			"revenue_reversed_minor": reversed, "refund_net_minor": net, "credit_note": cn.Number})
}

// resyncTiers re-derives the workspace's tiers after a subscription payment (only while tokens are metered).
func (s *service) resyncTiers(ctx context.Context, tenantID uuid.UUID) {
	op, err := s.tokenOpFor(ctx, tenantID)
	if err != nil || op.mode == contracts.TokenModeOff {
		return
	}
	if _, err := s.syncTiers(ctx, tenantID, false); err != nil {
		s.d.Log.Warn("billing: token tiers after a payment", "tenant_id", tenantID, "err", err)
	}
}

// portNotifier resolves notify's port (optional).
func portNotifier(s *service) (contracts.Notifier, error) {
	return ports.Get[contracts.Notifier](s.d.Ports)
}

// packExpiry is a pack's validity from a payment time.
func packExpiry(cfg PricingSettings, paidAt time.Time) time.Time {
	days := cfg.Buckets.PackExpiryDays
	if days <= 0 {
		days = 365
	}
	return paidAt.AddDate(0, 0, days)
}
