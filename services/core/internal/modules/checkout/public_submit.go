package checkout

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// ---------------------------------------------------------------------------------------------------
// Submit
// ---------------------------------------------------------------------------------------------------

// Submit validates the customer's details, creates (or confirms) the order and issues the status link.
func (s *service) Submit(ctx context.Context, token string, req SubmitRequest, meta reqMeta) (SubmitResult, error) {
	r, err := s.resolve(ctx, token, resolveOpts{Meta: meta, AllowSubmitted: true, UsedAfterExpiry: true})
	if err != nil {
		return SubmitResult{}, err
	}
	l, cfg := r.Link, r.Cfg
	tenantID := l.TenantID
	if !l.Submittable() {
		return SubmitResult{}, apperr.Unprocessable("link_purpose_mismatch", "this link cannot be submitted")
	}
	if err := s.hit(ctx, "submit", l, meta, cfg.SubmitAttemptsPerHour); err != nil {
		return SubmitResult{}, err
	}
	vouchersOn := s.d.Flags.Enabled(ctx, tenantID, FlagVouchers)
	sv := s.savedDetails(ctx, l)
	pmIn := req.PaymentMethod
	var offered *PublicPayment
	if l.Kind == KindOrder {
		pmIn = "" // a draft keeps the payment method staff agreed; a choice sent anyway is not validated (set below)
	} else {
		offered = s.paymentChoices(ctx, tenantID, cfg)
	}
	f, _ := s.form(ctx, tenantID)
	method := req.DeliveryMethod
	if l.Kind == KindOrder && f.International { // a draft keeps the delivery method staff chose, like its payment method
		method = orDefault(sv.DeliveryMethod, contracts.DeliveryShip)
		f.Pickup = method == contracts.DeliveryPickup
	}
	cust, err := normalizeCustomer(customerInput{Name: req.Name, Phone: req.Phone, Address: req.Address, Note: req.Note,
		PaymentMethod: pmIn, VoucherCode: req.VoucherCode, Offered: offered, Form: f, DeliveryMethod: method}, cfg, vouchersOn, sv)
	if err != nil {
		return SubmitResult{}, err // field errors: the customer fixes them and retries; not a recorded rejection
	}
	choice, _ := offered.option(cust.PaymentMethod)
	online := choice.Kind == PayKindOnline && l.Kind == KindCart
	var hold time.Duration
	if online {
		hold = s.holdTTL(ctx, tenantID, cfg)
	}
	// optional outside Bangladesh: a phone-less submission is replayed to whoever holds the link, which then also sees
	// the order on GET (the used link's status block, module doc §12)
	phoneHMAC := s.phoneFingerprint(cust.Phone)

	if l.State(s.now()) == StateSubmitted {
		return s.replay(ctx, l, cfg, phoneHMAC)
	}
	// paying online, the shopper first agrees to the shop's published terms, refund and privacy policies (the unchecked
	// box, BUG-0600): the versions the page showed, which must be the ones published now, are recorded with the order
	var agreed []PolicyVersion
	if online || req.AcceptTerms {
		site, err := s.loadSite(ctx, tenantID)
		if err != nil {
			return SubmitResult{}, err
		}
		switch now := site.consent(); {
		case len(now) == 0: // nothing to agree to
		case !req.AcceptTerms:
			if online {
				return SubmitResult{}, errConsentRequired()
			}
		case sameConsent(req.AcceptedPolicies, now):
			agreed = now
		case online:
			return SubmitResult{}, errPoliciesChanged(now)
		default: // cash on delivery, ticked anyway but naming other versions: the order goes ahead without a consent
		}
	}

	orders, err := s.orders()
	if err != nil {
		return SubmitResult{}, err
	}
	base, draft, problem, err := s.baseLines(ctx, l)
	if err != nil {
		return SubmitResult{}, err
	}
	if draft != nil {
		cust.PaymentMethod = draft.PaymentMethod // what the order is paid with is what the dispute record says
	}
	if problem != nil {
		return s.reject(ctx, l, cust, meta, apperr.Unprocessable(problem.Code, problem.Message))
	}
	picks, err := s.pickedForRequest(ctx, l, cfg, base, req.Lines)
	if err != nil {
		return SubmitResult{}, err
	}
	if cust.VoucherCode != "" && l.Kind != KindCart {
		return SubmitResult{}, apperr.Unprocessable("voucher_not_applicable", "a voucher cannot be added to an existing order")
	}
	if err := s.checkExpectedPrices(ctx, tenantID, picks, draft); err != nil {
		return s.reject(ctx, l, cust, meta, err)
	}
	if online && offered.OnlineBlockedForPreOrder {
		// the whole price online for goods not ready to ship: not where the country caps the advance (BUG-1012); refused
		// before anything is held or created
		if pre, err := s.hasPreOrder(ctx, tenantID, picks); err != nil {
			return SubmitResult{}, err
		} else if pre {
			return s.reject(ctx, l, cust, meta, errPrepayPreOrder.WithMeta("cod_available", offered.offersCOD()))
		}
	}
	contactID := s.resolveContact(ctx, l, cust)

	actx := audit.WithActor(ctx, audit.Actor{Type: audit.ActorSystem, ID: "checkout-link:" + l.ID.String(), Name: "customer via checkout link"})
	// Resolved BEFORE the transaction: the workspace profile is read on its own pool connection, and a port call
	// made while this transaction holds one starves the pool under a burst of submits (every connection held by an
	// outer transaction waiting for an inner one) — found by the e2e inventory race, 2026-12-02.
	taxLabel := s.taxLabel(ctx, tenantID)
	var res SubmitResult
	var replay bool
	var orderID uuid.UUID
	err = s.d.DB.InTenantTx(actx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(actx, tx) // sales joins this transaction: the order exists iff the link is marked used
		cur, err := s.st.getLink(tctx, tx, l.ID, true)
		if err != nil {
			return err
		}
		now := s.now()
		switch cur.State(now) {
		case StateRevoked:
			return errLinkRevoked
		case StateExpired:
			return errLinkExpired
		case StateSubmitted:
			replay = true
			return nil
		}
		var snap contracts.OrderSnapshot
		var outcome, holdRef string
		var ownHold bool
		if online {
			snap, holdRef, ownHold, err = s.placeOnline(tctx, orders, cur, picks, cust, contactID, choice, hold)
			outcome = OutcomeCreated
		} else {
			snap, outcome, err = s.place(tctx, orders, cur, picks, cust, contactID, choice)
		}
		if err != nil {
			return err
		}
		if outcome == OutcomeUpdated {
			cust.PaymentMethod = snap.PaymentMethod // the confirmed draft's own method
		}
		sub := Submission{ID: ids.New(), LinkID: cur.ID, Outcome: outcome, OrderID: &snap.ID, OrderNumber: snap.Number, PhoneHMAC: phoneHMAC,
			PaymentMethod: cust.PaymentMethod, IP: meta.IP, UserAgent: truncateRunes(meta.UserAgent, maxUserAgent),
			Payload: shownPayload(snap, cust, meta, cur), SubmittedAt: now}
		if err := s.st.insertSubmission(tctx, tx, tenantID, sub); err != nil {
			return err
		}
		// the consent belongs to the order: it exists iff the order does. Written when the shopper agreed to policies or
		// the page showed the fraud-check notice (D-1686: its version is what lets shield share the order)
		if notice := shownNotice(req.NetworkNoticeVersion); len(agreed) > 0 || notice != "" {
			if agreed == nil {
				agreed = []PolicyVersion{}
			}
			if err := s.st.insertConsent(tctx, tx, tenantID, Consent{ID: ids.New(), LinkID: cur.ID, SubmissionID: &sub.ID, OrderID: &snap.ID,
				Context: ConsentCheckout, PaymentMethod: cust.PaymentMethod, Policies: agreed, NetworkNoticeVersion: notice,
				deviceHMAC: s.shownDevice(tctx, tenantID, notice, req.DeviceKey), IP: meta.IP, UserAgent: sub.UserAgent, CreatedAt: now}); err != nil {
				return err
			}
		}
		if err := s.st.completeLink(tctx, tx, cur.ID, &snap.ID, now); err != nil {
			return err
		}
		stat, err := s.issueTx(tctx, tx, tenantID, cfg, contracts.LinkInput{Purpose: PurposeOrderStatus, OrderID: &snap.ID, ContactID: contactID,
			Channel: cur.Channel}, issueOpts{ParentID: &cur.ID, Actor: "system:checkout"})
		if err != nil {
			return err
		}
		if err := s.publish(tctx, tx, tenantID, EventSubmissionReceived, sub.ID, submissionData{linkContext: contextOf(cur), SubmissionID: sub.ID, LinkJTI: cur.ID,
			eventPurpose: purposeOf(cur.Purpose), Channel: string(cur.Channel), OrderID: &snap.ID, Outcome: outcome, PaymentMethod: cust.PaymentMethod, At: now}); err != nil {
			return err
		}
		if err := s.publish(tctx, tx, tenantID, EventLinkCompleted, cur.ID, linkCompletedData{linkContext: contextOf(cur), JTI: cur.ID, eventPurpose: purposeOf(cur.Purpose), OrderID: &snap.ID,
			Channel: string(cur.Channel), Outcome: outcome, OpenedAt: cur.OpenedAt, At: now}); err != nil {
			return err
		}
		if err := s.d.Audit.Record(tctx, tx, audit.Entry{Action: "checkout.link.submitted", Resource: "checkout.link", ResourceID: cur.ID.String(),
			After: map[string]any{"order_id": snap.ID, "order_number": snap.Number, "outcome": outcome, "payment_method": cust.PaymentMethod}, At: now}); err != nil {
			return err
		}
		tok := s.sign.Token(stat.Link.ID, tenantID, stat.Link.ExpiresAt)
		res = SubmitResult{OrderNumber: snap.Number, PublicStatusToken: tok, StatusURL: s.linkURL(cfg, tok), Status: snap.Status,
			Stage: customerStage(snap.Status), NextAction: NextAction{Type: nextActionType(snap.Status)}, Totals: totalsLabelled(snap, taxLabel), Outcome: outcome}
		if online {
			orderID = snap.ID
			return s.st.insertOnline(tctx, tx, newOnline(cur, snap, choice, holdRef, ownHold, res.StatusURL, now))
		}
		return nil
	})
	if replay {
		return s.replay(ctx, l, cfg, phoneHMAC)
	}
	if err != nil {
		if isBusinessRejection(err) {
			return s.reject(ctx, l, cust, meta, err)
		}
		return SubmitResult{}, err
	}
	s.submits.WithLabelValues(res.Outcome).Inc()
	if online { // the order exists (a draft holding its stock): open the payment and send the customer to it
		if _, _, err := s.ensureAttempt(actx, tenantID, orderID, cfg, false); err != nil {
			s.d.Log.Warn("checkout: online payment not opened at submit; the status page offers a retry", "order", orderID, "err", err)
		}
		if st, err := s.statusFor(ctx, tenantID, orderID, cfg); err == nil {
			res.Status, res.Stage, res.NextAction, res.Totals, res.Payment = st.Status, st.Stage, st.NextAction, st.Totals, st.Payment
		}
	}
	return res, nil
}

// isBusinessRejection reports errors that mean "the order system said no" (as opposed to our own failure
// or a dead link, which are not submissions worth recording).
func isBusinessRejection(err error) bool {
	ae, ok := apperr.As(err)
	if !ok {
		return false
	}
	switch ae.Code {
	case errLinkExpired.Code, errLinkRevoked.Code, errLinkNotFound.Code:
		return false
	}
	switch ae.Kind {
	case apperr.KindInvalid, apperr.KindConflict, apperr.KindUnprocessable, apperr.KindNotFound:
		return true
	}
	return false
}

// place creates the order (cart links) or confirms the draft (order links) inside the submit transaction.
func (s *service) place(ctx context.Context, orders contracts.Orders, l Link, picks []pickedLine, cust customerDetails,
	contactID *uuid.UUID, choice PaymentOption) (contracts.OrderSnapshot, string, error) {
	if l.Kind == KindOrder {
		o, err := orders.GetOrder(ctx, l.TenantID, *l.OrderID)
		if err != nil {
			return o, "", err
		}
		if o.Status != contracts.StatusDraft {
			return o, "", apperr.Unprocessable("order_not_draft", "this order has already been confirmed")
		}
		if o.Customer.Phone == "" && !cust.International { // optional outside Bangladesh (BUG-0490)
			return o, "", errOrderPhoneMissing
		}
		if !cust.Pickup { // a pickup draft is collected: no address to confirm
			if o, err = orders.UpdateShippingAddress(ctx, l.TenantID, o.ID, cust.Address, "customer confirmed the address on the checkout page"); err != nil {
				return o, "", err
			}
		}
		o, err = orders.Transition(ctx, l.TenantID, o.ID, contracts.StatusPendingVerification, "customer confirmed via checkout link")
		return o, OutcomeUpdated, err
	}
	method := cust.PaymentMethod
	if choice.Method != "" {
		method = salesPaymentMethod(choice)
	}
	in, opts := quoteInput(l, picks, cust.Address.District, method, cust.VoucherCode)
	in.DeliveryMethod = cust.deliveryMethod()
	opts.ReservationRef = l.ReservationRef // a live link adopts its stock lock instead of reserving twice
	in.IdempotencyKey = "checkout:" + l.ID.String()
	in.ContactID = contactID
	in.Customer = contracts.Customer{Name: cust.Name, Phone: cust.Phone}
	in.ShippingAddress = cust.Address
	in.Notes = cust.Note
	in.Submit = true
	snap, err := orders.CreateOrderWith(ctx, l.TenantID, in, opts)
	return snap, OutcomeCreated, err
}

// checkExpectedPrices rejects a submit whose page showed a price that has since changed (seasonal prices flip at
// midnight). The price that counts is the catalog's for a cart, and the draft's own line price for a draft order
// (confirming it keeps that price).
func (s *service) checkExpectedPrices(ctx context.Context, tenantID uuid.UUID, picks []pickedLine, draft *contracts.OrderSnapshot) error {
	var cat contracts.Catalog
	for i, p := range picks {
		if p.ExpectedUnitPrice == nil {
			continue
		}
		if draft != nil {
			if p.Index < 0 || p.Index >= len(draft.Lines) {
				continue
			}
			if want := draft.Lines[p.Index].UnitPrice.Minor; want != *p.ExpectedUnitPrice {
				return apperr.Unprocessable("price_changed", "the price of an item changed while you were checking out").
					WithMeta("product_id", p.ProductID).WithMeta("unit_price_minor", want).WithMeta("line", i)
			}
			continue
		}
		if cat == nil {
			c, err := s.catalog()
			if err != nil {
				return err
			}
			cat = c
		}
		q, err := cat.QuotePrice(ctx, tenantID, p.ProductID, s.now())
		if err != nil {
			if apperr.IsNotFound(err) {
				return apperr.Unprocessable("product_unavailable", "an item on this page is no longer sold")
			}
			return err
		}
		if q.Price.Minor != *p.ExpectedUnitPrice {
			return apperr.Unprocessable("price_changed", "the price of an item changed while you were checking out").
				WithMeta("product_id", p.ProductID).WithMeta("unit_price_minor", q.Price.Minor).WithMeta("line", i)
		}
	}
	return nil
}

// resolveContact links the submission to a CRM contact: the link's contact (merged by phone when it had
// none), else the contact for the phone. crm problems never block an order.
func (s *service) resolveContact(ctx context.Context, l Link, c customerDetails) *uuid.UUID {
	crm, ok := s.contacts()
	if !ok || !strings.HasPrefix(c.Phone, "+880") {
		// no phone (optional outside Bangladesh) or an international one: crm keys contacts by a Bangladeshi mobile
		// (contracts.NormalizePhone), so the order keeps the customer snapshot and the link's own contact (BUG-0490)
		return l.ContactID
	}
	if l.ContactID != nil {
		ct, err := crm.GetContact(ctx, l.TenantID, *l.ContactID)
		switch {
		case err != nil:
			s.d.Log.Warn("checkout: link contact lookup failed", "err", err)
		case ct.Phone == c.Phone:
			id := ct.ID
			return &id
		case ct.Phone == "" && len(ct.Identities) > 0:
			id0 := ct.Identities[0]
			merged, err := crm.UpsertByChannelIdentity(ctx, l.TenantID, id0.Channel, id0.ExternalID,
				contracts.Profile{Name: c.Name, Phone: c.Phone, AccountID: id0.AccountID})
			if err == nil {
				id := merged.ID
				return &id
			}
			s.d.Log.Warn("checkout: could not attach the phone to the chat contact", "err", err)
		}
	}
	addr := c.Address
	ct, err := crm.UpsertByPhone(ctx, l.TenantID, contracts.UpsertContactInput{Phone: c.Phone, Name: c.Name, Address: &addr, Source: orderChannel(l)})
	if err != nil {
		s.d.Log.Warn("checkout: contact upsert failed; the order keeps the customer snapshot only", "err", err)
		return l.ContactID
	}
	id := ct.ID
	return &id
}

// shownPayload is what the dispute record keeps: lines, prices and totals as ordered, the district and the
// payment choice; no phone number, no street address, no name.
func shownPayload(snap contracts.OrderSnapshot, cust customerDetails, meta reqMeta, l Link) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"lines": orderLines(snap), "totals": totalsOf(snap), "district": cust.Address.District, "payment_method": cust.PaymentMethod,
		"delivery_method": cust.deliveryMethod(), "city": cust.Address.City, "region": cust.Address.Region, "country": cust.Address.Country,
		"voucher_used": cust.VoucherCode != "", "note_present": cust.Note != "", "client": clientClass(meta.UserAgent),
		"link_purpose": l.Purpose, "order_status": snap.Status,
	})
	return b
}

// reject records a refused submission (own transaction; the order transaction rolled back) and returns err.
func (s *service) reject(ctx context.Context, l Link, cust customerDetails, meta reqMeta, err error) (SubmitResult, error) {
	code := "rejected"
	if ae, ok := apperr.As(err); ok {
		code = ae.Code
	}
	now := s.now()
	payload, _ := json.Marshal(map[string]any{"district": cust.Address.District, "payment_method": cust.PaymentMethod, "voucher_used": cust.VoucherCode != "",
		"delivery_method": cust.deliveryMethod(), "city": cust.Address.City, "region": cust.Address.Region, "country": cust.Address.Country,
		"client": clientClass(meta.UserAgent), "link_purpose": l.Purpose, "message": rejectMessage(err)})
	sub := Submission{ID: ids.New(), LinkID: l.ID, Outcome: OutcomeRejected, RejectCode: code, PaymentMethod: cust.PaymentMethod, IP: meta.IP,
		UserAgent: truncateRunes(meta.UserAgent, maxUserAgent), Payload: payload, SubmittedAt: now,
		PhoneHMAC: s.phoneFingerprint(cust.Phone)}
	rerr := s.d.DB.InTenantTx(ctx, l.TenantID, func(tx pgx.Tx) error {
		if err := s.st.insertSubmission(ctx, tx, l.TenantID, sub); err != nil {
			return err
		}
		return s.publish(ctx, tx, l.TenantID, EventSubmissionReceived, sub.ID, submissionData{linkContext: contextOf(l), SubmissionID: sub.ID, LinkJTI: l.ID, eventPurpose: purposeOf(l.Purpose),
			Channel: string(l.Channel), Outcome: OutcomeRejected, RejectCode: code, PaymentMethod: cust.PaymentMethod, At: now})
	})
	if rerr != nil {
		s.d.Log.Warn("checkout: could not record a rejected submission", "err", rerr, "link", l.ID)
	} else {
		s.submits.WithLabelValues(OutcomeRejected).Inc()
	}
	return SubmitResult{}, err
}

func rejectMessage(err error) string {
	if ae, ok := apperr.As(err); ok {
		return truncateRunes(ae.Message, 300)
	}
	return ""
}

// phoneFingerprint is the submission's phone_hmac: "" when the customer gave no phone (optional outside Bangladesh,
// BUG-0490), never the fingerprint of an empty number (which every phone-less submission would share).
func (s *service) phoneFingerprint(e164 string) string {
	if e164 == "" {
		return ""
	}
	return contracts.PhoneHMAC(s.d.Config.PIIPepper, e164)
}

// replay answers a submit on a link that already produced an order: the same customer (same phone) gets
// the same answer (flaky networks, double taps); anyone else gets 409 link_used. An order placed without a phone
// (outside Bangladesh, BUG-0490) has no fingerprint to compare, so whoever holds the link gets its answer.
func (s *service) replay(ctx context.Context, l Link, cfg Settings, phoneHMAC string) (SubmitResult, error) {
	var sub Submission
	var statusLink Link
	var haveStatus bool
	err := s.d.DB.InTenantReadTx(ctx, l.TenantID, func(tx pgx.Tx) error {
		var ok bool
		var err error
		if sub, ok, err = s.st.acceptedSubmission(ctx, tx, l.ID); err != nil || !ok {
			if err == nil {
				err = apperr.Conflict("link_used", "this link has already been used")
			}
			return err
		}
		orderID := sub.OrderID
		if orderID == nil {
			orderID = l.OrderID
		}
		statusLink, haveStatus, err = s.st.liveStatusLink(ctx, tx, l.ID, orderID, s.now())
		return err
	})
	if err != nil {
		return SubmitResult{}, err
	}
	if sub.PhoneHMAC != "" && sub.PhoneHMAC != phoneHMAC {
		return SubmitResult{}, apperr.Conflict("link_used", "this link has already been used")
	}
	res := SubmitResult{OrderNumber: sub.OrderNumber, Outcome: sub.Outcome, Replayed: true, NextAction: NextAction{Type: NextNone}}
	if haveStatus {
		tok := s.sign.Token(statusLink.ID, l.TenantID, statusLink.ExpiresAt)
		res.PublicStatusToken, res.StatusURL = tok, s.linkURL(cfg, tok)
	}
	if sub.OrderID != nil {
		if st, err := s.statusFor(ctx, l.TenantID, *sub.OrderID, cfg); err == nil {
			res.Status, res.Stage, res.NextAction, res.Totals, res.Payment = st.Status, st.Stage, st.NextAction, st.Totals, st.Payment
		}
	}
	return res, nil
}

// submittedInfo is the "already ordered" block of GET link.
func (s *service) submittedInfo(ctx context.Context, l Link, cfg Settings) (*SubmittedInfo, error) {
	info := &SubmittedInfo{}
	err := s.d.DB.InTenantReadTx(ctx, l.TenantID, func(tx pgx.Tx) error {
		sub, ok, err := s.st.acceptedSubmission(ctx, tx, l.ID)
		if err != nil {
			return err
		}
		if ok {
			info.OrderNumber, info.Outcome, info.SubmittedAt = sub.OrderNumber, sub.Outcome, sub.SubmittedAt
		} else if l.SubmittedAt != nil {
			info.SubmittedAt = *l.SubmittedAt
		}
		orderID := l.OrderID
		if ok && sub.OrderID != nil {
			orderID = sub.OrderID
		}
		st, found, err := s.st.liveStatusLink(ctx, tx, l.ID, orderID, s.now())
		if err != nil {
			return err
		}
		if found {
			tok := s.sign.Token(st.ID, l.TenantID, st.ExpiresAt)
			info.PublicStatusToken, info.StatusURL = tok, s.linkURL(cfg, tok)
		}
		return nil
	})
	return info, err
}

// ---------------------------------------------------------------------------------------------------
// Order status
// ---------------------------------------------------------------------------------------------------

// OrderStatus answers GET /public/v1/checkout/orders/{status_token}/status.
func (s *service) OrderStatus(ctx context.Context, token string) (PublicStatus, error) {
	r, err := s.resolve(ctx, token, resolveOpts{AllowSubmitted: true, UsedAfterExpiry: true})
	if err != nil {
		return PublicStatus{}, err
	}
	l := r.Link
	ok := l.OrderID != nil && (l.Purpose == PurposeOrderStatus || l.Purpose == PurposeAdvanceFee ||
		(l.Submittable() && l.State(s.now()) == StateSubmitted))
	if !ok {
		return PublicStatus{}, errLinkNotFound
	}
	return s.statusFor(ctx, l.TenantID, *l.OrderID, r.Cfg)
}

// statusFor builds the customer-facing status of an order.
func (s *service) statusFor(ctx context.Context, tenantID, orderID uuid.UUID, cfg Settings) (PublicStatus, error) {
	orders, err := s.orders()
	if err != nil {
		return PublicStatus{}, err
	}
	o, err := orders.GetOrder(ctx, tenantID, orderID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return PublicStatus{}, errLinkNotFound
		}
		return PublicStatus{}, err
	}
	st := PublicStatus{OrderNumber: o.Number, Status: o.Status, Stage: customerStage(o.Status), PollAfterSeconds: pollAfter(o.Status, cfg.StatusPollSeconds),
		PaymentMethod: o.PaymentMethod, Totals: s.totals(ctx, tenantID, o), Lines: orderLines(o), DeliveryDistrict: o.ShippingAddress.District,
		PlacedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt, NextAction: NextAction{Type: nextActionType(o.Status)}}
	if a := o.ShippingAddress; !a.IsBangladeshi() || o.DeliveryMethod == contracts.DeliveryPickup {
		st.DeliveryMethod, st.DeliveryCity, st.DeliveryRegion, st.DeliveryCountry = o.DeliveryMethod, a.City, a.Region, a.Country
	}
	if o.ConfirmedAt != nil {
		st.PlacedAt = *o.ConfirmedAt
	}
	if o.TrackingID != "" {
		st.Tracking = &Tracking{Courier: o.Courier, TrackingID: o.TrackingID}
	}
	if st.NextAction.Type == NextPayAdvance {
		s.fillAdvance(ctx, tenantID, orderID, cfg, &st.NextAction)
	}
	s.fillOnline(ctx, tenantID, o, cfg, &st)
	return st, nil
}

// fillAdvance adds the payment link and amount of the order's live advance-fee link (issued by shield). When
// every advance link of the order has lapsed (expired, revoked or used without the order moving on) the
// action becomes advance_expired: there is nothing the customer can pay; shield's advance_fee_expired_action
// hands the order to the shop. No link at all yet means shield is still issuing it: pay_advance without a URL
// (the page polls).
func (s *service) fillAdvance(ctx context.Context, tenantID, orderID uuid.UUID, cfg Settings, na *NextAction) {
	var ls []Link
	var any int
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if ls, err = s.st.activeByRef(ctx, tx, refFilter{OrderID: &orderID, Purposes: []string{PurposeAdvanceFee}}, s.now(), false); err != nil || len(ls) > 0 {
			return err
		}
		any, err = s.st.linkCountFor(ctx, tx, orderID, []string{PurposeAdvanceFee})
		return err
	})
	if err != nil {
		return
	}
	if len(ls) == 0 {
		if any > 0 {
			na.Type = NextAdvanceExpired
		}
		return
	}
	l := ls[0]
	na.PaymentURL = s.linkURL(cfg, s.sign.Token(l.ID, tenantID, l.ExpiresAt))
	na.AmountMinor, na.Currency = l.AmountMinor, l.Currency
	exp := l.ExpiresAt
	na.ExpiresAt = &exp
}

func orderLines(o contracts.OrderSnapshot) []PublicOrderLine {
	out := make([]PublicOrderLine, 0, len(o.Lines))
	for _, ln := range o.Lines {
		total := ln.LineTotal.Minor
		if sub, err := ln.Line.Subtotal(); err == nil {
			total = sub.Minor
		}
		out = append(out, PublicOrderLine{ProductID: ln.ProductID, SKU: ln.SKU, Name: ln.Name, Qty: ln.Qty, UnitPriceMinor: ln.UnitPrice.Minor, LineTotalMinor: total})
	}
	return out
}

// totals are totalsOf with the workspace's tax label (the regime of its country pack, taxpack: tax is country-locked).
// It reads the workspace profile through a port (its own DB connection): never call it inside a transaction — use
// taxLabel before the transaction and totalsLabelled inside.
func (s *service) totals(ctx context.Context, tenantID uuid.UUID, o contracts.OrderSnapshot) PublicOrderTotals {
	return totalsLabelled(o, s.taxLabel(ctx, tenantID))
}

// taxLabel names the tax of the workspace's country-locked regime ("VAT", "GST", "" when unconfigured).
func (s *service) taxLabel(ctx context.Context, tenantID uuid.UUID) string {
	return taxpack.For(s.pack(ctx, tenantID).Country).TaxName
}

// totalsLabelled is totalsOf with a tax label resolved beforehand (pure: safe inside a transaction).
func totalsLabelled(o contracts.OrderSnapshot, taxLabel string) PublicOrderTotals {
	t := totalsOf(o)
	t.TaxLabel = taxLabel
	return t
}

func totalsOf(o contracts.OrderSnapshot) PublicOrderTotals {
	var items, count int64
	for _, l := range orderLines(o) {
		items += l.LineTotalMinor
		count += l.Qty.Whole()
	}
	t := o.Totals
	cur := o.Currency
	if cur == "" {
		cur = money.DefaultCurrency
	}
	return PublicOrderTotals{Currency: cur, ItemCount: count, ItemsMinor: items, DiscountMinor: t.Discount.Minor, TaxMinor: t.Tax.Minor,
		TaxIncluded: items-t.Discount.Minor+t.Delivery.Minor == t.Total.Minor, DeliveryMinor: t.Delivery.Minor, TotalMinor: t.Total.Minor,
		PaidMinor: t.Paid.Minor, DueMinor: t.Due.Minor}
}
