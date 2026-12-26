package checkout

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/linktoken"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Public errors. All three are 404-kind so a link is never an oracle for what exists; the distinct codes
// let the checkout page show "expired" vs "invalid" to someone who holds a validly signed token.
var (
	errLinkNotFound = &apperr.Error{Kind: apperr.KindNotFound, Code: "link_not_found", Message: "this link is not valid"}
	errLinkExpired  = &apperr.Error{Kind: apperr.KindNotFound, Code: "link_expired", Message: "this link has expired; ask the seller for a new one"}
	errLinkRevoked  = &apperr.Error{Kind: apperr.KindNotFound, Code: "link_revoked", Message: "this link is no longer active; ask the seller for a new one"}
)

func errBadPayload(typ string) error { return fmt.Errorf("checkout: malformed %s payload", typ) }

// JobExpire is the per-tenant expiry sweep (kind checkout.expire_links).
const JobExpire = "checkout.expire_links"

const (
	expireBatch    = 500
	expireBucket   = 5 * time.Minute
	openThrottle   = 30 * time.Second
	maxListLimit   = 200
	maxSubmissions = 50
)

type service struct {
	d    *module.Deps
	st   store
	sign *linktoken.Signer

	issued  *prometheus.CounterVec
	opens   *prometheus.CounterVec
	submits *prometheus.CounterVec
	revoked *prometheus.CounterVec
	expired *prometheus.CounterVec

	sweep sweepState
}

// sweepState is what this process last saw of the expiry sweep (Health). Jobs run in the worker role, so an
// API-only process reports "not run here".
type sweepState struct {
	mu        sync.Mutex
	lastRun   time.Time
	lastOK    time.Time
	lastErr   string
	lastErrAt time.Time
}

func (st *sweepState) record(at time.Time, err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.lastRun = at
	if err != nil {
		st.lastErr, st.lastErrAt = truncateRunes(err.Error(), 300), at
		return
	}
	st.lastOK, st.lastErr = at, ""
}

// health reports the sweep and whether its last run failed.
func (st *sweepState) health() (map[string]any, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.lastRun.IsZero() {
		return map[string]any{"ran_in_this_process": false}, true
	}
	out := map[string]any{"ran_in_this_process": true, "last_run_at": st.lastRun}
	if !st.lastOK.IsZero() {
		out["last_success_at"] = st.lastOK
	}
	if st.lastErr != "" {
		out["last_error"], out["last_error_at"] = st.lastErr, st.lastErrAt
		return out, false
	}
	return out, true
}

func newService(d *module.Deps) *service {
	return &service{
		d: d, sign: newSigner(d.Config.LinkSecret, d.Config.LinkSecretPrevious...),
		issued:  d.Metrics.Counter(ModuleID, "links_issued_total", "Checkout links issued", "purpose"),
		opens:   d.Metrics.Counter(ModuleID, "link_opens_total", "First opens of checkout links", "purpose"),
		submits: d.Metrics.Counter(ModuleID, "submissions_total", "Checkout submissions by outcome", "outcome"),
		revoked: d.Metrics.Counter(ModuleID, "links_revoked_total", "Checkout links revoked", "reason"),
		expired: d.Metrics.Counter(ModuleID, "links_expired_total", "Checkout links that expired unused", "purpose"),
	}
}

func (s *service) now() time.Time { return s.d.Clock.Now() }

// --- ports (resolved at call time: the providers may initialise after us) -----------------------------

func (s *service) orders() (contracts.Orders, error) {
	o, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("orders_unavailable", "orders are not available right now")
	}
	return o, nil
}

func (s *service) catalog() (contracts.Catalog, error) {
	c, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("catalog_unavailable", "the catalog is not available right now")
	}
	return c, nil
}

// contacts returns the CRM port when a provider is registered (checkout works without crm: the order
// keeps the customer snapshot only).
func (s *service) contacts() (contracts.Contacts, bool) {
	c, err := ports.Get[contracts.Contacts](s.d.Ports)
	return c, err == nil
}

// ---------------------------------------------------------------------------------------------------
// Issuing links
// ---------------------------------------------------------------------------------------------------

type issueOpts struct {
	Actor    string      // audit actor string; default: the actor in ctx
	ID       uuid.UUID   // fixed link id (seeder); default a fresh UUIDv7
	ParentID *uuid.UUID  // the cart link an order-status link was issued from
	Source   *LinkSource // extra provenance (staff-created links: campaign, ad, note)
	Seeded   bool
	MaxUses  int // default 1
}

type issued struct {
	Link   Link
	Token  string
	URL    string
	Reused bool
}

// Issue creates a link in its own tenant transaction (the port and the HTTP API use this).
func (s *service) Issue(ctx context.Context, tenantID uuid.UUID, in contracts.LinkInput, o issueOpts) (issued, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return issued{}, err
	}
	var out issued
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.issueTx(ctx, tx, tenantID, cfg, in, o)
		return err
	})
	if err != nil {
		return issued{}, err
	}
	return out, nil
}

// linkPlan is the validated shape of a link to create.
type linkPlan struct {
	Purpose        string
	Kind           string
	Cart           []contracts.CartLine
	OrderID        *uuid.UUID
	Channel        contracts.Channel
	Amount         *int64
	Cur            string
	ReservationRef string // normalised (normRef): stored, reused and matched in exactly this form
	ConversationID string
}

// planLink validates a LinkInput against the rules of its purpose.
func planLink(in contracts.LinkInput, cfg Settings) (linkPlan, error) {
	p := linkPlan{Purpose: in.Purpose, OrderID: in.OrderID, Channel: in.Channel}
	var err error
	if p.ReservationRef, err = normRef("reservation_ref", in.ReservationRef); err != nil {
		return p, err
	}
	if p.ConversationID, err = normRef("conversation_id", in.ConversationID); err != nil {
		return p, err
	}
	if p.Purpose == "" {
		p.Purpose = PurposeCheckout
	}
	if !ValidPurpose(p.Purpose) {
		return p, apperr.Invalid("invalid link", apperr.Field("purpose", "invalid", "purpose must be one of checkout, live_checkout, advance_fee, order_status"))
	}
	if in.TTL < 0 {
		return p, apperr.Invalid("invalid link", apperr.Field("ttl", "invalid", "ttl must not be negative"))
	}
	if p.Channel == "" {
		p.Channel = contracts.ChannelWeb
		if p.Purpose == PurposeLiveCheckout {
			p.Channel = contracts.ChannelLiveStream
		}
	} else if !p.Channel.Valid() {
		return p, apperr.Invalid("invalid link", apperr.Field("channel", "invalid", "unknown channel"))
	}
	if p.OrderID != nil && *p.OrderID == uuid.Nil {
		p.OrderID = nil
	}
	switch p.Purpose {
	case PurposeCheckout, PurposeLiveCheckout:
		switch {
		case len(in.Cart) > 0 && p.OrderID != nil:
			return p, apperr.Invalid("invalid link", apperr.Field("order_id", "conflict", "give a cart or an order, not both"))
		case len(in.Cart) > 0:
			cart, err := mergeCart(in.Cart, cfg.MaxCartLines)
			if err != nil {
				return p, err
			}
			p.Kind, p.Cart = KindCart, cart
		case p.OrderID != nil:
			if p.Purpose == PurposeLiveCheckout {
				return p, apperr.Invalid("invalid link", apperr.Field("cart", "required", "a live checkout link needs a cart"))
			}
			p.Kind = KindOrder
		default:
			return p, apperr.Invalid("invalid link", apperr.Field("cart", "required", "a checkout link needs a cart or a draft order"))
		}
	case PurposeAdvanceFee:
		if p.OrderID == nil {
			return p, apperr.Invalid("invalid link", apperr.Field("order_id", "required", "an advance-fee link needs the order"))
		}
		if in.Amount == nil || in.Amount.Minor <= 0 {
			return p, apperr.Invalid("invalid link", apperr.Field("amount", "required", "an advance-fee link needs a positive amount"))
		}
		cur := strings.ToUpper(strings.TrimSpace(in.Amount.Currency))
		if cur == "" {
			cur = money.DefaultCurrency
		}
		if !isCurrencyCode(cur) {
			return p, apperr.Invalid("invalid link", apperr.Field("amount.currency", "invalid", "currency must be an ISO 4217 code such as BDT"))
		}
		p.Kind, p.Amount, p.Cur = KindOrder, &in.Amount.Minor, cur
	case PurposeOrderStatus:
		if p.OrderID == nil {
			return p, apperr.Invalid("invalid link", apperr.Field("order_id", "required", "an order-status link needs the order"))
		}
		p.Kind = KindOrder
	}
	return p, nil
}

// issueTx creates (or, for idempotent purposes, re-uses) a link inside the caller's tenant transaction.
func (s *service) issueTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, in contracts.LinkInput, o issueOpts) (issued, error) {
	plan, err := planLink(in, cfg)
	if err != nil {
		return issued{}, err
	}
	now := s.now()
	ttl := cfg.ttlFor(plan.Purpose, in.TTL)
	expires := now.Add(ttl).Truncate(time.Second)
	if !expires.After(now) {
		return issued{}, apperr.Invalid("invalid link", apperr.Field("ttl", "invalid", "ttl is too short"))
	}

	// One live link per thing sold: re-issuing returns the existing link while it has most of its life left,
	// otherwise the old one is superseded (revoked) by the new one.
	var supersede []uuid.UUID
	if lockKey := reuseKey(plan); lockKey != "" {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, tenantID.String()+"|"+lockKey); err != nil {
			return issued{}, err
		}
		existing, err := s.st.activeByRef(ctx, tx, reuseFilter(plan), now, true)
		if err != nil {
			return issued{}, err
		}
		for _, e := range existing {
			if sameOffer(e, plan) && e.ExpiresAt.Sub(now) >= ttl/2 {
				return issued{Link: e, Token: s.sign.Token(e.ID, tenantID, e.ExpiresAt), URL: s.linkURL(cfg, s.sign.Token(e.ID, tenantID, e.ExpiresAt)), Reused: true}, nil
			}
			supersede = append(supersede, e.ID)
		}
	}
	if len(supersede) > 0 {
		if _, err := s.revokeTx(ctx, tx, tenantID, supersede, "superseded", false); err != nil {
			return issued{}, err
		}
	}

	id := o.ID
	if id == uuid.Nil {
		id = ids.New()
	}
	token := s.sign.Token(id, tenantID, expires)
	actor := o.Actor
	if actor == "" {
		actor = audit.ActorFrom(ctx).String()
	}
	l := Link{ID: id, TenantID: tenantID, TokenHash: linktoken.Hash(token), Kind: plan.Kind, Purpose: plan.Purpose, OrderID: plan.OrderID,
		ParentLinkID: o.ParentID, Cart: plan.Cart, ContactID: in.ContactID, Channel: plan.Channel,
		Source:         LinkSource{ConversationID: plan.ConversationID, LiveSessionID: in.LiveSessionID, Sandbox: in.Sandbox},
		ReservationRef: plan.ReservationRef, AmountMinor: plan.Amount, Currency: plan.Cur, ExpiresAt: expires,
		MaxUses: 1, CreatedBy: truncateRunes(actor, 160), Seeded: o.Seeded, CreatedAt: now, UpdatedAt: now}
	if o.MaxUses > 0 {
		l.MaxUses = o.MaxUses
	}
	if o.Source != nil {
		x := *o.Source
		if l.Source.ConversationID == "" {
			l.Source.ConversationID = x.ConversationID
		}
		if l.Source.LiveSessionID == nil {
			l.Source.LiveSessionID = x.LiveSessionID
		}
		l.Source.AdID, l.Source.PostID, l.Source.CampaignID, l.Source.Note = x.AdID, x.PostID, x.CampaignID, x.Note
	}
	if err := s.st.insertLink(ctx, tx, &l); err != nil {
		return issued{}, err
	}
	if err := s.publish(ctx, tx, tenantID, EventLinkIssued, l.ID, linkIssuedData{JTI: l.ID, eventPurpose: purposeOf(l.Purpose), Kind: l.Kind, Ref: linkRef(l),
		OrderID: l.OrderID, ContactID: l.ContactID, ParentJTI: l.ParentLinkID, Channel: l.Channel, ConversationID: l.Source.ConversationID,
		LiveSessionID: l.Source.LiveSessionID, AmountMinor: l.AmountMinor, Currency: l.Currency, Lines: len(l.Cart), ExpiresAt: l.ExpiresAt,
		Sandbox: l.Source.Sandbox}); err != nil {
		return issued{}, err
	}
	if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "checkout.link.issued", Resource: "checkout.link", ResourceID: l.ID.String(),
		After: map[string]any{"purpose": l.Purpose, "kind": l.Kind, "channel": l.Channel, "order_id": l.OrderID, "expires_at": l.ExpiresAt,
			"lines": len(l.Cart), "reservation_ref": l.ReservationRef}, At: now}); err != nil {
		return issued{}, err
	}
	if err := s.scheduleExpiry(ctx, tx, tenantID, l.ExpiresAt); err != nil {
		return issued{}, err
	}
	s.issued.WithLabelValues(l.Purpose).Inc()
	return issued{Link: l, Token: token, URL: s.linkURL(cfg, token)}, nil
}

// isCurrencyCode reports whether c has the shape of an ISO 4217 code (three upper-case letters).
func isCurrencyCode(c string) bool {
	if len(c) != 3 {
		return false
	}
	for _, r := range c {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// reuseKey is the lock/identity key of purposes that must have at most one live link per subject ("" = none).
func reuseKey(p linkPlan) string {
	switch {
	case p.Purpose == PurposeLiveCheckout && p.ReservationRef != "":
		return "live|" + p.ReservationRef
	case (p.Purpose == PurposeAdvanceFee || p.Purpose == PurposeOrderStatus) && p.OrderID != nil:
		return p.Purpose + "|" + p.OrderID.String()
	}
	return ""
}

func reuseFilter(p linkPlan) refFilter {
	if p.Purpose == PurposeLiveCheckout {
		return refFilter{ReservationRef: p.ReservationRef, Purposes: []string{PurposeLiveCheckout}}
	}
	return refFilter{OrderID: p.OrderID, Purposes: []string{p.Purpose}}
}

// sameOffer reports whether an existing link offers what the new request would (so it can be returned as is).
func sameOffer(e Link, p linkPlan) bool {
	if p.Purpose == PurposeAdvanceFee {
		return e.AmountMinor != nil && p.Amount != nil && *e.AmountMinor == *p.Amount && e.Currency == p.Cur
	}
	if p.Purpose == PurposeLiveCheckout {
		return cartEqual(e.Cart, p.Cart)
	}
	return true
}

func cartEqual(a, b []contracts.CartLine) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ProductID != b[i].ProductID || a[i].Qty != b[i].Qty || a[i].Variant != b[i].Variant {
			return false
		}
	}
	return true
}

// scheduleExpiry makes sure the sweep runs shortly after expiresAt: one job per tenant per 5-minute
// bucket (unique key), created in the same transaction as the link. An expiry that is already due (a link the
// running sweep had to skip because a submit held its row, or a backlog) goes to the next bucket after now: its own
// bucket may be the job that is running right now, whose unique key would swallow the reschedule.
func (s *service) scheduleExpiry(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, expiresAt time.Time) error {
	now := s.now()
	if !expiresAt.After(now) {
		expiresAt = now.Add(time.Second)
	}
	bucket := expiresAt.Truncate(expireBucket)
	if bucket.Before(expiresAt) {
		bucket = bucket.Add(expireBucket)
	}
	runAt := bucket.Add(time.Second)
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobExpire, RunAt: runAt,
		UniqueKey: "checkout.expire:" + tenantID.String() + ":" + strconv.FormatInt(bucket.Unix(), 10)})
	return err
}

// runExpireJob is the handler of checkout.expire_links: stamps and announces links that died unused,
// purges long-dead ones and schedules itself for the next expiry.
func (s *service) runExpireJob(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(errors.New("checkout.expire_links needs a tenant"))
	}
	tenantID := *j.TenantID
	err := s.expireTenant(ctx, tenantID)
	s.sweep.record(s.now(), err)
	return err
}

func (s *service) expireTenant(ctx context.Context, tenantID uuid.UUID) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		n, err := s.expireTx(ctx, tx, tenantID, now, expireBatch)
		if err != nil {
			return err
		}
		if cfg.PurgeAfterDays > 0 {
			if _, err := s.st.purgeDead(ctx, tx, now.Add(-time.Duration(cfg.PurgeAfterDays)*24*time.Hour), false); err != nil {
				return err
			}
		}
		if n >= expireBatch {
			return s.scheduleExpiry(ctx, tx, tenantID, now) // more are due: run again in the next bucket
		}
		next, err := s.st.nextExpiry(ctx, tx)
		if err != nil || next.IsZero() {
			return err
		}
		return s.scheduleExpiry(ctx, tx, tenantID, next)
	})
}

// expireTx stamps up to limit links whose lifetime ended unused and publishes checkout.link.expired once for
// each (order-status links are stamped silently). It returns how many were stamped.
func (s *service) expireTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, now time.Time, limit int) (int, error) {
	dead, err := s.st.expireDue(ctx, tx, now, limit)
	if err != nil {
		return 0, err
	}
	for _, l := range dead {
		s.expired.WithLabelValues(l.Purpose).Inc()
		if l.Purpose == PurposeOrderStatus {
			continue // a tracking link running out is not news
		}
		if err := s.publish(ctx, tx, tenantID, EventLinkExpired, l.ID, linkExpiredData{linkContext: contextOf(l), JTI: l.ID, eventPurpose: purposeOf(l.Purpose), Ref: linkRef(l),
			Channel: string(l.Channel), Opened: l.OpenedAt != nil, ExpiresAt: l.ExpiresAt}); err != nil {
			return 0, err
		}
	}
	return len(dead), nil
}

// ---------------------------------------------------------------------------------------------------
// Revoking and completing links
// ---------------------------------------------------------------------------------------------------

// revokeTx revokes the given links (those not already revoked) and publishes checkout.link.revoked for
// each. withAudit adds an audit entry (staff-initiated revocations).
func (s *service) revokeTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, linkIDs []uuid.UUID, reason string, withAudit bool) ([]Link, error) {
	now := s.now()
	reason = cleanText(reason, maxReasonLen)
	changed, err := s.st.revokeIDs(ctx, tx, linkIDs, reason, now)
	if err != nil {
		return nil, err
	}
	for _, l := range changed {
		if err := s.publish(ctx, tx, tenantID, EventLinkRevoked, l.ID, linkRevokedData{linkContext: contextOf(l), JTI: l.ID, eventPurpose: purposeOf(l.Purpose), Ref: linkRef(l), Reason: reason}); err != nil {
			return nil, err
		}
		if withAudit {
			if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "checkout.link.revoked", Resource: "checkout.link", ResourceID: l.ID.String(),
				After: map[string]any{"reason": reason, "purpose": l.Purpose}, At: now}); err != nil {
				return nil, err
			}
		}
		label := reason
		if label == "" {
			label = "unspecified"
		}
		s.revoked.WithLabelValues(metricReason(label)).Inc()
	}
	return changed, nil
}

// metricReason keeps the label cardinality bounded: free-text reasons collapse to "other".
func metricReason(r string) string {
	switch r {
	case "superseded", "order_cancelled", "advance_fee_expired", "live_lock_expired", "live_lock_released", "manual", "unspecified":
		return r
	}
	return "other"
}

// RevokeOne revokes a link on behalf of staff. Revoking an already revoked link is a no-op; a link that was
// already used (order placed / fee paid) cannot be revoked: there is nothing left to disable.
func (s *service) RevokeOne(ctx context.Context, tenantID, linkID uuid.UUID, reason string) (Link, error) {
	var out Link
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		l, err := s.st.getLink(ctx, tx, linkID, true)
		if err != nil {
			if errors.Is(err, errLinkNotFound) {
				return apperr.NotFound("link", linkID)
			}
			return err
		}
		out = l
		if l.RevokedAt != nil {
			return nil
		}
		if l.Uses >= l.MaxUses || l.SubmittedAt != nil {
			return apperr.Conflict("link_used", "this link has already been used and cannot be revoked")
		}
		if reason == "" {
			reason = "manual"
		}
		if _, err := s.revokeTx(ctx, tx, tenantID, []uuid.UUID{linkID}, reason, true); err != nil {
			return err
		}
		out, err = s.st.getLink(ctx, tx, linkID, false)
		return err
	})
	return out, err
}

// revokeByRef revokes every still-active link matching f (events and the port use this).
func (s *service) revokeByRef(ctx context.Context, tenantID uuid.UUID, f refFilter, reason string) (int, error) {
	if f.empty() {
		return 0, apperr.Invalid("invalid reference", apperr.Field("ref", "required", "an order id or a reservation ref is required"))
	}
	n := 0
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		ls, err := s.st.activeByRef(ctx, tx, f, s.now(), true)
		if err != nil {
			return err
		}
		ids := make([]uuid.UUID, len(ls))
		for i, l := range ls {
			ids[i] = l.ID
		}
		changed, err := s.revokeTx(ctx, tx, tenantID, ids, reason, false)
		n = len(changed)
		return err
	})
	return n, err
}

// completeByOrder marks the order's links of a purpose as used (e.g. the advance fee was paid). The live links
// are completed; when none is left alive (the payment was confirmed after the link's lifetime: the fee window
// and the link end together and the event arrives later) the newest unused one is, so the link reads "paid",
// the sweep never announces it as expired and the funnel counts it. Revoked links stay revoked.
func (s *service) completeByOrder(ctx context.Context, tenantID, orderID uuid.UUID, purpose, outcome string) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		unused, err := s.st.unusedByRef(ctx, tx, refFilter{OrderID: &orderID, Purposes: []string{purpose}}, true)
		if err != nil {
			return err
		}
		var ls []Link
		for _, l := range unused {
			if l.ExpiresAt.After(now) {
				ls = append(ls, l)
			}
		}
		if len(ls) == 0 && len(unused) > 0 {
			// ... unless the fee is already recorded on another link of the order: a second "paid" for the same
			// order must not turn an older attempt that simply ran out into a paid one
			done, err := s.st.completedFor(ctx, tx, orderID, purpose)
			if err != nil {
				return err
			}
			if !done {
				ls = unused[:1] // newest first
			}
		}
		for _, l := range ls {
			if err := s.st.completeLink(ctx, tx, l.ID, nil, now); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, tenantID, EventLinkCompleted, l.ID, linkCompletedData{linkContext: contextOf(l), JTI: l.ID, eventPurpose: purposeOf(l.Purpose), OrderID: &orderID,
				Channel: string(l.Channel), Outcome: outcome, OpenedAt: l.OpenedAt, At: now}); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---------------------------------------------------------------------------------------------------
// Tenant API reads
// ---------------------------------------------------------------------------------------------------

// LinkView is a link as the merchant console sees it.
type LinkView struct {
	ID             uuid.UUID            `json:"id"`
	Kind           LinkKind             `json:"kind"`
	Purpose        LinkPurpose          `json:"purpose"`
	State          string               `json:"state" ts:"LinkState"`
	Channel        contracts.Channel    `json:"channel" ts:"LinkChannel"`
	OrderID        *uuid.UUID           `json:"order_id,omitempty"`
	ParentLinkID   *uuid.UUID           `json:"parent_link_id,omitempty"`
	ContactID      *uuid.UUID           `json:"contact_id,omitempty"`
	Cart           []contracts.CartLine `json:"cart"`
	Source         LinkSource           `json:"source"`
	ReservationRef string               `json:"reservation_ref,omitempty"`
	AmountMinor    *int64               `json:"amount_minor,omitempty"`
	Currency       string               `json:"currency,omitempty"`
	ExpiresAt      time.Time            `json:"expires_at"`
	OpenedAt       *time.Time           `json:"opened_at,omitempty"`
	LastOpenedAt   *time.Time           `json:"last_opened_at,omitempty"`
	OpenCount      int                  `json:"open_count"`
	SubmittedAt    *time.Time           `json:"submitted_at,omitempty"`
	RevokedAt      *time.Time           `json:"revoked_at,omitempty"`
	RevokeReason   string               `json:"revoke_reason,omitempty"`
	Uses           int                  `json:"uses"`
	MaxUses        int                  `json:"max_uses"`
	CreatedBy      string               `json:"created_by"`
	Seeded         bool                 `json:"seeded,omitempty"`
	// Sandbox: a test link from closer's "Try the agent" (also in source.sandbox); excluded from stats.
	Sandbox   bool      `json:"sandbox" ts:"?"`
	CreatedAt time.Time `json:"created_at"`
	// URL is the shareable link; only returned to callers who may manage links (it is a bearer secret).
	URL string `json:"url,omitempty"`
}

func (s *service) view(l Link, cfg Settings, withURL bool) LinkView {
	v := LinkView{ID: l.ID, Kind: l.Kind, Purpose: l.Purpose, State: l.State(s.now()), Channel: l.Channel, OrderID: l.OrderID,
		ParentLinkID: l.ParentLinkID, ContactID: l.ContactID, Cart: nonNilCart(l.Cart), Source: l.Source, ReservationRef: l.ReservationRef,
		AmountMinor: l.AmountMinor, Currency: l.Currency, ExpiresAt: l.ExpiresAt, OpenedAt: l.OpenedAt, LastOpenedAt: l.LastOpenedAt,
		OpenCount: l.OpenCount, SubmittedAt: l.SubmittedAt, RevokedAt: l.RevokedAt, RevokeReason: l.RevokeReason, Uses: l.Uses,
		MaxUses: l.MaxUses, CreatedBy: l.CreatedBy, Seeded: l.Seeded, Sandbox: l.Source.Sandbox, CreatedAt: l.CreatedAt}
	if withURL && (v.State == StateOpen || v.State == StateSubmitted) {
		v.URL = s.linkURL(cfg, s.sign.Token(l.ID, l.TenantID, l.ExpiresAt))
	}
	return v
}

// List pages links for the tenant API.
func (s *service) List(ctx context.Context, tenantID uuid.UUID, f linkFilter, after *linkCursor, limit int) ([]Link, error) {
	if limit <= 0 || limit > maxListLimit {
		limit = 50
	}
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Link, error) {
		return s.st.listLinks(ctx, tx, f, after, s.now(), limit+1)
	})
}

// LinkDetail is one link with its submissions.
type LinkDetail struct {
	LinkView
	Submissions []Submission `json:"submissions"`
	// Consents are the shoppers' agreements to the shop's policies before paying online (BUG-0600), newest first.
	Consents []Consent `json:"consents"`
}

// Get returns one link and its submissions.
func (s *service) Get(ctx context.Context, tenantID, linkID uuid.UUID, withURL bool) (LinkDetail, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return LinkDetail{}, err
	}
	var d LinkDetail
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		l, err := s.st.getLink(ctx, tx, linkID, false)
		if err != nil {
			if errors.Is(err, errLinkNotFound) {
				return apperr.NotFound("link", linkID)
			}
			return err
		}
		d.LinkView = s.view(l, cfg, withURL)
		if d.Submissions, err = s.st.submissionsOfLink(ctx, tx, linkID, maxSubmissions); err != nil {
			return err
		}
		d.Consents, err = s.st.consentsOfLink(ctx, tx, linkID, maxSubmissions)
		return err
	})
	return d, err
}

// Purge deletes dead links older than the cutoff (never links that produced a submission).
func (s *service) Purge(ctx context.Context, tenantID uuid.UUID, olderThanDays int, dryRun bool) (int64, error) {
	if olderThanDays < 0 {
		return 0, apperr.Invalid("invalid input", apperr.Field("older_than_days", "invalid", "must not be negative"))
	}
	var n int64
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		if !dryRun {
			// announce every expiry first: a link the sweep has not reached yet must not vanish before its
			// checkout.link.expired event exists (consumers would never hear of it)
			for {
				k, err := s.expireTx(ctx, tx, tenantID, now, expireBatch)
				if err != nil {
					return err
				}
				if k < expireBatch {
					break
				}
			}
		}
		var err error
		n, err = s.st.purgeDead(ctx, tx, now.Add(-time.Duration(olderThanDays)*24*time.Hour), dryRun)
		return err
	})
	return n, err
}

// ---------------------------------------------------------------------------------------------------
// Stats
// ---------------------------------------------------------------------------------------------------

// Stats is the checkout funnel for a window of the workspace's days (its own zone, BUG-1043).
type Stats struct {
	From        string          `json:"from"`            // date in Timezone, inclusive
	To          string          `json:"to"`              // date in Timezone, inclusive
	Timezone    string          `json:"timezone" ts:"?"` // IANA zone the days are counted in: the workspace's (Asia/Dhaka in Bangladesh)
	Days        int             `json:"days"`
	Funnel      Funnel          `json:"funnel"`
	Rates       Rates           `json:"rates"`
	ByPurpose   []funnelRow     `json:"by_purpose"`
	ByChannel   []funnelRow     `json:"by_channel"`
	Daily       []funnelRow     `json:"daily"`
	Submissions submissionStats `json:"submissions"`
	// MedianMinutesToSubmit is the median time from link creation to submission (checkout links; null when none).
	MedianMinutesToSubmit *float64 `json:"median_minutes_to_submit"`
	ActiveLinks           int64    `json:"active_links"`
	// OnlinePayments counts the pay-first orders created in the window by state (awaiting_payment, paid, failed,
	// cod_fallback, needs_review, cancelled).
	OnlinePayments map[string]int64 `json:"online_payments"`
}

// Funnel counts the checkout (cart) links created in the window.
type Funnel struct {
	Issued    int64 `json:"issued"`
	Opened    int64 `json:"opened"`
	Submitted int64 `json:"submitted"`
	Expired   int64 `json:"expired"`
	Revoked   int64 `json:"revoked"`
}

// Rates are ratios in [0,1] (null when the denominator is zero).
type Rates struct {
	Open       *float64 `json:"open_rate"`       // opened / issued
	Submit     *float64 `json:"submit_rate"`     // submitted / opened
	Conversion *float64 `json:"conversion_rate"` // submitted / issued
}

func ratio(n, d int64) *float64 {
	if d <= 0 {
		return nil
	}
	v := float64(n) / float64(d)
	return &v
}

// Stats is the link funnel of the last `days` days of the workspace's zone (today included; D-024, BUG-1043).
// Sandbox (test) links count only with includeSandbox.
func (s *service) Stats(ctx context.Context, tenantID uuid.UUID, days int, includeSandbox bool) (Stats, error) {
	if days <= 0 {
		days = 30
	}
	if days > 366 {
		days = 366
	}
	zone, loc, zerr := contracts.WorkspaceZone(ctx, s.d.Ports, tenantID)
	if zerr != nil && ports.Has[contracts.Workspace](s.d.Ports) { // still answered, in Dhaka days, and Timezone says so
		s.d.Log.Warn("checkout: workspace time zone unavailable; stats in Dhaka days", "tenant_id", tenantID, "err", zerr)
	}
	now := s.now()
	today := clock.StartOfDayIn(now, loc)
	from := today.AddDate(0, 0, -(days - 1))
	to := today.AddDate(0, 0, 1)
	funnelPurposes := []string{PurposeCheckout, PurposeLiveCheckout}
	out := Stats{From: clock.DateIn(from, loc), To: clock.DateIn(today, loc), Timezone: zone, Days: days}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if out.ByPurpose, err = s.st.funnelBy(ctx, tx, "purpose", from, to, now, nil, includeSandbox); err != nil {
			return err
		}
		if out.ByChannel, err = s.st.funnelBy(ctx, tx, "channel", from, to, now, funnelPurposes, includeSandbox); err != nil {
			return err
		}
		daily, err := s.st.funnelBy(ctx, tx, "(created_at AT TIME ZONE $6::text)::date::text", from, to, now, funnelPurposes, includeSandbox, zone)
		if err != nil {
			return err
		}
		out.Daily = fillDays(daily, from, days)
		if out.Submissions, err = s.st.submissionStats(ctx, tx, from, to, includeSandbox); err != nil {
			return err
		}
		if out.MedianMinutesToSubmit, err = s.st.medianMinutesToSubmit(ctx, tx, from, to, includeSandbox); err != nil {
			return err
		}
		if out.OnlinePayments, err = s.st.onlineStateCounts(ctx, tx, from, to); err != nil {
			return err
		}
		out.ActiveLinks, _, err = s.st.liveCounts(ctx, tx, now)
		return err
	})
	if err != nil {
		return Stats{}, err
	}
	for _, r := range out.ByChannel { // channel rows are already restricted to checkout purposes
		out.Funnel.Issued += r.Issued
		out.Funnel.Opened += r.Opened
		out.Funnel.Submitted += r.Submitted
		out.Funnel.Expired += r.Expired
		out.Funnel.Revoked += r.Revoked
	}
	out.Rates = Rates{Open: ratio(out.Funnel.Opened, out.Funnel.Issued), Submit: ratio(out.Funnel.Submitted, out.Funnel.Opened),
		Conversion: ratio(out.Funnel.Submitted, out.Funnel.Issued)}
	return out, nil
}

// fillDays returns one row per day of the window (from is a midnight of the workspace's zone), zero rows included, so
// charts need no gap logic.
func fillDays(rows []funnelRow, from time.Time, days int) []funnelRow {
	by := make(map[string]funnelRow, len(rows))
	for _, r := range rows {
		by[r.Key] = r
	}
	out := make([]funnelRow, 0, days)
	for i := 0; i < days; i++ {
		k := from.AddDate(0, 0, i).Format("2006-01-02") // AddDate keeps local midnight across daylight saving
		r, ok := by[k]
		if !ok {
			r = funnelRow{Key: k}
		}
		out = append(out, r)
	}
	return out
}

// newSigner is the link signer of checkout's key domain (platform/linktoken, D-056): a play or try token never opens a checkout link.
func newSigner(secret string, previous ...string) *linktoken.Signer {
	return linktoken.NewSigner("checkout", secret, previous...)
}
