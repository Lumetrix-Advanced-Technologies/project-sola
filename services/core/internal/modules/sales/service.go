package sales

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

type service struct {
	d  *module.Deps
	st store

	created     *prometheus.CounterVec
	transitions *prometheus.CounterVec
	autoCancel  *prometheus.CounterVec

	// beforeAutoCancel is a test seam (export_test.go): it runs after an
	// automatic cancellation (stale sweep, advance-fee expiry) chose an order
	// and before it is cancelled, so tests can interleave a concurrent change.
	beforeAutoCancel func(orderID uuid.UUID)
}

func (s *service) hookBeforeAutoCancel(id uuid.UUID) {
	if s.beforeAutoCancel != nil {
		s.beforeAutoCancel(id)
	}
}

func newService(d *module.Deps) *service {
	return &service{
		d:           d,
		created:     d.Metrics.Counter(ModuleID, "orders_created_total", "Orders created by channel", "channel"),
		transitions: d.Metrics.Counter(ModuleID, "order_transitions_total", "Order status transitions by target status", "to", "forced"),
		autoCancel:  d.Metrics.Counter(ModuleID, "stale_orders_cancelled_total", "Orders cancelled by the stale-order sweep", "kind"),
	}
}

func (s *service) now() time.Time { return s.d.Clock.Now() }

// --- ports (resolved lazily at call time) ----------------------------------------

func (s *service) catalog() (contracts.Catalog, error) {
	c, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("catalog_unavailable", "the product catalog (owlERP Stock) is not available")
	}
	return c, nil
}

func (s *service) inventory() (contracts.Inventory, error) {
	inv, err := ports.Get[contracts.Inventory](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("inventory_unavailable", "stock reservations (owlERP Stock) are not available")
	}
	return inv, nil
}

// branches is optional: without stock's port every order belongs to the workspace's default branch
// (contracts.DefaultBranchID) and an explicit branch_id is taken as given.
func (s *service) branches() (contracts.Branches, bool) {
	b, err := ports.Get[contracts.Branches](s.d.Ports)
	return b, err == nil
}

// resolveBranch returns the branch an order is written under: the explicit one (400 unknown, 422 archived) or the
// workspace's default branch (public beta, track B1).
func (s *service) resolveBranch(ctx context.Context, tenantID uuid.UUID, id *uuid.UUID) (contracts.Branch, error) {
	br, ok := s.branches()
	if !ok {
		if id != nil {
			return contracts.Branch{ID: *id}, nil
		}
		return contracts.Branch{ID: contracts.DefaultBranchID(tenantID), IsDefault: true}, nil
	}
	if id == nil {
		return br.DefaultBranch(ctx, tenantID)
	}
	b, err := br.GetBranch(ctx, tenantID, *id)
	if err != nil {
		if apperr.IsNotFound(err) {
			return b, fieldErr("branch_id", "not_found", "branch not found")
		}
		return b, err
	}
	if b.ArchivedAt != nil {
		return b, contracts.ErrBranchArchived.WithMeta("field", "branch_id")
	}
	return b, nil
}

// shipFromBranch points lines that name no warehouse at the branch's default warehouse. Only for a branch other than
// the default one: default-branch orders keep stock's own fallback (the default warehouse first, then any
// warehouse that can serve the line, then a split), which is what single-outlet workspaces have always had.
func shipFromBranch(lines []lineRequest, b contracts.Branch) {
	if b.IsDefault || b.DefaultWarehouseID == nil {
		return
	}
	for i := range lines {
		if lines[i].WarehouseID == nil {
			wid := *b.DefaultWarehouseID
			lines[i].WarehouseID = &wid
		}
	}
}

// contacts is optional: without crm, orders keep their customer snapshot only.
func (s *service) contacts() (contracts.Contacts, bool) {
	c, err := ports.Get[contracts.Contacts](s.d.Ports)
	return c, err == nil
}

// vouchers is optional (owletly play is not a sales dependency).
func (s *service) vouchers(ctx context.Context, tenantID uuid.UUID) (contracts.Vouchers, error) {
	if !s.d.Flags.Enabled(ctx, tenantID, FlagVouchers) {
		return nil, errVouchersOff.WithMessage("vouchers are switched off for this workspace (flag %s)", FlagVouchers)
	}
	v, err := ports.Get[contracts.Vouchers](s.d.Ports)
	if err != nil {
		return nil, errVouchersOff.WithMessage("voucher codes need owlKEEPER Play, which is not installed")
	}
	return v, nil
}

// unitCoster is an optional extension of contracts.Catalog: when the stock
// module's catalog implements it, sales snapshots unit cost on each line at
// confirmation (pulse / margin reporting). Reported as a platform request.
type unitCoster interface {
	UnitCost(ctx context.Context, tenantID, productID uuid.UUID) (money.Amount, error)
}

// --- create ---------------------------------------------------------------------------

// createInput is the unified create request (HTTP and port).
type createInput struct {
	IdempotencyKey   string
	Channel          contracts.Channel
	ContactID        *uuid.UUID
	Customer         contracts.Customer
	ShippingAddress  contracts.Address
	Lines            []lineRequest
	Currency         string
	DeliveryOverride *int64
	ManualDiscount   int64
	PaymentMethod    string
	PrepaidMinor     int64
	Notes            string
	Source           Source
	VoucherCode      string
	ReservationRef   string
	Submit           bool
	// DeliveryMethod is "" / ship or pickup (merchant shipping with pickup on, BUG-0490); normalize resolves it into
	// pickup.
	DeliveryMethod string
	pickup         bool
	// BranchID is the branch the order is taken for; nil = the workspace's default branch (beta B1).
	BranchID *uuid.UUID
	// AllowNegative: a counter sale (channel pos with Source.POSSaleID) reserved past the stock on hand (B3); normalize
	// clears it on every other order.
	AllowNegative bool
	// PricedAt: a counter sale (channel pos with Source.POSSaleID) priced at the instant the till sold it (B4: an
	// offline sale replayed later; pos bounds it by the sale's session); normalize clears it on every other order.
	PricedAt *time.Time

	seed *seedMeta // demo data only
}

// counterPriceMaxAge is how far back a counter sale may be priced (CreateOrderInput.PricedAt): pos's
// max_offline_hours is at most 720 h, so this only catches a caller that does not bound it.
const counterPriceMaxAge = 30 * 24 * time.Hour

// pricedAt is the instant an order is priced at: now, or a counter sale's PricedAt when it is before now and not older
// than counterPriceMaxAge. create and quote price alike (a quote is the order as create would price it: pos compares a
// back-dated sale's price then and now through QuoteOrder, BUG-1343).
func (in createInput) pricedAt(now time.Time) time.Time {
	if in.PricedAt != nil && in.PricedAt.Before(now) && !in.PricedAt.Before(now.Add(-counterPriceMaxAge)) {
		return *in.PricedAt
	}
	return now
}

// normalize cleans and validates the input for the workspace (cfg: its delivery model decides how a phone is read, the
// country of an address that names none, and whether pickup exists).
func (in *createInput) normalize(cfg Settings) error {
	if err := cfg.delivery.unread; err != nil { // how to read the phone and the address is not known (BUG-0490)
		return err
	}
	if in.Channel == "" {
		in.Channel = contracts.ChannelManual
	}
	if !in.Channel.Valid() {
		return fieldErr("channel", "invalid", fmt.Sprintf("unknown channel %q", in.Channel))
	}
	if in.Channel == contracts.ChannelMarketplace { // only Orders.ImportOrder records channel orders (marketplace.go)
		return fieldErr("channel", "import_only", "marketplace orders are imported by Owletly connect")
	}
	in.Source.Marketplace = nil
	if in.Channel != contracts.ChannelPOS {
		in.Source.POSSaleID = nil
	}
	if in.Source.POSSaleID == nil {
		in.AllowNegative = false
		in.PricedAt = nil
	} else { // a counter sale (B3): handed over at the counter, never charged for delivery
		zero := int64(0)
		in.DeliveryOverride = &zero
	}
	in.Customer.Name = cleanText(in.Customer.Name, 200)
	in.Customer.Email = cleanText(in.Customer.Email, 200)
	in.ShippingAddress = normAddressFor(cfg, in.ShippingAddress)
	if p := strings.TrimSpace(in.Customer.Phone); p != "" {
		e164, err := normPhoneFor(cfg, in.ShippingAddress.Country, p, "customer.phone")
		if err != nil {
			return err
		}
		in.Customer.Phone = e164
	}
	pickup, err := pickupRequested(cfg, in.DeliveryMethod, "delivery_method")
	if err != nil {
		return err
	}
	in.pickup = pickup
	in.Notes = cleanText(in.Notes, 2000)
	in.IdempotencyKey = cleanText(in.IdempotencyKey, 200)
	in.ReservationRef = cleanText(in.ReservationRef, 200)
	in.VoucherCode = cleanText(in.VoucherCode, 64)
	if in.ManualDiscount < 0 {
		return fieldErr("discount_minor", "out_of_range", "discount must not be negative")
	}
	if in.PrepaidMinor < 0 {
		return fieldErr("prepaid_minor", "out_of_range", "prepaid amount must not be negative")
	}
	if in.DeliveryOverride != nil && *in.DeliveryOverride < 0 {
		return fieldErr("delivery_charge_override_minor", "out_of_range", "delivery charge must not be negative")
	}
	return nil
}

// resolveCustomer links/creates the crm contact and fills missing snapshot fields (a contact's default address naming no
// country is in the workspace's own, cfg; BUG-0490).
func (s *service) resolveCustomer(ctx context.Context, tenantID uuid.UUID, cfg Settings, in *createInput) error {
	crm, ok := s.contacts()
	if !ok {
		return nil
	}
	if in.ContactID != nil {
		c, err := crm.GetContact(ctx, tenantID, *in.ContactID)
		if err != nil {
			if apperr.IsNotFound(err) {
				return apperr.Invalid("unknown contact", apperr.Field("contact_id", "not_found", "contact not found"))
			}
			return err
		}
		if in.Customer.Name == "" {
			in.Customer.Name = c.Name
		}
		if in.Customer.Phone == "" {
			in.Customer.Phone = c.Phone
		}
		if in.Customer.Email == "" {
			in.Customer.Email = c.Email
		}
		if in.ShippingAddress.IsZero() && c.DefaultAddress != nil {
			in.ShippingAddress = normAddressFor(cfg, *c.DefaultAddress)
		}
		return nil
	}
	if !strings.HasPrefix(in.Customer.Phone, "+880") {
		// no phone, or an international one (outside Bangladesh, BUG-0490): crm keys contacts by a Bangladeshi mobile
		// (contracts.NormalizePhone), so the order keeps the customer snapshot only
		return nil
	}
	var addr *contracts.Address
	if !in.ShippingAddress.IsZero() {
		a := in.ShippingAddress
		addr = &a
	}
	c, err := crm.UpsertByPhone(ctx, tenantID, contracts.UpsertContactInput{Phone: in.Customer.Phone, Name: in.Customer.Name,
		Email: in.Customer.Email, Address: addr, Source: in.Channel})
	if err != nil {
		s.d.Log.Warn("sales: contact upsert failed; order keeps the customer snapshot only", "err", err)
		return nil
	}
	in.ContactID = &c.ID
	if in.Customer.Name == "" {
		in.Customer.Name = c.Name
	}
	return nil
}

func (s *service) create(ctx context.Context, tenantID uuid.UUID, in createInput) (Order, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Order{}, err
	}
	if err := in.normalize(cfg); err != nil {
		return Order{}, err
	}
	if in.IdempotencyKey != "" {
		if o, ok, err := s.byIdempotencyKey(ctx, tenantID, in.IdempotencyKey); err != nil || ok {
			return o, err
		}
	}
	// the branch first (B2): a refused order must change nothing, and resolveCustomer creates or updates a crm contact
	branch, err := s.resolveBranch(ctx, tenantID, in.BranchID)
	if err != nil {
		return Order{}, err
	}
	if err := httpx.BranchScopeFrom(ctx).Check(branch.ID); err != nil { // an order is taken for one of the caller's branches
		return Order{}, err
	}
	if err := s.resolveCustomer(ctx, tenantID, cfg, &in); err != nil {
		return Order{}, err
	}
	shipFromBranch(in.Lines, branch)
	now := s.now()
	if in.seed != nil {
		now = in.seed.CreatedAt
	}
	// a counter sale priced as the till sold it: never ahead of now, never further back than counterPriceMaxAge (pos
	// bounds it tighter by its max_offline_hours; an older instant is priced now)
	pricedAt := in.pricedAt(now)
	p, err := s.price(ctx, tenantID, cfg, priceRequest{Currency: in.Currency, Lines: in.Lines, ManualDiscount: in.ManualDiscount,
		DeliveryOverride: in.DeliveryOverride, District: in.ShippingAddress.District, Pickup: in.pickup, VoucherCode: in.VoucherCode,
		ContactID: in.ContactID, Paid: in.PrepaidMinor, At: pricedAt, Branch: pricingBranch(in.Channel, branch.ID)})
	if err != nil {
		return Order{}, err
	}
	if in.PrepaidMinor > p.Total && p.Total > 0 {
		return Order{}, fieldErr("prepaid_minor", "exceeds_total", "prepaid amount exceeds the order total")
	}
	o := Order{ID: ids.New(), Status: contracts.StatusDraft, Channel: in.Channel, BranchID: branch.ID, ContactID: in.ContactID, Customer: in.Customer,
		ShippingAddress: in.ShippingAddress, PaymentProvider: normPaymentProvider(in.PaymentMethod), Notes: in.Notes,
		Source: in.Source, ReservationStatus: ResNone, DeliveryChargeOverrideMinor: in.DeliveryOverride,
		CreatedAt: now, UpdatedAt: now, Version: 1, idempotencyKey: in.IdempotencyKey}
	if in.seed != nil {
		o.ID, o.Seeded = in.seed.ID, true
	}
	applyPricing(&o, p)
	o.PaidMinor, o.AdvancePaidMinor = in.PrepaidMinor, in.PrepaidMinor
	o.PaymentMethod = derivePaymentMethod(in.PaymentMethod, o.PaidMinor, o.TotalMinor)
	if in.ReservationRef != "" {
		o.ReservationRef, o.ReservationStatus = in.ReservationRef, ResAdopted
	}
	o.allowNegative = in.AllowNegative
	// a first-party order is consented when the workspace is opted in as it is taken (beta D5; asked before the
	// transaction: closer reads its flag and the owner's consent row in closer.training_consents)
	if contracts.OrderProvenance(o.Channel, o.Source.contract()) == contracts.ProvenanceOwletly {
		o.trainingOptIn = s.trainingOptIn(ctx, tenantID)
	}
	o.finalize()

	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		if in.IdempotencyKey != "" { // re-check inside the tx (a concurrent create may have won)
			if _, taken, err := s.st.getOrderByIdempotencyKey(tctx, tx, in.IdempotencyKey); err != nil || taken {
				if err == nil {
					err = errIdempotencyTaken
				}
				return err
			}
		}
		year := clock.InDhaka(now).Year()
		n, err := s.st.allocNumber(tctx, tx, tenantID, seriesName(cfg.OrderPrefix, year), now)
		if err != nil {
			return err
		}
		o.Number = formatNumber(seriesName(cfg.OrderPrefix, year), n, cfg.NumberDigits)
		if err := s.st.insertOrder(tctx, tx, tenantID, &o); err != nil {
			return err
		}
		if err := s.st.replaceLines(tctx, tx, tenantID, o.ID, o.Lines, now); err != nil {
			return err
		}
		if in.PrepaidMinor > 0 {
			if _, err := s.st.insertPayment(tctx, tx, tenantID, paymentRow{OrderID: o.ID, Kind: "prepaid",
				DedupeKey: "prepaid:" + o.ID.String(), Method: o.PaymentProvider, AmountMinor: in.PrepaidMinor,
				Currency: o.Currency, ReceivedAt: now}, now); err != nil {
				return err
			}
		}
		actor := audit.ActorFrom(ctx)
		h := StatusChange{ID: ids.New(), ToStatus: contracts.StatusDraft, Reason: "created", ActorType: actor.Type,
			ActorID: actor.ID, ActorName: actor.Name, At: now}
		if err := s.st.insertHistory(tctx, tx, tenantID, o.ID, h); err != nil {
			return err
		}
		o.History = []StatusChange{h}
		if in.seed == nil || in.seed.EmitEvents {
			if err := s.publishOrderEvent(tctx, tx, tenantID, EventOrderCreated, &o, nil, "created", actor, now, nil); err != nil {
				return err
			}
		}
		if err := s.d.Audit.Record(tctx, tx, audit.Entry{Action: "sales.order.created", Resource: "sales.order",
			ResourceID: o.ID.String(), After: auditOrder(o), At: now}); err != nil {
			return err
		}
		if err := s.scheduleSweep(tctx, tx, tenantID); err != nil {
			return err
		}
		if in.Submit {
			return s.confirmTx(tctx, tx, tenantID, cfg, &o, "submitted", actor, confirmJustPriced, nil)
		}
		return nil
	})
	if errors.Is(err, errIdempotencyTaken) {
		if existing, ok, err2 := s.byIdempotencyKey(ctx, tenantID, in.IdempotencyKey); err2 == nil && ok {
			return existing, nil
		}
		return Order{}, apperr.Conflict("idempotency_conflict", "an order with this idempotency key is being created")
	}
	if err != nil {
		return Order{}, err
	}
	s.created.WithLabelValues(string(o.Channel)).Inc()
	return o, nil
}

func (s *service) byIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (Order, bool, error) {
	var o Order
	var ok bool
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		o, ok, err = s.st.getOrderByIdempotencyKey(ctx, tx, key)
		if err != nil || !ok {
			return err
		}
		return s.loadDetails(ctx, tx, &o, true)
	})
	return o, ok, err
}

// quote prices an order without saving anything.
func (s *service) quote(ctx context.Context, tenantID uuid.UUID, in createInput) (Order, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Order{}, err
	}
	if err := in.normalize(cfg); err != nil {
		return Order{}, err
	}
	now := s.now()
	// the branch the order would be taken for, refused as create refuses it (B2; review fix of B7: a CTG manager's quote
	// without branch_id was priced at MAIN, showing MAIN's branch prices and promotions); a counter or branch order is
	// priced there, as create prices it (B7)
	branch, err := s.resolveBranch(ctx, tenantID, in.BranchID)
	if err != nil {
		return Order{}, err
	}
	if err := httpx.BranchScopeFrom(ctx).Check(branch.ID); err != nil {
		return Order{}, err
	}
	at := pricingBranch(in.Channel, branch.ID)
	p, err := s.price(ctx, tenantID, cfg, priceRequest{Currency: in.Currency, Lines: in.Lines, ManualDiscount: in.ManualDiscount,
		DeliveryOverride: in.DeliveryOverride, District: in.ShippingAddress.District, Pickup: in.pickup, VoucherCode: in.VoucherCode,
		ContactID: in.ContactID, Paid: in.PrepaidMinor, At: in.pricedAt(now), Branch: at})
	if err != nil {
		return Order{}, err
	}
	o := Order{Status: contracts.StatusDraft, Channel: in.Channel, ContactID: in.ContactID, Customer: in.Customer,
		ShippingAddress: in.ShippingAddress, Source: in.Source, ReservationStatus: ResNone,
		DeliveryChargeOverrideMinor: in.DeliveryOverride, CreatedAt: now, UpdatedAt: now}
	applyPricing(&o, p)
	o.PaidMinor = in.PrepaidMinor
	o.PaymentMethod = derivePaymentMethod(in.PaymentMethod, o.PaidMinor, o.TotalMinor)
	o.finalize()
	return o, nil
}

// --- reads ------------------------------------------------------------------------------

func (s *service) loadDetails(ctx context.Context, tx pgx.Tx, o *Order, history bool) error {
	lines, err := s.st.linesOf(ctx, tx, []uuid.UUID{o.ID})
	if err != nil {
		return err
	}
	o.Lines = lines[o.ID]
	if history {
		if o.History, err = s.st.historyOf(ctx, tx, o.ID); err != nil {
			return err
		}
	}
	o.finalize()
	return nil
}

func (s *service) get(ctx context.Context, tenantID, id uuid.UUID) (Order, error) {
	var o Order
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if o, err = s.st.getOrder(ctx, tx, id, false); err != nil {
			return err
		}
		return s.loadDetails(ctx, tx, &o, true)
	})
	return o, err
}

func (s *service) getByNumber(ctx context.Context, tenantID uuid.UUID, number string) (Order, error) {
	var o Order
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if o, err = s.st.getOrderByNumber(ctx, tx, number); err != nil {
			return err
		}
		return s.loadDetails(ctx, tx, &o, false)
	})
	return o, err
}

func (s *service) list(ctx context.Context, tenantID uuid.UUID, f orderFilter) ([]Order, error) {
	var err error
	if f.BranchIDs, err = httpx.BranchScopeFrom(ctx).Narrow(f.BranchID); err != nil { // B2: the caller's branches
		return nil, err
	}
	if q := strings.TrimSpace(f.Q); q != "" && f.QPhone == "" && strings.ContainsAny(q, "0123456789") {
		// a phone typed as the workspace reads it (outside Bangladesh: E.164 in its own country, BUG-0490); Bangladesh, and
		// a workspace whose model cannot be read, search as before (the store reads q as a Bangladeshi mobile)
		if cfg, err := s.settings(ctx, tenantID); err == nil && cfg.delivery.unread == nil && cfg.delivery.international() {
			if p, err := normPhoneFor(cfg, "", q, "q"); err == nil {
				f.QPhone = p
			}
		}
	}
	var out []Order
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if out, err = s.st.listOrders(ctx, tx, f); err != nil {
			return err
		}
		oids := make([]uuid.UUID, len(out))
		for i := range out {
			oids[i] = out[i].ID
		}
		lines, err := s.st.linesOf(ctx, tx, oids)
		if err != nil {
			return err
		}
		for i := range out {
			out[i].Lines = lines[out[i].ID]
			out[i].finalize()
		}
		return nil
	})
	return out, err
}
