package shield

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- payment page (public) -------------------------------------------------------------------

// AdvanceView is what the public payment page shows (no PII).
type AdvanceView struct {
	OrderNumber string    `json:"order_number"`
	AmountMinor int64     `json:"amount_minor"`
	Currency    string    `json:"currency"`
	Status      string    `json:"status" ts:"'awaiting_payment' | 'closed' | 'expired' | 'paid'"` // awaiting_payment | paid | expired | closed
	Providers   []string  `json:"providers" ts:"AdvanceProvider[]"`
	Provider    string    `json:"provider" ts:"AdvanceProvider | ''"`
	ExpiresAt   time.Time `json:"expires_at"`
	Merchant    string    `json:"merchant"`
	Message     string    `json:"message"`
	// Added 2026-12-02 (advance fee on payments).
	Rail AdvanceRail `json:"rail" ts:"?"` // payments | wallet (deprecated)
	// NextAction is the open payments attempt the shopper can resume (the provider's hosted page); nil = POST …/pay.
	NextAction    *contracts.PaymentNextAction `json:"next_action,omitempty"`
	AttemptStatus string                       `json:"attempt_status,omitempty"` // the current payments attempt
	FailureCode   string                       `json:"failure_code,omitempty"`   // why the last attempt failed
	Country       string                       `json:"country" ts:"?"`
	// Disclosures are shown before payment, Bangla first (Bangladesh: DCOG 2021, legal research §5 A13).
	Disclosures []Disclosure `json:"disclosures" ts:"?"`
	// ProviderOptions are Providers with their button labels and refund mode (Bangladesh: bKash and Nagad, both
	// first-class; the shopper chooses and the payments attempt records the choice). Added 2026-12-02.
	ProviderOptions []AdvanceProviderOption `json:"provider_options" ts:"?"`
}

// AdvanceProviderOption is one way to pay an advance fee on the public page.
type AdvanceProviderOption struct {
	Name    string `json:"name" ts:"AdvanceProvider"` // bkash | nagad | sslcommerz (Bangladesh card contingency) | stripe
	Label   string `json:"label"`                     // "bKash", "Nagad", "Card (Visa / Mastercard)"
	LabelBN string `json:"label_bn"`                  // "বিকাশ", "নগদ", "কার্ড (ভিসা / মাস্টারকার্ড)"
	// RefundMode is how a refund of this payment is made: api (Owletly sends it) or manual (Nagad: the shop refunds from
	// its Nagad merchant account). "" for the deprecated wallet rail.
	RefundMode contracts.PaymentRefundMode `json:"refund_mode,omitempty"`
	// Note says who the shopper pays when the provider's page carries a gateway's brand (SSLCommerz: the shop,
	// directly; card details are entered only on the gateway's page). Added 2026-12-03 (card contingency).
	Note   string `json:"note,omitempty"`
	NoteBN string `json:"note_bn,omitempty"`
}

func providerOptions(names []string, modes map[string]string) []AdvanceProviderOption {
	out := make([]AdvanceProviderOption, 0, len(names))
	for _, n := range names {
		en, bn := providerButton(n)
		o := AdvanceProviderOption{Name: n, Label: en, LabelBN: bn, RefundMode: modes[n]}
		if note, ok := providerNotes[n]; ok {
			o.Note, o.NoteBN = note[0], note[1]
		}
		out = append(out, o)
	}
	return out
}

// PayStart is the answer to "pay with <provider>": where to send the customer.
type PayStart struct {
	Provider    string `json:"provider" ts:"AdvanceProvider"`
	RedirectURL string `json:"redirect_url"`
	PaymentID   string `json:"payment_id"` // the payments attempt id (rail payments) or the wallet payment id (legacy)
	// Added 2026-12-02: the payments attempt and its next action (rail payments).
	Rail       AdvanceRail                  `json:"rail" ts:"?"`
	AttemptID  *uuid.UUID                   `json:"attempt_id,omitempty"`
	NextAction *contracts.PaymentNextAction `json:"next_action,omitempty"`
}

// resolveAdvanceToken returns (tenant, current advance attempt) for a public token
// (owletly checkout advance-fee link or shield's own token).
func (s *service) resolveAdvanceToken(ctx context.Context, token string) (uuid.UUID, AdvancePayment, error) {
	var tenantID, orderID uuid.UUID
	var advanceID uuid.UUID
	if strings.HasPrefix(token, advanceTokenPrefix) {
		tok, err := s.parseAdvanceToken(token)
		if err != nil {
			return uuid.Nil, AdvancePayment{}, err
		}
		tenantID, advanceID = tok.TenantID, tok.AdvanceID
	} else {
		l, ok := s.links()
		if !ok {
			return uuid.Nil, AdvancePayment{}, apperr.NotFound("payment link", nil)
		}
		info, err := l.ResolveLink(ctx, token)
		if err != nil {
			return uuid.Nil, AdvancePayment{}, err
		}
		if info.Purpose != contracts.LinkAdvanceFee || info.OrderID == nil {
			return uuid.Nil, AdvancePayment{}, apperr.NotFound("payment link", nil)
		}
		tenantID, orderID = info.TenantID, *info.OrderID
	}
	var adv AdvancePayment
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if advanceID != uuid.Nil {
			if adv, err = s.st.advance(ctx, tx, advanceID, false); err != nil {
				return err
			}
			orderID = adv.OrderID
		}
		// always act on the latest attempt of the order (a newer attempt supersedes an old link)
		adv, err = s.st.latestAdvance(ctx, tx, orderID)
		return err
	})
	if err != nil {
		return uuid.Nil, AdvancePayment{}, apperr.NotFound("payment link", nil)
	}
	return tenantID, adv, nil
}

func (s *service) advanceView(ctx context.Context, tenantID uuid.UUID, adv AdvancePayment) (AdvanceView, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return AdvanceView{}, err
	}
	number := ""
	o, oerr := s.orderOf(ctx, tenantID, adv.OrderID)
	if oerr == nil {
		number = o.Number
	}
	st := "awaiting_payment"
	switch {
	case adv.Status == PayPaid || adv.Status == PayRefunded:
		st = "paid"
	case adv.Status == PayExpired || (adv.Status == PayInitiated && !s.now().Before(adv.ExpiresAt)):
		st = "expired"
	case adv.Status == PayCancelled:
		st = "closed"
	}
	// the seller on the shopper's page is the business owner (D-587): the shop's merchant_name, else the workspace's
	// name — also in the seller disclosure (DCOG 2021 3.1.12) — never an anonymous "this shop" while identity knows it
	if strings.TrimSpace(cfg.MerchantName) == "" {
		cfg.MerchantName = s.workspaceName(ctx, tenantID)
	}
	merchant := cfg.MerchantName
	v := AdvanceView{OrderNumber: number, AmountMinor: adv.AmountMinor, Currency: adv.Currency, Status: st,
		Providers: cfg.WalletProvidersOffered, Provider: adv.Provider, ExpiresAt: adv.ExpiresAt, Merchant: merchant,
		Message: "A small advance is needed to confirm this cash-on-delivery order. It is deducted from the amount due on delivery.",
		Rail:    RailWallet, Disclosures: []Disclosure{}, ProviderOptions: providerOptions(cfg.WalletProvidersOffered, nil)}
	if adv.FailureCode != nil && adv.Status == PayInitiated {
		v.FailureCode = *adv.FailureCode
	}
	rules := s.rulesFor(ctx, tenantID, cfg)
	v.Country = rules.Country
	if adv.Rail == RailWallet {
		// the deprecated wallet kind's page carries the same disclosures (the refund statement names the wallet once
		// paid, or the only one offered); shield's own page renders them too (BUG-1136)
		refundVia := v.Provider
		if st != "paid" {
			refundVia = ""
			if len(v.Providers) == 1 {
				refundVia = v.Providers[0]
			}
		}
		if d := disclosuresFor(rules, cfg, money.New(adv.AmountMinor, adv.Currency), refundVia); d != nil {
			v.Disclosures = d
		}
		return v, nil
	}
	v.Rail = RailPayments
	usable, _, err := s.advanceProviders(ctx, tenantID)
	if err != nil {
		usable = nil // the page still renders; paying reports the outage
	}
	v.Providers = usable
	if v.Providers == nil {
		v.Providers = []string{}
	}
	v.ProviderOptions = providerOptions(v.Providers, s.refundModes(ctx, tenantID))
	// the refund statement names the provider the money comes back to (BUG-0589): once paid, the one actually used;
	// before, only when the page offers exactly one — with several the shopper still chooses, and the provider stored
	// at the request may have been switched off since (generic wording, refundTo)
	refundVia := v.Provider
	if st != "paid" {
		// the page never preselects a provider it does not offer
		if !contains(usable, v.Provider) {
			v.Provider = ""
		}
		if v.Provider == "" && len(usable) > 0 {
			v.Provider = usable[0]
		}
		refundVia = ""
		if len(usable) == 1 {
			refundVia = usable[0]
		}
	}
	if d := disclosuresFor(rules, cfg, money.New(adv.AmountMinor, adv.Currency), refundVia); d != nil {
		v.Disclosures = d
	}
	// an advance asking more than the order still owes (paid since the link was sent) is never resumed: paying goes
	// through …/pay, which replaces it and tells the payer the new amount (BUG-1011)
	stale := oerr == nil && o.Status == contracts.StatusAdvanceRequired && advanceWant(rules, o, adv.AmountMinor) < adv.AmountMinor
	if adv.PaymentAttemptID != nil && st == "awaiting_payment" && !stale {
		if pay, ok := s.payments(); ok {
			if a, err := pay.GetAttempt(ctx, tenantID, *adv.PaymentAttemptID); err == nil {
				v.AttemptStatus = a.Status
				// resumable only on the provider the page preselects: an open attempt on a provider switched off since
				// must not hang on another provider's button (BUG-0589)
				if contracts.PaymentStatusOpen(a.Status) && a.NextAction.Type == contracts.PaymentNextRedirect && a.NextAction.URL != "" &&
					a.Provider == v.Provider {
					na := a.NextAction
					v.NextAction = &na
				}
			}
		}
	}
	return v, nil
}

// startPayment creates (or reuses) the wallet payment for the customer's chosen wallet.
func (s *service) startPayment(ctx context.Context, tenantID uuid.UUID, adv AdvancePayment, provider, returnURL string) (PayStart, error) {
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return PayStart{}, err
	}
	if returnURL != "" && !allowedReturnURL(returnURL, cfg, adv) {
		return PayStart{}, apperr.Invalid("invalid return_url", apperr.Field("return_url", "invalid",
			"return_url must be a page of this shop's payment link or of Owletly"))
	}
	// the payer agreed to the shop's published terms, refund and privacy policies on the page first (BUG-0600)
	if err := s.requireAdvanceConsent(ctx, tenantID, cfg, adv); err != nil {
		return PayStart{}, err
	}
	// the order may have been paid since the link was sent (sales does not tell shield): an advance asking more than
	// is still due is replaced first, and the payer is sent to the new advance's link before paying; adv found closed
	// under its lock (a concurrent recap) is answered the same way, never resumed from this stale copy (BUG-1011)
	if adv.Status == PayInitiated && s.now().Before(adv.ExpiresAt) {
		next, changed, err := s.recapAdvance(ctx, tenantID, cfg, adv)
		if err != nil {
			return PayStart{}, err
		}
		if changed {
			return PayStart{}, errAdvanceRecapped(next)
		}
	}
	if adv.Rail != RailWallet {
		return s.startViaPayments(ctx, tenantID, cfg, adv, provider, returnURL)
	}
	// DEPRECATED wallet kind: an attempt created before 2026-12-02 finishes on its own wallet path
	if provider == "" {
		provider = adv.Provider
	}
	if !contains(cfg.WalletProvidersOffered, provider) {
		return PayStart{}, apperr.Invalid("invalid wallet", apperr.Field("provider", "invalid", "choose one of "+strings.Join(cfg.WalletProvidersOffered, ", ")))
	}
	if adv.Status != PayInitiated || !s.now().Before(adv.ExpiresAt) {
		return PayStart{}, apperr.Conflict("payment_closed", "this advance payment is no longer open")
	}
	if adv.Provider == provider && adv.ProviderPaymentID != nil && adv.PaymentURL != nil {
		if returnURL != "" && (adv.ReturnURL == nil || *adv.ReturnURL != returnURL) {
			_ = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `UPDATE shield.advance_payments SET return_url=$2 WHERE id=$1`, adv.ID, returnURL)
				return err
			})
		}
		return PayStart{Provider: provider, RedirectURL: *adv.PaymentURL, PaymentID: *adv.ProviderPaymentID, Rail: RailWallet}, nil
	}
	o, err := s.orderOf(ctx, tenantID, adv.OrderID)
	if err != nil {
		return PayStart{}, err
	}
	if o.Status != contracts.StatusAdvanceRequired {
		return PayStart{}, apperr.Conflict("payment_closed", "this order no longer needs an advance")
	}
	wp, err := s.createWalletPayment(ctx, tenantID, cfg, adv, o, provider)
	if err != nil {
		return PayStart{}, apperr.Unavailable("wallet_unavailable", "the wallet is not reachable right now, please try again")
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, adv.ID, true)
		if err != nil {
			return err
		}
		if cur.Status != PayInitiated {
			return apperr.Conflict("payment_closed", "this advance payment is no longer open")
		}
		// the customer may still complete the payment of the wallet they leave: it stays findable
		// (callbacks, expiry pull) through shield.wallet_payments — the advance only points at the latest
		now := s.now()
		if cur.ProviderPaymentID != nil {
			if err := s.st.insertWalletPayment(ctx, tx, tenantID, cur, cur.Provider, *cur.ProviderPaymentID, now); err != nil {
				return err
			}
		}
		if err := s.st.insertWalletPayment(ctx, tx, tenantID, cur, provider, wp.ID, now); err != nil {
			return err
		}
		cur.Provider, cur.ProviderPaymentID, cur.PaymentURL = provider, &wp.ID, strPtrOrNil(wp.RedirectURL)
		if returnURL != "" {
			cur.ReturnURL = &returnURL
		}
		if err := s.st.routePut(ctx, tx, "wallet", provider, wp.ID, tenantID); err != nil {
			return err
		}
		return s.st.updateAdvance(ctx, tx, &cur, s.now())
	})
	if err != nil {
		return PayStart{}, err
	}
	return PayStart{Provider: provider, RedirectURL: wp.RedirectURL, PaymentID: wp.ID, Rail: RailWallet}, nil
}

// allowedReturnURL reports whether raw may be where the wallet callback sends the customer: an
// absolute http(s) URL on Owletly's public origin (webhook_base_url) or on the origin of the
// advance's payment link (owletly checkout). Anything else would make the callback an open redirect.
func allowedReturnURL(raw string, cfg Settings, adv AdvancePayment) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return false
	}
	origins := []string{cfg.WebhookBaseURL}
	if adv.LinkURL != nil {
		origins = append(origins, *adv.LinkURL)
	}
	for _, o := range origins {
		ou, err := url.Parse(o)
		if err == nil && ou.Host != "" && strings.EqualFold(ou.Scheme, u.Scheme) && strings.EqualFold(ou.Host, u.Host) {
			return true
		}
	}
	return false
}
