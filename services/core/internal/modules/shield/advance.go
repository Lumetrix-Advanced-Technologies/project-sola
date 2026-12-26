package shield

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/wallet"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Advance-fee collection (fraud-scoring.md §10–11). Since 2026-12-02 new advance fees are collected through the
// payments integration (rail payments, advance_payments.go, ADR-0021 step 4). The wallet-kind path below is
// DEPRECATED: it only finishes attempts created before the move (rail wallet) — no new attempt uses it.
//
//	startAdvance (verification.go)  → advance_payments row "initiated", jobs request/remind/expire
//	runAdvanceRequest  (job)        → rail payments: requestViaPayments; rail wallet (legacy): wallet CreatePayment,
//	                                  signed link, message → awaiting_payment
//	public pay page / wallet hooks  → rail payments: startViaPayments / payments events; rail wallet: server-side
//	                                  Execute/Verify (never trust a redirect) → applyWalletPayment
//	runAdvanceExpire   (job)        → last pull-to-verify, then advance_fee_expired_action
//	runDispatchSLA     (job)        → shield.dispatch_sla.breached when an advance-paid order is not dispatched

// --- events ----------------------------------------------------------------------------------

// Event payloads. rail / provider / payment_attempt_id are additive (2026-12-02): rail "payments" means the money
// is posted and recorded from payments.payment.* (books and sales ignore the shield event's amount for it); rail
// "wallet" (or absent, before 2026-12-02) is the deprecated wallet kind, posted from the shield event.
type advanceRequestedEvent struct {
	AdvanceFeeID   uuid.UUID  `json:"advance_fee_id"`
	OrderID        uuid.UUID  `json:"order_id"`
	Attempt        int        `json:"attempt"`
	AmountMinor    int64      `json:"amount_minor"`
	Currency       string     `json:"currency"`
	Mode           string     `json:"mode"`
	ExpiresAt      time.Time  `json:"expires_at"`
	LinkJTI        *uuid.UUID `json:"link_jti"`
	WalletProvider string     `json:"wallet_provider"` // = provider (kept for consumers of the wallet era)
	Rail           string     `json:"rail"`
	Provider       string     `json:"provider"`
}

type advancePaidEvent struct {
	AdvanceFeeID     uuid.UUID  `json:"advance_fee_id"`
	OrderID          uuid.UUID  `json:"order_id"`
	AmountMinor      int64      `json:"amount_minor"`
	Currency         string     `json:"currency"`
	WalletProvider   string     `json:"wallet_provider"`
	TrxID            string     `json:"trx_id"`
	PaidAt           time.Time  `json:"paid_at"`
	Unallocated      bool       `json:"unallocated"` // late / duplicate payment: customer advance to refund or reinstate
	Rail             string     `json:"rail"`
	Provider         string     `json:"provider"`
	PaymentAttemptID *uuid.UUID `json:"payment_attempt_id,omitempty"`
}

// advanceAllocatedEvent is shield.advance_fee.allocated: a held advance reinstated, now applied to the order. The
// money was announced by shield.advance_fee.paid (unallocated) and, on rail payments, payments.payment.captured.
type advanceAllocatedEvent struct {
	AdvanceFeeID     uuid.UUID  `json:"advance_fee_id"`
	OrderID          uuid.UUID  `json:"order_id"`
	AmountMinor      int64      `json:"amount_minor"` // what the advance still holds (net of refunds), now the order's
	Currency         string     `json:"currency"`
	WalletProvider   string     `json:"wallet_provider"`
	TrxID            string     `json:"trx_id"`
	Rail             string     `json:"rail"`
	Provider         string     `json:"provider"`
	PaymentAttemptID *uuid.UUID `json:"payment_attempt_id,omitempty"` // rail payments only
	AllocatedAt      time.Time  `json:"allocated_at"`
	Reason           string     `json:"reason"`
}

type advanceExpiredEvent struct {
	AdvanceFeeID uuid.UUID `json:"advance_fee_id"`
	OrderID      uuid.UUID `json:"order_id"`
	Action       string    `json:"action"` // manual_review | cancel
}

type advanceRefundedEvent struct {
	AdvanceFeeID       uuid.UUID  `json:"advance_fee_id"`
	OrderID            uuid.UUID  `json:"order_id"`
	AmountMinor        int64      `json:"amount_minor"` // this refund
	Currency           string     `json:"currency"`
	WalletProvider     string     `json:"wallet_provider"`
	TrxID              string     `json:"trx_id"`
	RefundRef          string     `json:"refund_ref"`
	Rail               string     `json:"rail"`
	Provider           string     `json:"provider"`
	PaymentAttemptID   *uuid.UUID `json:"payment_attempt_id,omitempty"`
	RefundedTotalMinor int64      `json:"refunded_total_minor,omitempty"` // everything refunded of the advance so far
	// RecordedOutside: the merchant refunded it outside Owletly and recorded it (record-refund): no payments or wallet
	// refund exists, so books does not book it (the merchant records it in Books). Additive 2026-12-18 (BUG-1021).
	RecordedOutside bool `json:"recorded_outside,omitempty"`
}

type slaBreachedEvent struct {
	OrderID  uuid.UUID `json:"order_id"`
	PaidAt   time.Time `json:"paid_at"`
	SLAHours int       `json:"sla_hours"`
}

// --- shield's own payment-page token (used when owletly checkout is not installed) -----------------

const advanceTokenPrefix = "sa1."

type advanceToken struct {
	TenantID  uuid.UUID `json:"t"`
	AdvanceID uuid.UUID `json:"a"`
	Exp       int64     `json:"e"`
}

func (s *service) signAdvanceToken(tok advanceToken) string {
	b, _ := json.Marshal(tok)
	payload := base64.RawURLEncoding.EncodeToString(b)
	return advanceTokenPrefix + payload + "." + ikit.SignHex(s.d.Config.LinkSecret, []byte("shield-advance:"+payload))
}

// verifyAdvanceSig checks an advance token's signature with the current OWLETLY_LINK_SECRET, then each
// OWLETLY_LINK_SECRET_PREVIOUS: the pay and return links of an advance outlive a rotation while the old secret is
// listed (BUG-1001). Tokens are always signed with the current secret.
func verifyAdvanceSig(secrets []string, payload, sig string) bool {
	for _, secret := range secrets {
		if secret != "" && ikit.VerifyHex(secret, []byte("shield-advance:"+payload), sig) {
			return true
		}
	}
	return false
}

func (s *service) parseAdvanceToken(raw string) (advanceToken, error) {
	var tok advanceToken
	rest, ok := strings.CutPrefix(raw, advanceTokenPrefix)
	if !ok {
		return tok, apperr.NotFound("payment link", nil)
	}
	payload, sig, ok := strings.Cut(rest, ".")
	if !ok || !verifyAdvanceSig(s.d.Config.LinkSecrets(), payload, sig) {
		return tok, apperr.NotFound("payment link", nil)
	}
	b, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || json.Unmarshal(b, &tok) != nil || tok.TenantID == uuid.Nil || tok.AdvanceID == uuid.Nil {
		return tok, apperr.NotFound("payment link", nil)
	}
	if s.now().Unix() > tok.Exp {
		return tok, &apperr.Error{Kind: apperr.KindNotFound, Code: "link_expired", Message: "this payment link has expired"}
	}
	return tok, nil
}

// linkJTI extracts the jti of a checkout link token (D-056 compact token: base64url(payload).sig).
func linkJTI(token string) *uuid.UUID {
	payload, _, ok := strings.Cut(token, ".")
	if !ok {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil
	}
	var p struct {
		JTI string `json:"jti"`
	}
	if json.Unmarshal(b, &p) != nil {
		return nil
	}
	id, err := uuid.Parse(p.JTI)
	if err != nil {
		return nil
	}
	return &id
}

func (s *service) hookURL(cfg Settings, path string) string {
	return strings.TrimRight(cfg.WebhookBaseURL, "/") + path
}

// --- request ---------------------------------------------------------------------------------

// runAdvanceRequest creates the wallet payment, the customer link and sends it (job shield.advance_request).
func (s *service) runAdvanceRequest(ctx context.Context, j jobs.Job) error {
	var p advanceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.AdvanceID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad advance job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	var adv AdvancePayment
	var v Verification
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if adv, err = s.st.advance(ctx, tx, p.AdvanceID, false); err != nil {
			return err
		}
		v, err = s.st.verification(ctx, tx, adv.OrderID, false)
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if adv.Status != PayInitiated || (v.State != StAdvancePending && v.State != StAwaitingPayment) {
		return nil // paid, superseded, expired or overridden meanwhile
	}
	o, err := s.orderOf(ctx, tenantID, adv.OrderID)
	if err != nil {
		return err
	}
	if o.Status != contracts.StatusAdvanceRequired {
		return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			lv, err := s.st.verification(ctx, tx, adv.OrderID, true)
			if err != nil || (lv.State != StAdvancePending && lv.State != StAwaitingPayment) {
				return err
			}
			return s.settleMoved(ctx, tx, tenantID, &lv)
		})
	}
	// a payment recorded since the advance was created (sales does not tell shield): never send a link for more than
	// is still due; the attempt that replaces it sends its own (BUG-1011)
	if _, changed, err := s.recapAdvance(ctx, tenantID, cfg, adv); err != nil || changed {
		return err
	}
	if adv.Rail != RailWallet {
		return s.requestViaPayments(ctx, tenantID, cfg, adv, o, j.IsLastAttempt())
	}
	// DEPRECATED wallet kind (attempts created before 2026-12-02):
	// 1. wallet payment for the default wallet (idempotent per attempt); a provider outage
	//    does not block the link: the payment page creates the payment when the customer opens it.
	if adv.ProviderPaymentID == nil {
		if wp, werr := s.createWalletPayment(ctx, tenantID, cfg, adv, o, adv.Provider); werr == nil {
			adv.ProviderPaymentID, adv.PaymentURL = &wp.ID, strPtrOrNil(wp.RedirectURL)
		} else {
			s.d.Log.Warn("shield: wallet payment creation failed; the payment page will retry", "order", adv.OrderID, "err", werr)
		}
	}
	// 2. link + state + event in one transaction (the checkout link exists iff we commit)
	first := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, adv.ID, true)
		if err != nil {
			return err
		}
		lv, err := s.st.verification(ctx, tx, adv.OrderID, true)
		if err != nil {
			return err
		}
		if cur.Status != PayInitiated || (lv.State != StAdvancePending && lv.State != StAwaitingPayment) {
			return nil
		}
		if cur.ProviderPaymentID == nil && adv.ProviderPaymentID != nil {
			cur.ProviderPaymentID, cur.PaymentURL = adv.ProviderPaymentID, adv.PaymentURL
			if err := s.st.routePut(ctx, tx, "wallet", cur.Provider, *cur.ProviderPaymentID, tenantID); err != nil {
				return err
			}
			if err := s.st.insertWalletPayment(ctx, tx, tenantID, cur, cur.Provider, *cur.ProviderPaymentID, s.now()); err != nil {
				return err
			}
		}
		if cur.LinkURL == nil {
			url, jti := s.issueLink(ctx, tx, tenantID, cfg, o, cur)
			cur.LinkURL, cur.LinkJTI = &url, jti
		}
		if err := s.st.updateAdvance(ctx, tx, &cur, s.now()); err != nil {
			return err
		}
		if lv.State == StAdvancePending {
			first = true
			lv.State = StAwaitingPayment
			if err := s.st.updateVerification(ctx, tx, &lv, s.now()); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, tenantID, EvAdvanceRequested, cur.OrderID.String(), advanceRequestedEvent{AdvanceFeeID: cur.ID,
				OrderID: cur.OrderID, Attempt: cur.Attempt, AmountMinor: cur.AmountMinor, Currency: cur.Currency, Mode: cur.Mode,
				ExpiresAt: cur.ExpiresAt, LinkJTI: cur.LinkJTI, WalletProvider: cur.Provider, Rail: RailWallet, Provider: cur.Provider}); err != nil {
				return err
			}
		}
		adv = cur
		return nil
	})
	if err != nil {
		return err
	}
	_ = first
	// 3. tell the customer (after commit; the idempotency key makes retries safe)
	if adv.NotifiedAt == nil && adv.LinkURL != nil && cfg.SendAdvanceLink {
		if sent := s.sendAdvanceMessage(ctx, tenantID, cfg, o, adv, false); sent {
			now := s.now()
			_ = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `UPDATE shield.advance_payments SET notified_at=$2 WHERE id=$1 AND notified_at IS NULL`, adv.ID, now)
				return err
			})
		}
	}
	return nil
}

func strPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// issueLink returns the customer-facing payment link: owletly checkout's advance-fee page when
// checkout provides contracts.Links, else shield's own signed payment page.
func (s *service) issueLink(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot, adv AdvancePayment) (string, *uuid.UUID) {
	ttl := adv.ExpiresAt.Sub(s.now())
	if ttl < time.Minute {
		ttl = time.Minute
	}
	if l, ok := s.links(); ok {
		amt := money.New(adv.AmountMinor, adv.Currency)
		oid := o.ID
		url, token, err := l.IssueOrderLink(db.WithTx(ctx, tx), tenantID, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee,
			OrderID: &oid, ContactID: o.ContactID, Channel: o.Channel, ConversationID: o.Source.ConversationID, Amount: &amt, TTL: ttl})
		if err == nil && url != "" {
			return url, linkJTI(token)
		}
		s.d.Log.Warn("shield: checkout link not issued; using shield's payment page", "order", o.ID, "err", err)
	}
	tok := s.signAdvanceToken(advanceToken{TenantID: tenantID, AdvanceID: adv.ID, Exp: adv.ExpiresAt.Unix()})
	return s.hookURL(cfg, "/public/v1/shield/advance/"+tok), nil
}

// createWalletPayment creates (idempotently) the wallet payment of an advance attempt.
func (s *service) createWalletPayment(ctx context.Context, tenantID uuid.UUID, cfg Settings, adv AdvancePayment, o contracts.OrderSnapshot, provider string) (wallet.Payment, error) {
	prov, err := s.d.Integr.Wallet(provider, cfg.Credentials.Provider(provider))
	if err != nil {
		return wallet.Payment{}, err
	}
	payer, _ := contracts.NormalizePhone(o.Customer.Phone)
	ref := o.Number
	if ref == "" {
		ref = o.ID.String()
	}
	return prov.CreatePayment(ctx, wallet.PaymentRequest{IdempotencyKey: fmt.Sprintf("%s:advance:%d:%s", adv.OrderID, adv.Attempt, provider),
		MerchantRef: fmt.Sprintf("%s-ADV%d", ref, adv.Attempt), AmountMinor: adv.AmountMinor, Currency: adv.Currency, PayerPhone: payer,
		CallbackURL: s.hookURL(cfg, "/hooks/shield/"+provider+"/callback"), Intent: "sale"})
}

// sendAdvanceMessage messages the payment link through closer (contracts.Messenger, lazy).
func (s *service) sendAdvanceMessage(ctx context.Context, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot, adv AdvancePayment, reminder bool) bool {
	m, ok := s.messenger()
	if !ok || o.ContactID == nil || adv.LinkURL == nil {
		return false
	}
	amount := taka(adv.AmountMinor, adv.Currency)
	text := cfg.AdvanceMessage
	if text == "" {
		text = "To confirm your cash-on-delivery order {order}, please pay a small advance of {amount}. It is deducted from the amount due on delivery. " +
			"ক্যাশ অন ডেলিভারি অর্ডার {order} নিশ্চিত করতে {amount} অগ্রিম পরিশোধ করুন — এটি ডেলিভারির সময় মোট বিল থেকে বাদ যাবে।"
		if reminder {
			text = "Reminder: your order {order} is waiting for the {amount} advance. অনুস্মারক: অর্ডার {order} এর জন্য {amount} অগ্রিম বাকি আছে।"
		}
	}
	text = strings.NewReplacer("{amount}", amount, "{order}", o.Number, "{link}", *adv.LinkURL).Replace(text)
	key := "shield:advance:" + adv.ID.String()
	if reminder {
		key += ":reminder"
	}
	_, err := m.SendToContact(ctx, tenantID, *o.ContactID, o.Channel, contracts.Message{Text: text, Link: *adv.LinkURL,
		Purpose: contracts.PurposeTransactional, IdempotencyKey: key, Template: "shield_advance_fee",
		TemplateParams: map[string]string{"amount": amount, "order": o.Number, "link": *adv.LinkURL}})
	if err != nil {
		s.d.Log.Warn("shield: advance-fee message not sent", "order", o.ID, "err", err)
		return false
	}
	return true
}

// runAdvanceRemind sends one reminder while the advance is unpaid (job shield.advance_remind).
func (s *service) runAdvanceRemind(ctx context.Context, j jobs.Job) error {
	var p advanceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.OrderID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad remind job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	var adv AdvancePayment
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		v, err := s.st.verification(ctx, tx, p.OrderID, false)
		if err != nil {
			return err
		}
		if v.State != StAwaitingPayment {
			return apperr.NotFound("open advance", nil)
		}
		adv, err = s.st.latestAdvance(ctx, tx, p.OrderID)
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if adv.Status != PayInitiated || adv.RemindedAt != nil || !cfg.SendAdvanceLink || !s.now().Before(adv.ExpiresAt) {
		return nil // paid, reminded, turned off — or the link already expired (a late job must not chase the customer)
	}
	o, err := s.orderOf(ctx, tenantID, p.OrderID)
	if err != nil || o.Status != contracts.StatusAdvanceRequired {
		return err
	}
	// never remind the customer of an amount the order no longer owes: the attempt that replaces it sends its own link
	// (BUG-1011)
	if _, changed, err := s.recapAdvance(ctx, tenantID, cfg, adv); err != nil || changed {
		return err
	}
	if s.sendAdvanceMessage(ctx, tenantID, cfg, o, adv, true) {
		inc(s.met.advance, "reminded")
		return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE shield.advance_payments SET reminded_at=$2 WHERE id=$1`, adv.ID, s.now())
			return err
		})
	}
	return nil
}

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

// --- wallet results --------------------------------------------------------------------------

// walletOutcome is the result of applying a wallet payment state.
type walletOutcome struct {
	OrderID   uuid.UUID `json:"order_id"`
	Status    string    `json:"status"` // paid | unallocated | failed | pending | ignored
	ReturnURL string    `json:"-"`
}

// confirmWalletPayment pulls the authoritative payment state from the wallet (executing an
// authorised bKash payment when execute is true) and applies it. Callbacks and IPNs are hints only (D-057).
func (s *service) confirmWalletPayment(ctx context.Context, tenantID uuid.UUID, provider, paymentID string, execute bool) (walletOutcome, error) {
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return walletOutcome{}, err
	}
	prov, err := s.d.Integr.Wallet(provider, cfg.Credentials.Provider(provider))
	if err != nil {
		return walletOutcome{}, err
	}
	wp, err := prov.Verify(ctx, paymentID)
	if err != nil {
		return walletOutcome{}, err
	}
	if wp.Status == wallet.StatusInitiated && execute {
		if wp, err = prov.ExecutePayment(ctx, paymentID); err != nil {
			return walletOutcome{}, err
		}
	}
	return s.applyWalletPayment(ctx, tenantID, cfg, provider, wp)
}

// applyWalletPayment records a verified wallet payment state (idempotent, commutative).
func (s *service) applyWalletPayment(ctx context.Context, tenantID uuid.UUID, cfg Settings, provider string, wp wallet.Payment) (walletOutcome, error) {
	var out walletOutcome
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		adv, err := s.st.advanceByProviderID(ctx, tx, provider, wp.ID)
		orphan := false
		if apperr.IsNotFound(err) {
			// a payment of a wallet the customer switched away from (shield.wallet_payments)
			adv, err = s.st.advanceByWalletPayment(ctx, tx, provider, wp.ID)
			orphan = err == nil
		}
		if err != nil {
			return err
		}
		out = walletOutcome{OrderID: adv.OrderID, Status: "ignored"}
		if adv.ReturnURL != nil && allowedReturnURL(*adv.ReturnURL, cfg, adv) { // re-checked: never an open redirect
			out.ReturnURL = *adv.ReturnURL
		} else if adv.LinkURL != nil {
			out.ReturnURL = *adv.LinkURL
		}
		now := s.now()
		switch wp.Status {
		case wallet.StatusInitiated:
			out.Status = "pending"
			return nil
		case wallet.StatusCompleted, wallet.StatusRefunded:
			if orphan {
				if adv.Status == PayPaid || adv.Status == PayRefunded {
					// the attempt already holds another payment: this one is a second, unallocated advance
					n, err := s.st.maxAdvanceAttempt(ctx, tx, adv.OrderID)
					if err != nil {
						return err
					}
					pid := wp.ID
					dup := AdvancePayment{ID: ids.New(), VerificationID: adv.VerificationID, OrderID: adv.OrderID, Attempt: n + 1,
						Provider: provider, AmountMinor: adv.AmountMinor, Currency: adv.Currency, Mode: adv.Mode, ProviderPaymentID: &pid,
						LinkURL: adv.LinkURL, Status: PayInitiated, ExpiresAt: now, CreatedAt: now}
					if err := s.st.insertAdvance(ctx, tx, tenantID, dup); err != nil {
						return err
					}
					adv = dup
				} else {
					// nothing was paid on the attempt yet: this payment is the attempt's payment
					pid := wp.ID
					adv.Provider, adv.ProviderPaymentID, adv.PaymentURL = provider, &pid, nil
				}
			}
		default: // failed / cancelled / expired at the wallet: the customer may try again
			if orphan {
				out.Status = "failed" // not the attempt's current payment: nothing to record on it
				return nil
			}
			if adv.Status == PayInitiated {
				code := wp.FailureCode
				if code == "" {
					code = wp.Status
				}
				adv.FailureCode = &code
				// keep the attempt open (another wallet / retry); only record why this payment failed
				if err := s.st.updateAdvance(ctx, tx, &adv, now); err != nil {
					return err
				}
				inc(s.met.advance, "payment_failed")
			}
			out.Status = "failed"
			return nil
		}
		if adv.Status == PayPaid || adv.Status == PayRefunded {
			out.Status = "paid"
			if adv.Unallocated {
				out.Status = "unallocated"
			}
			return nil // duplicate callback
		}
		v, err := s.st.verificationByID(ctx, tx, adv.VerificationID, true)
		if err != nil {
			return err
		}
		paidAt := now
		if wp.CompletedAt != nil {
			paidAt = wp.CompletedAt.UTC()
		}
		amt := wp.AmountMinor
		trx := wp.TrxID
		adv.Status, adv.PaidAt, adv.PaidAmountMinor, adv.FailureCode = PayPaid, &paidAt, &amt, nil
		if trx != "" {
			adv.TrxID = &trx
		}
		mismatch := !strings.EqualFold(orDefault(wp.Currency, adv.Currency), adv.Currency) || wp.AmountMinor < adv.AmountMinor
		open := adv.Status == PayPaid && (v.State == StAdvancePending || v.State == StAwaitingPayment) && v.Decision == contracts.DecisionAdvanceFee
		if existing, err := s.st.paidAdvance(ctx, tx, adv.OrderID); err != nil {
			return err
		} else if existing != nil {
			open = false // the order already has an allocated advance (paid twice)
		}
		latest, err := s.st.latestAdvance(ctx, tx, adv.OrderID)
		if err != nil {
			return err
		}
		if latest.ID != adv.ID {
			open = false // an older attempt paid after a newer one was created
		}
		adv.Unallocated = mismatch || !open
		if err := s.st.updateAdvance(ctx, tx, &adv, now); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvAdvancePaid, adv.OrderID.String(), advancePaidEvent{AdvanceFeeID: adv.ID,
			OrderID: adv.OrderID, AmountMinor: amt, Currency: adv.Currency, WalletProvider: provider, TrxID: trx, PaidAt: paidAt,
			Unallocated: adv.Unallocated, Rail: RailWallet, Provider: provider}); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.paid", Resource: "shield.advance_payment",
			ResourceID: adv.ID.String(), After: map[string]any{"amount_minor": amt, "provider": provider, "trx_id": trx,
				"unallocated": adv.Unallocated}, At: now}); err != nil {
			return err
		}
		if adv.Unallocated {
			out.Status = "unallocated"
			inc(s.met.advance, "unallocated")
			why := fmt.Sprintf("advance of %s received (%s %s) but not applied to the order", taka(amt, adv.Currency), provider, trx)
			if mismatch {
				why = fmt.Sprintf("advance payment %s does not match the requested %s", taka(amt, orDefault(wp.Currency, adv.Currency)), taka(adv.AmountMinor, adv.Currency))
			}
			why += ": reinstate the order (override) or refund it"
			return s.publish(ctx, tx, tenantID, EvReviewRequested, adv.OrderID.String(), reviewEvent{VerificationID: v.ID, OrderID: v.OrderID, Reason: why})
		}
		out.Status = "paid"
		inc(s.met.advance, "paid")
		v.State, v.AdvancePaidAt = StPaid, &paidAt
		if err := s.st.updateVerification(ctx, tx, &v, now); err != nil {
			return err
		}
		tid := tenantID
		if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobDispatchSLA, TenantID: &tid,
			RunAt: paidAt.Add(time.Duration(cfg.DispatchSLAHours) * time.Hour), Payload: jobs.MustJSON(advanceJob{OrderID: adv.OrderID, AdvanceID: adv.ID}),
			UniqueKey: "shield:sla:" + adv.OrderID.String()}); err != nil {
			return err
		}
		return s.approve(ctx, tx, tenantID, &v, fmt.Sprintf("shield: advance fee %s paid (%s %s)", taka(amt, adv.Currency), provider, trx))
	})
	return out, err
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

// --- expiry ----------------------------------------------------------------------------------

// runAdvanceExpire applies advance_fee_expired_action when the TTL elapsed unpaid (job shield.advance_expire).
func (s *service) runAdvanceExpire(ctx context.Context, j jobs.Job) error {
	var p advanceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.OrderID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad expire job payload: %v", err))
	}
	_, err := s.expireAdvance(ctx, *j.TenantID, p.OrderID, s.now(), j.IsLastAttempt())
	return err
}

// expireAdvance applies advance_fee_expired_action to an order's unpaid advance whose deadline has passed at `at`
// (now for the job; the dev/test as_of of the ops action shield.expire_advances). last = no retry follows (an
// unreachable provider no longer delays the expiry). It reports whether the advance expired.
func (s *service) expireAdvance(ctx context.Context, tenantID, orderID uuid.UUID, at time.Time, last bool) (bool, error) {
	p := advanceJob{OrderID: orderID}
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return false, err
	}
	var adv AdvancePayment
	var v Verification
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if v, err = s.st.verification(ctx, tx, p.OrderID, false); err != nil {
			return err
		}
		adv, err = s.st.latestAdvance(ctx, tx, p.OrderID)
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if v.State != StAdvancePending && v.State != StAwaitingPayment {
		return false, nil
	}
	if v.AdvanceDueAt != nil && at.Before(*v.AdvanceDueAt) {
		return false, nil // a newer attempt extended the deadline (its own job handles it)
	}
	// last look at the payments attempts: a capture wins; open attempts are cancelled
	if adv.Status == PayInitiated && adv.Rail != RailWallet {
		if paid, err := s.expirePaymentsAttempts(ctx, tenantID, adv, last); err != nil || paid {
			return false, err
		}
	}
	// DEPRECATED wallet kind: last pull-to-verify — the customer may have paid without the callback reaching us,
	// on the current wallet or on one they switched away from (shield.wallet_payments)
	if adv.Status == PayInitiated && adv.Rail == RailWallet {
		pulls := []walletPaymentRef{}
		if adv.ProviderPaymentID != nil {
			pulls = append(pulls, walletPaymentRef{Provider: adv.Provider, PaymentID: *adv.ProviderPaymentID})
		}
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			more, err := s.st.walletPaymentsOf(ctx, tx, adv)
			pulls = append(pulls, more...)
			return err
		}); err != nil {
			return false, err
		}
		for _, wp := range pulls {
			if out, err := s.confirmWalletPayment(ctx, tenantID, wp.Provider, wp.PaymentID, false); err == nil && (out.Status == "paid" || out.Status == "unallocated") {
				return false, nil
			} else if err != nil && !last && errors.Is(err, ikit.ErrUnavailable) {
				return false, err // wallet down: retry before expiring
			}
		}
	}
	expired := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		lv, err := s.st.verification(ctx, tx, p.OrderID, true)
		if err != nil {
			return err
		}
		if lv.State != StAdvancePending && lv.State != StAwaitingPayment {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE shield.advance_payments SET status='expired', updated_at=$2 WHERE order_id=$1 AND status='initiated'`,
			p.OrderID, s.now()); err != nil {
			return err
		}
		if adv.Rail != RailWallet && adv.Status == PayInitiated && adv.PaymentAttemptID != nil {
			// a payments attempt the last look could not close (outage): closed by a job so nothing is taken later
			if err := s.enqueueCloseAttempts(ctx, tx, tenantID, adv.ID, adv.OrderID); err != nil {
				return err
			}
		}
		inc(s.met.advance, "expired")
		lv.State = StExpired
		expired = true
		action := cfg.AdvanceFeeExpiredAction
		if err := s.publish(ctx, tx, tenantID, EvAdvanceExpired, p.OrderID.String(), advanceExpiredEvent{AdvanceFeeID: adv.ID,
			OrderID: p.OrderID, Action: action}); err != nil {
			return err
		}
		if action == ActionCancel {
			return s.reject(ctx, tx, tenantID, &lv, "shield: advance fee not paid in time (advance_fee_expired_action = cancel)")
		}
		return s.manualReview(ctx, tx, tenantID, &lv, fmt.Sprintf("advance fee of %s not paid within %d h: approve, request again or cancel",
			taka(adv.AmountMinor, adv.Currency), cfg.AdvanceFeeTTLHours))
	})
	return expired && err == nil, err
}

// expireAdvancesNow is the ops action shield.expire_advances: it applies advance_fee_expired_action to the
// workspace's unpaid advances whose deadline has passed at `at` — now, or the dev/test as_of (refused in
// production) — like the job shield.advance_expire does at each deadline. orderID (optional) restricts it to one
// order. A capture found by the last look wins, as in the job.
func (s *service) expireAdvancesNow(ctx context.Context, tenantID, orderID uuid.UUID, asOf *time.Time) (map[string]any, error) {
	at := s.now()
	if asOf != nil {
		if !s.d.Config.Disposable() { // dev, test, or a disposable copy of the production stack (never the alpha, never live)
			return nil, apperr.BadRequest("as_of_not_allowed", "as_of is for development and tests only")
		}
		at = asOf.UTC()
	}
	var due []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT order_id FROM shield.verifications
			WHERE state IN ('advance_pending','awaiting_payment') AND advance_due_at IS NOT NULL AND advance_due_at <= $1
			  AND ($2::uuid IS NULL OR order_id = $2)
			ORDER BY advance_due_at LIMIT 200`, at, nullUUID(orderID))
		if err != nil {
			return err
		}
		due, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}); err != nil {
		return nil, err
	}
	expired := []uuid.UUID{}
	for _, id := range due {
		ok, err := s.expireAdvance(ctx, tenantID, id, at, false)
		if err != nil {
			return nil, err
		}
		if ok {
			expired = append(expired, id)
		}
	}
	return map[string]any{"as_of": at, "due": len(due), "expired": len(expired), "order_ids": expired}, nil
}

func nullUUID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// --- dispatch SLA ----------------------------------------------------------------------------

// runDispatchSLA alerts when an advance-paid order is still not dispatched (job shield.dispatch_sla).
func (s *service) runDispatchSLA(ctx context.Context, j jobs.Job) error {
	var p advanceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.OrderID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad sla job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	o, err := s.orderOf(ctx, tenantID, p.OrderID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if o.Status != contracts.StatusReadyForDispatch {
		return nil // dispatched (or cancelled) in time
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		paid, err := s.st.paidAdvance(ctx, tx, p.OrderID)
		if err != nil || paid == nil || paid.PaidAt == nil || paid.NetPaid() == 0 {
			return err // nothing (left) to protect: no advance, or it was refunded
		}
		inc(s.met.advance, "sla_breached")
		s.d.Log.Warn("shield: advance-paid order not dispatched within the SLA", "order", p.OrderID, "sla_hours", cfg.DispatchSLAHours)
		return s.publish(ctx, tx, tenantID, EvDispatchSLABreached, p.OrderID.String(), slaBreachedEvent{OrderID: p.OrderID,
			PaidAt: *paid.PaidAt, SLAHours: cfg.DispatchSLAHours})
	})
}

// --- refunds ---------------------------------------------------------------------------------

// RefundInput refunds a paid advance (merchant / ops decision; automatic only when its order is cancelled and
// advance_refund_on_cancel is on).
type RefundInput struct {
	Reason      string `json:"reason" ts:"!"`
	AmountMinor *int64 `json:"amount_minor,omitempty"` // default: everything still held
}

// refundClaimTTL is how long a refund claim blocks another refund of the same advance; after
// it a stuck claim (crash between the wallet call and the write) may be retried with the same
// wallet idempotency key.
const refundClaimTTL = 10 * time.Minute

func (s *service) refundAdvance(ctx context.Context, tenantID, advanceID uuid.UUID, in RefundInput) (AdvancePayment, error) {
	reason := strings.TrimSpace(in.Reason)
	if len([]rune(reason)) < 3 {
		return AdvancePayment{}, apperr.Invalid("invalid refund", apperr.Field("reason", "required", "a reason is required"))
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return AdvancePayment{}, err
	}
	var rail string
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, err := s.st.advance(ctx, tx, advanceID, false)
		rail = a.Rail
		return err
	}); err != nil {
		return AdvancePayment{}, err
	}
	if rail != RailWallet {
		return s.refundViaPayments(ctx, tenantID, cfg, advanceID, reason, in.AmountMinor)
	}
	// DEPRECATED wallet kind (advances paid before 2026-12-02): refunded through the wallet.
	// 1. claim the refund in a locked transaction: one refund in flight per advance, so a double
	//    click (or two operators) never reaches the wallet twice.
	rules := s.rulesFor(ctx, tenantID, cfg)
	var adv AdvancePayment
	var amount int64
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, advanceID, true)
		if err != nil {
			return err
		}
		if (cur.Status != PayPaid && cur.Status != PayRefunded) || cur.PaidAmountMinor == nil || cur.NetPaid() <= 0 {
			return apperr.Conflict("not_refundable", "only paid advances can be refunded")
		}
		now := s.now()
		// money the wallet cannot send back (the rest after a partial refund, Nagad, bKash past its 60-day window) is
		// refunded outside Owletly and recorded, never sent to a wallet that refuses it (BUG-1021)
		if why := refundOutsideReason(cur, rules, now); why != "" {
			return refundOutsideErr(cur, why, rules, now)
		}
		if cur.RefundStartedAt != nil && now.Sub(*cur.RefundStartedAt) < refundClaimTTL {
			return apperr.Conflict("refund_in_progress", "a refund of this advance is already being processed")
		}
		amount = *cur.PaidAmountMinor
		if in.AmountMinor != nil {
			if *in.AmountMinor <= 0 || *in.AmountMinor > amount {
				return apperr.Invalid("invalid refund", apperr.Field("amount_minor", "invalid", "must be between 1 and the paid amount"))
			}
			amount = *in.AmountMinor
		}
		cur.RefundStartedAt = &now
		adv = cur
		return s.st.updateAdvance(ctx, tx, &cur, now)
	}); err != nil {
		return AdvancePayment{}, err
	}
	release := func() {
		rctx := context.WithoutCancel(ctx)
		_ = s.d.DB.InTenantTx(rctx, tenantID, func(tx pgx.Tx) error {
			_, err := tx.Exec(rctx, `UPDATE shield.advance_payments SET refund_started_at=NULL WHERE id=$1 AND status='paid'`, advanceID)
			return err
		})
	}
	// 2. the wallet (stable idempotency key: a retry after a stuck claim asks for the same refund)
	prov, err := s.d.Integr.Wallet(adv.Provider, cfg.Credentials.Provider(adv.Provider))
	if err != nil {
		release()
		return AdvancePayment{}, err
	}
	rf, err := prov.Refund(ctx, wallet.RefundRequest{PaymentID: *adv.ProviderPaymentID, AmountMinor: amount, Reason: reason,
		IdempotencyKey: "shield:refund:" + adv.ID.String()})
	if err != nil {
		if errors.Is(err, wallet.ErrRefundOutcomeUnknown) {
			// the wallet may have made the refund (the answer was lost after the request was sent, wallet maybeSent):
			// the claim is kept and the advance marked, so neither a second click nor the refund job sends it again
			// (BUG-1092, BUG-1108); the owners look in the panel first and record what they find (record-refund)
			s.walletRefundLost(ctx, tenantID, adv, amount, reason, err)
			return AdvancePayment{}, err
		}
		release()
		return AdvancePayment{}, err
	}
	if rf.Status != wallet.StatusCompleted {
		release()
		return AdvancePayment{}, apperr.Unprocessable("refund_failed", "the wallet did not complete the refund")
	}
	// 3. record it (the claim makes this the only writer; the money moved, so a client that
	//    went away must not stop the write)
	ctx = context.WithoutCancel(ctx)
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, advanceID, true)
		if err != nil {
			return err
		}
		if cur.Status == PayRefunded {
			adv = cur
			return nil
		}
		now := s.now()
		ref := rf.ID
		if rf.AmountMinor > 0 {
			amount = rf.AmountMinor
		}
		cur.Status, cur.RefundedAt, cur.RefundRef, cur.RefundedAmountMinor = PayRefunded, &now, &ref, &amount
		if cur.NetPaid() == 0 { // nothing owed back any more: stop the refund clock, as applyRefundTx does (BUG-0503)
			cur.RefundDueAt, cur.RefundDueReason = nil, nil
		}
		if err := s.st.updateAdvance(ctx, tx, &cur, now); err != nil {
			return err
		}
		trx := ""
		if cur.TrxID != nil {
			trx = *cur.TrxID
		}
		if err := s.publish(ctx, tx, tenantID, EvAdvanceRefunded, cur.OrderID.String(), advanceRefundedEvent{AdvanceFeeID: cur.ID,
			OrderID: cur.OrderID, AmountMinor: amount, Currency: cur.Currency, WalletProvider: cur.Provider, TrxID: trx, RefundRef: ref,
			Rail: RailWallet, Provider: cur.Provider}); err != nil {
			return err
		}
		inc(s.met.advance, "refunded")
		adv = cur
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.refunded", Resource: "shield.advance_payment",
			ResourceID: cur.ID.String(), After: map[string]any{"amount_minor": amount, "refund_ref": ref, "reason": reason}, At: now})
	})
	return adv, err
}

// walletRefundOutcomeUnknown is the failure_code of a paid advance on the deprecated wallet rail whose refund the
// wallet may have made while its answer was lost (wallet.ErrRefundOutcomeUnknown). A live wallet's refund call takes
// no idempotency key, so the refund is never sent again by Owletly: the claim (refund_started_at) stays, every
// further refund call answers refund_outside_owletly (RefundOutsideOutcomeUnknown) and the owners look in the
// wallet's merchant panel, then record the refund they find or make there (record-refund). Added 2026-12-22
// (BUG-1092, BUG-1108).
const walletRefundOutcomeUnknown = "refund_outcome_unknown"

// walletRefundLost records that the wallet's answer to the refund of amount was lost: the advance keeps its claim and
// carries walletRefundOutcomeUnknown, and refund_due is published again as a refund handed to the merchant
// (refund_manual_required, refund_mode api), the wording notify uses for a refund to look for before refunding
// (BUG-1002). The money may have moved, so a client that went away must not stop the write.
func (s *service) walletRefundLost(ctx context.Context, tenantID uuid.UUID, adv AdvancePayment, amount int64, reason string, cause error) {
	ctx = context.WithoutCancel(ctx)
	inc(s.met.advance, "refund_outcome_unknown")
	s.d.Log.Warn("shield: wallet refund answer lost; not sent again, look in the merchant panel first", "advance", adv.ID,
		"order", adv.OrderID, "provider", adv.Provider, "amount_minor", amount, "err", cause)
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, adv.ID, true)
		if err != nil {
			return err
		}
		if cur.Status != PayPaid || cur.RefundStartedAt == nil {
			return nil // refunded or recorded meanwhile: nothing to mark
		}
		now := s.now()
		code := walletRefundOutcomeUnknown
		cur.FailureCode = &code
		if err := s.st.updateAdvance(ctx, tx, &cur, now); err != nil {
			return err
		}
		ev := cur
		ev.RefundMode = contracts.PaymentRefundModeAPI // the wallet has a refund call and may have answered it
		if err := s.publishRefundDueAfter(ctx, tx, tenantID, ev, false, failureManualRefund, nil); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.refund_outcome_unknown", Resource: "shield.advance_payment",
			ResourceID: cur.ID.String(), After: map[string]any{"amount_minor": amount, "reason": reason, "provider": cur.Provider,
				"error": cause.Error()}, At: now})
	})
	if err != nil {
		s.d.Log.Error("shield: lost wallet refund answer not recorded; the claim still blocks a second refund for a while", "advance", adv.ID, "err", err)
	}
}

// newAdvanceID is split out for tests.
var newAdvanceID = ids.New
