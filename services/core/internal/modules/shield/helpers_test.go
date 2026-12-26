package shield_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/telephony"
	"github.com/patihash/owletly/core/internal/integrations/wallet"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// --- fakes (embed the port interfaces so providers adding methods never break this build) -------

type fakeOrders struct {
	contracts.Orders
	mu          sync.Mutex
	orders      map[uuid.UUID]*contracts.OrderSnapshot
	transitions []string // "<order>:<to>:<reason>"
	addresses   map[uuid.UUID]contracts.Address
	byContact   map[uuid.UUID][]uuid.UUID
	onAttach    func() // runs once as the next AttachTracking starts: inside the booking's transaction
}

func newFakeOrders() *fakeOrders {
	return &fakeOrders{orders: map[uuid.UUID]*contracts.OrderSnapshot{}, addresses: map[uuid.UUID]contracts.Address{},
		byContact: map[uuid.UUID][]uuid.UUID{}}
}

func (f *fakeOrders) put(o contracts.OrderSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := o
	f.orders[o.ID] = &c
	if o.ContactID != nil {
		f.byContact[*o.ContactID] = append(f.byContact[*o.ContactID], o.ID)
	}
}

// drop forgets an order, as if sales no longer held it.
func (f *fakeOrders) drop(id uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.orders, id)
}

// GetOrder applies the caller's branch scope as sales does (403 branch_forbidden for another branch's order).
func (f *fakeOrders) GetOrder(ctx context.Context, _ uuid.UUID, id uuid.UUID) (contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[id]
	if !ok {
		return contracts.OrderSnapshot{}, contracts.ErrOrderNotFound
	}
	return *o, httpx.BranchScopeFrom(ctx).Check(o.BranchID)
}

func (f *fakeOrders) Transition(_ context.Context, _ uuid.UUID, id uuid.UUID, to contracts.OrderStatus, reason string) (contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[id]
	if !ok {
		return contracts.OrderSnapshot{}, contracts.ErrOrderNotFound
	}
	if o.Status == to {
		return *o, nil
	}
	if !contracts.CanTransition(o.Status, to) {
		return *o, contracts.ErrInvalidTransition.WithMessage("cannot move order from %s to %s", o.Status, to)
	}
	o.Status = to
	f.transitions = append(f.transitions, fmt.Sprintf("%s:%s:%s", id, to, reason))
	return *o, nil
}

func (f *fakeOrders) AttachTracking(_ context.Context, _ uuid.UUID, id uuid.UUID, c, tracking string) error {
	f.mu.Lock()
	hook := f.onAttach
	f.onAttach = nil
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if o, ok := f.orders[id]; ok {
		o.Courier, o.TrackingID = c, tracking
	}
	return nil
}

func (f *fakeOrders) UpdateShippingAddress(_ context.Context, _ uuid.UUID, id uuid.UUID, addr contracts.Address, _ string) (contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := f.orders[id]
	o.ShippingAddress = addr
	f.addresses[id] = addr
	return *o, nil
}

func (f *fakeOrders) ListOrdersByContact(_ context.Context, _ uuid.UUID, contactID uuid.UUID, _ int) ([]contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []contracts.OrderSnapshot
	for _, id := range f.byContact[contactID] {
		out = append(out, *f.orders[id])
	}
	return out, nil
}

func (f *fakeOrders) status(id uuid.UUID) contracts.OrderStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.orders[id].Status
}

func (f *fakeOrders) setStatus(id uuid.UUID, st contracts.OrderStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orders[id].Status = st
}

// beforeAttach runs hook once as the next AttachTracking starts, inside the booking's transaction (its shipment row
// locked).
func (f *fakeOrders) beforeAttach(hook func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onAttach = hook
}

func (f *fakeOrders) setPaid(id uuid.UUID, paid int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := f.orders[id]
	o.Totals.Paid = money.BDT(paid)
	o.Totals.Due = money.BDT(o.Totals.Total.Minor - paid)
}

type fakeMessenger struct {
	contracts.Messenger
	mu   sync.Mutex
	sent []contracts.Message
}

func (f *fakeMessenger) SendToContact(_ context.Context, _ uuid.UUID, _ uuid.UUID, ch contracts.Channel, m contracts.Message) (contracts.SentMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sent {
		if s.IdempotencyKey == m.IdempotencyKey {
			return contracts.SentMessage{MessageID: "dup"}, nil
		}
	}
	f.sent = append(f.sent, m)
	return contracts.SentMessage{MessageID: fmt.Sprint(len(f.sent)), Channel: ch}, nil
}

func (f *fakeMessenger) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

type fakeContacts struct {
	contracts.Contacts
	byID map[uuid.UUID]contracts.Contact
}

func (f *fakeContacts) GetContact(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Contact, error) {
	c, ok := f.byID[id]
	if !ok {
		return c, contracts.ErrContactNotFound
	}
	return c, nil
}

func (f *fakeContacts) FindByPhone(_ context.Context, _ uuid.UUID, phone string) (contracts.Contact, error) {
	e, err := contracts.NormalizePhone(phone)
	if err != nil {
		return contracts.Contact{}, err
	}
	for _, c := range f.byID {
		if c.Phone == e {
			return c, nil
		}
	}
	return contracts.Contact{}, contracts.ErrContactNotFound
}

// --- harness ---------------------------------------------------------------------------------

type harness struct {
	env      *testkit.Env
	orders   *fakeOrders
	msgr     *fakeMessenger
	contacts *fakeContacts
	notices  *fakeNotices
	ctx      context.Context
}

// fakeNotices is checkout's record of the shopper fraud-check notice (contracts.ShopperNotices): every order was taken
// on a checkout page showing the current notice unless the test says otherwise (D-1686).
type fakeNotices struct {
	mu      sync.Mutex
	version string
	orders  map[uuid.UUID]string
	devices map[uuid.UUID]string    // order → device pseudonym (beta D6; none unless a test sets one)
	at      map[uuid.UUID]time.Time // order → when the consent recorded it
	now     func() time.Time
}

// DeviceKey answers like checkout's: nothing once contracts.DeviceKeyRetention has passed since the consent.
func (f *fakeNotices) DeviceKey(_ context.Context, _ uuid.UUID, orderID uuid.UUID) (string, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, at := f.devices[orderID], f.at[orderID]
	if d == "" || at.Before(f.now().Add(-contracts.DeviceKeyRetention)) {
		return "", time.Time{}, nil
	}
	return d, at, nil
}

// setDevice says which device pseudonym the order's checkout consent recorded now ("" none).
func (f *fakeNotices) setDevice(orderID uuid.UUID, device string) {
	f.setDeviceAt(orderID, device, f.now())
}

// setDeviceAt says which device pseudonym the order's checkout consent recorded, and when.
func (f *fakeNotices) setDeviceAt(orderID uuid.UUID, device string, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.devices[orderID], f.at[orderID] = device, at
}

func (f *fakeNotices) NoticeVersion(_ context.Context, _ uuid.UUID, orderID uuid.UUID) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.orders[orderID]; ok {
		return v, nil
	}
	return f.version, nil
}

// set says which notice version the order's checkout page showed ("" none).
func (f *fakeNotices) set(orderID uuid.UUID, v string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orders[orderID] = v
}

// recordNotice records the version the shopper pages show as current (shield's global network_notice_version).
func recordNotice(t *testing.T, env *testkit.Env, v string) {
	t.Helper()
	layer, err := env.Deps.Settings.Get(context.Background(), nil, "shield")
	must.NoErr(t, err)
	layer["network_notice_version"] = v
	_, err = env.Deps.Settings.Set(context.Background(), nil, "shield", layer, "test")
	must.NoErr(t, err, "record the notice version")
}

// harnessDefaults are what every harness starts from: automated voice on (a SIP trunk; the shipped default is off,
// D-1683) and the shopper notice recorded and shown on every order's page (D-1686), so the network and voice flows
// run as they do in a workspace with both.
func harnessDefaults(t *testing.T, h *harness) {
	t.Helper()
	h.notices = &fakeNotices{version: contracts.ShopperNoticeVersion, orders: map[uuid.UUID]string{}, devices: map[uuid.UUID]string{},
		at: map[uuid.UUID]time.Time{}, now: h.env.Clock.Now}
	ports.Replace[contracts.ShopperNotices](h.env.Deps.Ports, h.notices)
	recordNotice(t, h.env, contracts.ShopperNoticeVersion)
	h.setFlag(t, h.env.Tenant, shield.FlagVoice, true)
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	env := testkit.New(t, shield.New())
	h := &harness{env: env, orders: newFakeOrders(), msgr: &fakeMessenger{}, contacts: &fakeContacts{byID: map[uuid.UUID]contracts.Contact{}},
		ctx: context.Background()}
	ports.Replace[contracts.Orders](env.Deps.Ports, h.orders)
	ports.Replace[contracts.Messenger](env.Deps.Ports, h.msgr)
	ports.Replace[contracts.Contacts](env.Deps.Ports, h.contacts)
	// one courier for courier telemetry keeps the arithmetic of the tests readable
	h.setSettings(t, env.Tenant, map[string]any{"courier_history_providers": []any{"steadfast"}})
	// This harness has no payments module: its advance fees stand for attempts created before the move to online
	// payments (ADR-0021 step 4) and finish on the deprecated wallet kind. newPayHarness tests the payments rail.
	shield.UseLegacyWalletRail(t, env.Tenant)
	// advances of that time could be paid by bKash or Nagad (Nagad left the shopper rails on 2026-12-07; the
	// deprecated wallet kind still lets such an old advance finish)
	h.setSettings(t, env.Tenant, map[string]any{"wallet_providers_offered": []any{"bkash", "nagad"}})
	harnessDefaults(t, h)
	return h
}

func (h *harness) setSettings(t *testing.T, tenant uuid.UUID, values map[string]any) {
	t.Helper()
	h.env.MergeSettings(t, tenant, "shield", values)
}

func (h *harness) setFlag(t *testing.T, tenant uuid.UUID, key string, on bool) {
	t.Helper()
	must.NoErr(t, h.env.Deps.Flags.Set(h.ctx, &tenant, key, on, "test"), "set flag")
}

func (h *harness) courierSim(t *testing.T, name string) *courier.Simulator {
	t.Helper()
	p, err := h.env.Deps.Integr.Courier(name, nil)
	must.NoErr(t, err)
	s, err := courier.AsSimulator(p)
	must.NoErr(t, err)
	return s
}

func (h *harness) phoneSim(t *testing.T) *telephony.Simulator {
	t.Helper()
	p, err := h.env.Deps.Integr.Telephony("gateway", nil)
	must.NoErr(t, err)
	s, err := telephony.AsSimulator(p)
	must.NoErr(t, err)
	return s
}

func (h *harness) walletSim(t *testing.T, name string) *wallet.Simulator {
	t.Helper()
	p, err := h.env.Deps.Integr.Wallet(name, nil)
	must.NoErr(t, err)
	s, err := wallet.AsSimulator(p)
	must.NoErr(t, err)
	return s
}

var orderSeq int

// voiceOrder places a COD order of 1,500 taka (120 of it delivery) for phone in branch (uuid.Nil: none) that
// shield sends to voice confirmation (a courier history scoring 32), and settles its assessment.
func (h *harness) voiceOrder(t *testing.T, phone string, branch uuid.UUID) contracts.OrderSnapshot {
	t.Helper()
	h.courierSim(t, "steadfast").SetHistory(phone, courier.History{Delivered: 6, Returned: 4})
	o := h.newOrder(t, phone, 150000, 12000)
	if branch != uuid.Nil {
		o.BranchID = branch
		h.orders.put(o)
	}
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	return o
}

// unlabelBranches clears the branch of the tenant's verifications and assessments, as rows written before the
// branch labelling (BUG-1460) are.
func (h *harness) unlabelBranches(t *testing.T) {
	t.Helper()
	must.NoErr(t, h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		for _, q := range []string{`UPDATE shield.verifications SET branch_id = NULL WHERE tenant_id = $1`,
			`UPDATE shield.assessments SET branch_id = NULL WHERE tenant_id = $1`} {
			if _, err := tx.Exec(h.ctx, q, h.env.Tenant); err != nil {
				return err
			}
		}
		return nil
	}))
}

// newOrder registers a COD order (status pending_verification) with the fake sales.
func (h *harness) newOrder(t *testing.T, phone string, totalMinor, deliveryMinor int64) contracts.OrderSnapshot {
	t.Helper()
	orderSeq++
	now := h.env.Clock.Now()
	cid := ids.New()
	h.contacts.byID[cid] = contracts.Contact{ID: cid, Name: "Test Customer", Phone: phone}
	o := contracts.OrderSnapshot{ID: ids.New(), Number: fmt.Sprintf("DT-%06d", orderSeq), Status: contracts.StatusPendingVerification,
		Channel: contracts.ChannelMessenger, ContactID: &cid, Customer: contracts.Customer{Name: "Test Customer", Phone: phone},
		ShippingAddress: contracts.Address{Line1: "House 23, Road 7/A", Area: "Dhanmondi", District: "Dhaka", Division: "Dhaka", Country: "BD"},
		Lines:           []contracts.OrderLine{{Line: contracts.Line{Name: "Jamdani saree", Qty: qty.Int(1), UnitPrice: money.BDT(totalMinor - deliveryMinor)}}},
		Totals: contracts.OrderTotals{Subtotal: money.BDT(totalMinor - deliveryMinor), Delivery: money.BDT(deliveryMinor), Total: money.BDT(totalMinor),
			Paid: money.BDT(0), Due: money.BDT(totalMinor)},
		Currency: "BDT", PaymentMethod: "cod", ConfirmedAt: &now, CreatedAt: now, UpdatedAt: now, Version: 1}
	h.orders.put(o)
	return o
}

// publish writes a (sales/crm) event to the outbox and delivers it.
func (h *harness) publish(t *testing.T, tenant uuid.UUID, typ string, subject string, data any) {
	t.Helper()
	err := h.env.DB.InTenantTx(h.ctx, tenant, func(tx pgx.Tx) error {
		evt, err := events.New(tenant, typ, subject, data)
		if err != nil {
			return err
		}
		evt.OccurredAt = h.env.Clock.Now()
		return h.env.Deps.Bus.PublishTx(h.ctx, tx, evt)
	})
	if err != nil {
		t.Fatalf("publish %s: %v", typ, err)
	}
	h.env.Drain(t)
}

// orderEvent publishes sales.order.<status> for o (payload like sales' OrderEvent).
func (h *harness) orderEvent(t *testing.T, o contracts.OrderSnapshot, status contracts.OrderStatus, extra map[string]any) {
	t.Helper()
	snap, _ := h.orders.GetOrder(h.ctx, h.env.Tenant, o.ID)
	data := map[string]any{"order_id": o.ID, "status": status, "contact_id": o.ContactID, "snapshot": snap}
	for k, v := range extra {
		data[k] = v
	}
	h.publish(t, h.env.Tenant, "sales.order."+string(status), o.ID.String(), data)
}

// settle runs jobs and delivers events until nothing is left (bounded).
func (h *harness) settle(t *testing.T) {
	t.Helper()
	for i := 0; i < 10; i++ {
		n := h.env.RunJobs(t) + h.env.Drain(t)
		if n == 0 {
			return
		}
	}
}

// outbox returns the shield events written for tenant (type → count) and their payloads.
func (h *harness) outbox(t *testing.T, tenant uuid.UUID, typ string) []map[string]any {
	t.Helper()
	return testkit.OutboxData(t, h.env.DB, tenant, typ)
}

// view fetches GET /v1/shield/orders/{id}.
func (h *harness) view(t *testing.T, orderID uuid.UUID) shield.OrderView {
	t.Helper()
	rec := h.env.Do(t, "GET", "/v1/shield/orders/"+orderID.String(), h.env.Token(t), nil)
	return testkit.StatusJSON[shield.OrderView](t, rec, 200)
}

func (h *harness) do(t *testing.T, method, path string, body any, roles ...string) *httptest.ResponseRecorder {
	t.Helper()
	return h.env.Do(t, method, path, h.env.Token(t, roles...), body)
}

func (h *harness) advance(t *testing.T, d time.Duration) {
	t.Helper()
	h.env.Clock.Advance(d)
	h.settle(t)
}

// queryInt runs a count in the tenant (RLS) scope.
func (h *harness) queryInt(t *testing.T, tenant uuid.UUID, q string, args ...any) int {
	t.Helper()
	var n int
	if err := h.env.DB.InTenantReadTx(h.ctx, tenant, func(tx pgx.Tx) error { return tx.QueryRow(h.ctx, q, args...).Scan(&n) }); err != nil {
		t.Fatalf("query %q: %v", q, err)
	}
	return n
}

var _ = db.WithTx

// jsonRaw passes a raw webhook body through testkit.Do unchanged.
func jsonRaw(b []byte) []byte { return b }

// hdrPairs flattens provider headers for testkit.Do.
func hdrPairs(h http.Header) []string {
	var out []string
	for k, vs := range h {
		if k == "Content-Type" {
			continue
		}
		for _, v := range vs {
			out = append(out, k, v)
		}
	}
	return out
}

func findShield(t *testing.T, h *harness) moduleRunner {
	t.Helper()
	m, ok := h.env.Deps.Platform.Registry.Get("shield")
	if !ok {
		t.Fatal("shield not registered")
	}
	return m.(moduleRunner)
}

type moduleRunner interface {
	module.Module
	RunAction(ctx context.Context, call module.ActionCall) (any, error)
}

func actionCall(key string, tenant *uuid.UUID, input map[string]any) module.ActionCall {
	b, _ := json.Marshal(input)
	return module.ActionCall{Key: key, TenantID: tenant, Input: b, Actor: audit.System("test"), Confirm: true}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	must.NoErr(t, err)
	return string(b)
}
