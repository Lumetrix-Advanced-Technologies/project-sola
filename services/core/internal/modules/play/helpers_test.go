package play_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/play"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeContacts embeds the port so crm adding methods never breaks this build.
type fakeContacts struct {
	contracts.Contacts
	mu       sync.Mutex
	contacts map[uuid.UUID]contracts.Contact
	byPhone  map[string]uuid.UUID
	alias    map[uuid.UUID]uuid.UUID // merged id → survivor
}

func newFakeContacts() *fakeContacts {
	return &fakeContacts{contacts: map[uuid.UUID]contracts.Contact{}, byPhone: map[string]uuid.UUID{}, alias: map[uuid.UUID]uuid.UUID{}}
}

func (f *fakeContacts) add(name, phone string, tags ...string) contracts.Contact {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := contracts.Contact{ID: ids.New(), Name: name, Phone: phone, Tags: tags, Lifecycle: "lead", MarketingOptIn: true}
	f.contacts[c.ID] = c
	if phone != "" {
		f.byPhone[phone] = c.ID
	}
	return c
}

func (f *fakeContacts) update(id uuid.UUID, fn func(*contracts.Contact)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.contacts[id]
	fn(&c)
	f.contacts[id] = c
}

func (f *fakeContacts) GetContact(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if to, ok := f.alias[id]; ok {
		id = to
	}
	c, ok := f.contacts[id]
	if !ok {
		return contracts.Contact{}, contracts.ErrContactNotFound
	}
	return c, nil
}

func (f *fakeContacts) FindByPhone(_ context.Context, _ uuid.UUID, phone string) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.byPhone[phone]
	if !ok {
		return contracts.Contact{}, contracts.ErrContactNotFound
	}
	return f.contacts[id], nil
}

// fakeSegments adds the optional InSegment capability.
type fakeSegments struct {
	*fakeContacts
	members map[uuid.UUID]bool
}

func (f fakeSegments) InSegment(_ context.Context, _, contactID, _ uuid.UUID) (bool, error) {
	return f.members[contactID], nil
}

// fakeOrders lists a canned order per contact.
type fakeOrders struct {
	contracts.Orders
	orders map[uuid.UUID]uuid.UUID
}

func (f fakeOrders) ListOrdersByContact(_ context.Context, _, contactID uuid.UUID, _ int) ([]contracts.OrderSnapshot, error) {
	if id, ok := f.orders[contactID]; ok {
		return []contracts.OrderSnapshot{{ID: id, ContactID: &contactID}}, nil
	}
	return nil, nil
}

// fakeCatalog knows a fixed set of products.
type fakeCatalog struct {
	contracts.Catalog
	known map[uuid.UUID]bool
}

func (f fakeCatalog) GetProduct(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Product, error) {
	if f.known[id] {
		return contracts.Product{ID: id, SKU: "GIFT", Name: "Gift"}, nil
	}
	return contracts.Product{}, apperr.NotFound("product", id)
}

// ---- harness -------------------------------------------------------------------------------------

type harness struct {
	t        *testing.T
	env      *testkit.Env
	contacts *fakeContacts
	owner    string
}

func setup(t *testing.T) *harness {
	t.Helper()
	env := testkit.New(t, play.New())
	h := &harness{t: t, env: env, contacts: newFakeContacts(), owner: env.Token(t, "owner")}
	ports.Replace[contracts.Contacts](env.Deps.Ports, h.contacts)
	return h
}

// advance moves the fixed clock and re-mints the owner token (tokens expire on the same clock).
func (h *harness) advance(d time.Duration) {
	h.t.Helper()
	h.env.Clock.Advance(d)
	h.owner = h.env.Token(h.t, "owner")
}

func (h *harness) do(method, path, token string, body any, headers ...string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.env.Do(h.t, method, path, token, body, headers...)
}

// api calls the tenant API as the owner and decodes a 2xx body into T.
func api[T any](h *harness, method, path string, body any, want int) T {
	h.t.Helper()
	rec := h.do(method, "/v1/play"+path, h.owner, body)
	testkit.Status(h.t, rec, want)
	var v T
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			h.t.Fatalf("decode %s %s: %v: %s", method, path, err, rec.Body.String())
		}
	}
	return v
}

func (h *harness) problem(method, path, token string, body any, wantStatus int, wantCode string) {
	h.t.Helper()
	rec := h.do(method, path, token, body)
	if rec.Code != wantStatus || (wantCode != "" && testkit.ProblemCode(rec) != wantCode) {
		h.t.Fatalf("%s %s: got %d %q, want %d %q; body: %s", method, path, rec.Code, testkit.ProblemCode(rec), wantStatus, wantCode, rec.Body.String())
	}
}

// ---- builders ------------------------------------------------------------------------------------

type prizeSpec map[string]any

func percent(label string, bp int64, weight int) prizeSpec {
	return prizeSpec{"label": label, "type": "percent_off", "value": bp, "weight": weight, "min_order_minor": 100000}
}
func amountOff(label string, minor int64, weight int) prizeSpec {
	return prizeSpec{"label": label, "type": "amount_off", "value": minor, "weight": weight}
}
func freeDelivery(weight int) prizeSpec {
	return prizeSpec{"label": "Free delivery", "type": "free_delivery", "weight": weight}
}
func nothing(weight int) prizeSpec {
	return prizeSpec{"label": "Try again", "type": "nothing", "weight": weight}
}

type campaignView struct {
	ID          uuid.UUID        `json:"id"`
	Kind        string           `json:"kind"`
	Status      string           `json:"status"`
	Phase       string           `json:"phase"`
	Name        string           `json:"name"`
	BudgetMinor *int64           `json:"budget_minor"`
	SpentMinor  int64            `json:"spent_minor"`
	PlaysCount  int              `json:"plays_count"`
	AwardsCount int              `json:"awards_count"`
	Version     int              `json:"version"`
	StartedAt   *time.Time       `json:"started_at"`
	EndedAt     *time.Time       `json:"ended_at"`
	EndsAt      *time.Time       `json:"ends_at"`
	Prizes      []play.Prize     `json:"prizes"`
	Eligibility play.Eligibility `json:"eligibility"`
}

// campaign creates a draft campaign with prizes.
func (h *harness) campaign(extra map[string]any, prizes ...prizeSpec) campaignView {
	h.t.Helper()
	body := map[string]any{"kind": "spin_wheel", "name": "Winter Spin"}
	for k, v := range extra {
		body[k] = v
	}
	if len(prizes) == 0 {
		prizes = []prizeSpec{percent("10% off", 1000, 30), amountOff("৳100 off", 10000, 25), freeDelivery(20), nothing(25)}
	}
	body["prizes"] = prizes
	return api[campaignView](h, "POST", "/campaigns", body, 201)
}

func (h *harness) activate(id uuid.UUID) campaignView {
	h.t.Helper()
	return api[campaignView](h, "POST", "/campaigns/"+id.String()+"/activate", nil, 200)
}

func (h *harness) liveCampaign(extra map[string]any, prizes ...prizeSpec) campaignView {
	h.t.Helper()
	c := h.campaign(extra, prizes...)
	return h.activate(c.ID)
}

type linkView struct {
	ID        uuid.UUID `json:"id"`
	URL       string    `json:"url"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	Reused    bool      `json:"reused"`
}

func (h *harness) link(campaignID uuid.UUID, contact uuid.UUID) linkView {
	h.t.Helper()
	body := map[string]any{"contact_id": contact}
	return api[linkView](h, "POST", "/campaigns/"+campaignID.String()+"/links", body, 201)
}

func (h *harness) person(name string, tags ...string) contracts.Contact {
	return h.contacts.add(name, fmt.Sprintf("+88017%09d", ids.New().ID()%1_000_000_000), tags...)
}

var deviceSeq atomic.Int64

// publicPlay plays a link as an anonymous browser. Unless the caller names a User-Agent every call is a
// different "device" (the per-device daily limit would otherwise treat a whole test as one phone).
func (h *harness) publicPlay(token string, headers ...string) *httptest.ResponseRecorder {
	hasUA := false
	for i := 0; i+1 < len(headers); i += 2 {
		hasUA = hasUA || strings.EqualFold(headers[i], "User-Agent")
	}
	if !hasUA {
		headers = append([]string{"User-Agent", fmt.Sprintf("test-device-%d", deviceSeq.Add(1))}, headers...)
	}
	return h.do("POST", "/public/v1/play/games/"+token+"/play", "", nil, headers...)
}

func (h *harness) publicGame(token string, headers ...string) *httptest.ResponseRecorder {
	return h.do("GET", "/public/v1/play/games/"+token, "", nil, headers...)
}

type playResult struct {
	PlayID  uuid.UUID `json:"play_id"`
	Outcome string    `json:"outcome"`
	Prize   *struct {
		ID    uuid.UUID `json:"id"`
		Label string    `json:"label"`
		Type  string    `json:"type"`
	} `json:"prize"`
	SegmentIndex   int        `json:"segment_index"`
	VoucherCode    *string    `json:"voucher_code"`
	ExpiresAt      *time.Time `json:"expires_at"`
	PlaysRemaining int        `json:"plays_remaining"`
}

// win plays once and returns the result (fails the test unless the play succeeded).
func (h *harness) mustPlay(token string) playResult {
	h.t.Helper()
	rec := h.publicPlay(token)
	testkit.Status(h.t, rec, 200)
	return testkit.JSON[playResult](h.t, rec)
}

// eventCount counts outbox events of a type (any delivery state).
func (h *harness) eventCount(typ string) int {
	h.t.Helper()
	var n int
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.outbox WHERE type=$1 AND tenant_id=$2`, typ, h.env.Tenant).Scan(&n)
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return n
}

// eventsOf returns the decoded data of every outbox event of a type, oldest first.
func (h *harness) eventsOf(typ string) []map[string]any {
	h.t.Helper()
	var out []map[string]any
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT data FROM platform.outbox WHERE type=$1 AND tenant_id=$2 ORDER BY created_at, id`, typ, h.env.Tenant)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b []byte
			if err := rows.Scan(&b); err != nil {
				return err
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

// publish writes an event into the outbox as another module would.
func (h *harness) publish(typ string, data any) {
	h.t.Helper()
	ctx := context.Background()
	err := h.env.DB.InTenantTx(ctx, h.env.Tenant, func(tx pgx.Tx) error {
		evt, err := events.New(h.env.Tenant, typ, ids.New().String(), data)
		if err != nil {
			return err
		}
		return h.env.Deps.Bus.PublishTx(ctx, tx, evt)
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) vouchers() contracts.Vouchers {
	return ports.MustGet[contracts.Vouchers](h.env.Deps.Ports)
}

func (h *harness) setSettings(values map[string]any) {
	h.t.Helper()
	tid := h.env.Tenant
	if _, err := h.env.Deps.Settings.Set(context.Background(), &tid, play.ModuleID, values, "test"); err != nil {
		h.t.Fatalf("settings: %v", err)
	}
}

func (h *harness) setFlag(key string, on bool) {
	h.t.Helper()
	tid := h.env.Tenant
	if err := h.env.Deps.Flags.Set(context.Background(), &tid, key, on, "test"); err != nil {
		h.t.Fatalf("flag: %v", err)
	}
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}
