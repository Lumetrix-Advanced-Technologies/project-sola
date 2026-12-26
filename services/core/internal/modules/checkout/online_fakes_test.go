package checkout_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// --- orders: the additive payment methods ------------------------------------------------------------------------

type recordCall struct {
	OrderID uuid.UUID
	P       contracts.OrderPayment
}

func (o *fakeOrders) RecordPayment(_ context.Context, _ uuid.UUID, id uuid.UUID, p contracts.OrderPayment) (contracts.OrderSnapshot, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	s, ok := o.orders[id]
	if !ok {
		return contracts.OrderSnapshot{}, contracts.ErrOrderNotFound
	}
	if o.payKeys == nil {
		o.payKeys = map[string]bool{}
	}
	if !o.payKeys[p.DedupeKey] {
		o.payKeys[p.DedupeKey] = true
		o.recorded = append(o.recorded, recordCall{id, p})
		paid := s.Totals.Paid.Minor + p.Amount.Minor
		if p.Kind == contracts.OrderPaymentRefund {
			paid = s.Totals.Paid.Minor - p.Amount.Minor
		}
		s.Totals.Paid = money.BDT(paid)
		s.Totals.Due = money.BDT(max(s.Totals.Total.Minor-paid, 0))
	}
	return *s, nil
}

func (o *fakeOrders) SetPaymentMethod(_ context.Context, _ uuid.UUID, id uuid.UUID, method, _ string) (contracts.OrderSnapshot, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	s, ok := o.orders[id]
	if !ok {
		return contracts.OrderSnapshot{}, contracts.ErrOrderNotFound
	}
	if s.Status != contracts.StatusDraft {
		return *s, apperr.Unprocessable("order_not_draft", "only drafts")
	}
	s.PaymentMethod = method
	return *s, nil
}

func (o *fakeOrders) recordedFor(id uuid.UUID) []contracts.OrderPayment {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []contracts.OrderPayment
	for _, r := range o.recorded {
		if r.OrderID == id {
			out = append(out, r.P)
		}
	}
	return out
}

func (o *fakeOrders) order(id uuid.UUID) contracts.OrderSnapshot {
	o.mu.Lock()
	defer o.mu.Unlock()
	return *o.orders[id]
}

// --- inventory ---------------------------------------------------------------------------------------------------

type fakeHold struct {
	Ref    string
	Lines  []contracts.ReserveLine
	TTL    time.Duration
	Status string
}

type fakeInventory struct {
	contracts.Inventory
	mu       sync.Mutex
	holds    map[string]*fakeHold
	reserves []fakeHold // every Reserve call that held stock
	short    bool       // every new hold fails with insufficient stock
}

func newFakeInventory() *fakeInventory { return &fakeInventory{holds: map[string]*fakeHold{}} }

func (f *fakeInventory) Reserve(_ context.Context, _ uuid.UUID, req contracts.ReserveRequest) (contracts.Reservation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if h, ok := f.holds[req.Ref]; ok && h.Status == contracts.ReservationActive {
		return f.reservation(h), nil
	}
	if f.short {
		return contracts.Reservation{}, contracts.ErrInsufficientStock
	}
	h := &fakeHold{Ref: req.Ref, Lines: req.Lines, TTL: req.TTL, Status: contracts.ReservationActive}
	f.holds[req.Ref] = h
	f.reserves = append(f.reserves, *h)
	return f.reservation(h), nil
}

func (f *fakeInventory) reservation(h *fakeHold) contracts.Reservation {
	r := contracts.Reservation{ID: uuid.NewSHA1(uuid.Nil, []byte(h.Ref)), Ref: h.Ref, Status: h.Status}
	wh := uuid.NewSHA1(uuid.Nil, []byte("wh"))
	for _, l := range h.Lines {
		r.Lines = append(r.Lines, contracts.ReservedLine{ProductID: l.ProductID, WarehouseID: wh, Qty: l.Qty})
	}
	return r
}

func (f *fakeInventory) Release(_ context.Context, _ uuid.UUID, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if h, ok := f.holds[ref]; ok && h.Status == contracts.ReservationActive {
		h.Status = contracts.ReservationReleased
	}
	return nil
}

func (f *fakeInventory) GetReservation(_ context.Context, _ uuid.UUID, ref string) (contracts.Reservation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.holds[ref]
	if !ok {
		return contracts.Reservation{}, contracts.ErrReservationNotFound
	}
	return f.reservation(h), nil
}

func (f *fakeInventory) hold(ref string) fakeHold {
	f.mu.Lock()
	defer f.mu.Unlock()
	if h, ok := f.holds[ref]; ok {
		return *h
	}
	return fakeHold{}
}

// --- workspace ---------------------------------------------------------------------------------------------------

type fakeWorkspace struct {
	contracts.Workspace
	country string
	name    string // the workspace's (business owner's) name; "" as before
}

func (w *fakeWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	p := countrypack.For(w.country)
	return contracts.WorkspaceProfile{TenantID: tenantID, Name: w.name, Country: p.Country, Currency: p.Currency, Pack: p,
		Status: contracts.WorkspaceActive}, nil
}

// --- shipping (sales' contracts.Shipping) -----------------------------------------------------------------------

type fakeShipping struct {
	mu  sync.Mutex
	pol contracts.ShippingPolicy
	err error // sales cannot say (e.g. 503 workspace_unavailable)
}

func (f *fakeShipping) ShippingPolicy(_ context.Context, _ uuid.UUID) (contracts.ShippingPolicy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return contracts.ShippingPolicy{}, f.err
	}
	return f.pol, nil
}

// --- payments ----------------------------------------------------------------------------------------------------

type fakePayments struct {
	contracts.Payments
	mu        sync.Mutex
	providers []contracts.PaymentProviderStatus
	attempts  map[uuid.UUID]*contracts.PaymentAttempt
	byKey     map[string]uuid.UUID
	requests  []contracts.PaymentRequest
	cancels   []uuid.UUID
	failNext  error // returned by the next CreatePayment
	down      error // returned by GetAttempt and CancelAttempt while set (payments not answering)
}

func newFakePayments(providers ...contracts.PaymentProviderStatus) *fakePayments {
	if len(providers) == 0 {
		providers = []contracts.PaymentProviderStatus{bkashReady()}
	}
	return &fakePayments{providers: providers, attempts: map[uuid.UUID]*contracts.PaymentAttempt{}, byKey: map[string]uuid.UUID{}}
}

func bkashReady() contracts.PaymentProviderStatus {
	return contracts.PaymentProviderStatus{Name: "bkash", Available: true, Enabled: true, Ready: true, Default: true,
		Mode: contracts.PaymentModeSimulator, Methods: []string{"bkash"}}
}

func stripeStatus(available, ready bool) contracts.PaymentProviderStatus {
	return contracts.PaymentProviderStatus{Name: "stripe", Available: available, Enabled: true, Ready: ready, Default: available,
		Mode: contracts.PaymentModeTest, Methods: []string{"card"}}
}

func (f *fakePayments) setProviders(ps ...contracts.PaymentProviderStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.providers = ps
}

func (f *fakePayments) ListProviders(context.Context, uuid.UUID) ([]contracts.PaymentProviderStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]contracts.PaymentProviderStatus{}, f.providers...), nil
}

func (f *fakePayments) CreatePayment(_ context.Context, _ uuid.UUID, in contracts.PaymentRequest) (contracts.PaymentAttempt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id, ok := f.byKey[in.IdempotencyKey]; ok {
		return *f.attempts[id], nil
	}
	if err := f.failNext; err != nil {
		f.failNext = nil
		return contracts.PaymentAttempt{}, err
	}
	f.requests = append(f.requests, in)
	exp := time.Now().Add(30 * time.Minute)
	n := 0
	for _, a := range f.attempts {
		if a.RefID == in.RefID {
			n++
		}
	}
	a := &contracts.PaymentAttempt{ID: uuid.New(), Status: contracts.PaymentRequiresAction, Provider: in.Provider, Mode: contracts.PaymentModeSimulator,
		Purpose: in.Purpose, RefType: in.RefType, RefID: in.RefID, Amount: in.Amount, AmountRefunded: money.Zero(in.Amount.Currency),
		AmountCaptured: money.Zero(in.Amount.Currency), Number: n + 1, ExpiresAt: &exp, CreatedAt: time.Now(),
		NextAction: contracts.PaymentNextAction{Type: contracts.PaymentNextRedirect}}
	a.NextAction.URL = fmt.Sprintf("https://pay.test/sim/%s", a.ID)
	f.attempts[a.ID] = a
	f.byKey[in.IdempotencyKey] = a.ID
	return *a, nil
}

// attempt is attempt id, for a caller holding f.mu (f.down while payments is down).
func (f *fakePayments) attempt(id uuid.UUID) (*contracts.PaymentAttempt, error) {
	if f.down != nil {
		return nil, f.down
	}
	a, ok := f.attempts[id]
	if !ok {
		return nil, contracts.ErrPaymentAttemptNotFound
	}
	return a, nil
}

func (f *fakePayments) GetAttempt(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.PaymentAttempt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, err := f.attempt(id)
	if err != nil {
		return contracts.PaymentAttempt{}, err
	}
	return *a, nil
}

func (f *fakePayments) CancelAttempt(_ context.Context, _ uuid.UUID, id uuid.UUID, _ string) (contracts.PaymentAttempt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, err := f.attempt(id)
	if err != nil {
		return contracts.PaymentAttempt{}, err
	}
	f.cancels = append(f.cancels, id)
	if contracts.PaymentStatusPaid(a.Status) || contracts.PaymentStatusFinal(a.Status) {
		return *a, contracts.ErrPaymentNotCancellable
	}
	a.Status = contracts.PaymentCancelled
	return *a, nil
}

// settle moves an attempt to status and returns the event payments would publish.
func (f *fakePayments) settle(id uuid.UUID, status string) contracts.PaymentEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.attempts[id]
	a.Status = status
	if status == contracts.PaymentCaptured {
		a.AmountCaptured = a.Amount
	} else {
		a.FailureCode = ""
	}
	return contracts.PaymentEvent{AttemptID: a.ID, Number: a.Number, Purpose: a.Purpose, RefType: a.RefType, RefID: a.RefID, Provider: a.Provider,
		Mode: a.Mode, Status: a.Status, Amount: a.Amount, AmountCaptured: a.AmountCaptured, AmountRefunded: a.AmountRefunded}
}

func (f *fakePayments) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakePayments) lastRequest() contracts.PaymentRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[len(f.requests)-1]
}

// attemptOf extracts the attempt id from a fake hosted-page URL.
func attemptOf(url string) uuid.UUID {
	id, _ := uuid.Parse(url[strings.LastIndex(url, "/")+1:])
	return id
}

var _ = qty.Int
