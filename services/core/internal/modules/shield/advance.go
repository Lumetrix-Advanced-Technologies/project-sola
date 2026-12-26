package shield

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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
// listed (BUG-1001). Tokens are always signed with the current secret. The signature is compared as the lower-case hex
// SignHex writes, not decoded: a token has one spelling (an upper-case or "sha256="-prefixed alias is a 404, BUG-1554).
func verifyAdvanceSig(secrets []string, payload, sig string) bool {
	for _, secret := range secrets {
		if secret != "" && hmac.Equal([]byte(sig), []byte(ikit.SignHex(secret, []byte("shield-advance:"+payload)))) {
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
	b, err := base64.RawURLEncoding.Strict().DecodeString(payload)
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
	err = s.inLockedAdvance(ctx, tenantID, adv.ID, func(tx pgx.Tx, cur AdvancePayment) error {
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
		s.notifyAdvance(ctx, tenantID, cfg, o, adv)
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

// notifyAdvance messages the advance's payment link to the customer and, once sent, marks the advance notified.
func (s *service) notifyAdvance(ctx context.Context, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot, adv AdvancePayment) {
	if sent := s.sendAdvanceMessage(ctx, tenantID, cfg, o, adv, false); sent {
		now := s.now()
		_ = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE shield.advance_payments SET notified_at=$2 WHERE id=$1 AND notified_at IS NULL`, adv.ID, now)
			return err
		})
	}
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
	if err := s.inLockedAdvance(ctx, tenantID, advanceID, func(tx pgx.Tx, cur AdvancePayment) error {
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
	err = s.inLockedAdvance(ctx, tenantID, advanceID, func(tx pgx.Tx, cur AdvancePayment) error {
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
	err := s.inLockedAdvance(ctx, tenantID, adv.ID, func(tx pgx.Tx, cur AdvancePayment) error {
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
