package crm_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeInvoicing answers InvoiceForOrder from a map (what books would say about each order's invoice).
type fakeInvoicing struct {
	byOrder map[uuid.UUID]contracts.InvoiceRef
}

func (f *fakeInvoicing) InvoiceFromOrder(context.Context, uuid.UUID, contracts.OrderSnapshot) (contracts.InvoiceRef, error) {
	return contracts.InvoiceRef{}, apperr.Unavailable("books_unavailable", "fake")
}
func (f *fakeInvoicing) RecordPayment(context.Context, uuid.UUID, contracts.PaymentInput) (contracts.PaymentRef, error) {
	return contracts.PaymentRef{}, apperr.Unavailable("books_unavailable", "fake")
}
func (f *fakeInvoicing) InvoiceForOrder(_ context.Context, _ uuid.UUID, orderID uuid.UUID) (contracts.InvoiceRef, error) {
	ref, ok := f.byOrder[orderID]
	if !ok {
		return contracts.InvoiceRef{}, apperr.NotFound("invoice", orderID)
	}
	return ref, nil
}

// A shopper's erasure request from the console (E7): refused with the reason while an order is in flight or an
// invoice is unsettled, then the contact and its footprint are anonymised, the conversations' erasure is published,
// and the reason the shop gives is audited without any detail of the person.
func TestEraseContactFromTheConsole(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	owner := env.Token(t)
	viewer := env.Token(t, "viewer")
	books := &fakeInvoicing{byOrder: map[uuid.UUID]contracts.InvoiceRef{}}
	ports.ProvideAs[contracts.Invoicing](env.Deps.Ports, "books-test", books)

	c := createContact(t, env, owner, map[string]any{"name": "Rina Akter", "phone": "01711500077", "email": "rina@example.test", "notes": "asked twice"})
	other := createContact(t, env, owner, map[string]any{"name": "Someone Else", "phone": "01711500078"})
	// an order in flight and one delivered
	open, done := uuid.New(), uuid.New()
	publish(t, env, env.Tenant, "sales.order.dispatched", env.Clock.Now(), orderEvent(open, &c.ID, "SO-1001", 150000, nil))
	publish(t, env, env.Tenant, "sales.order.delivered", env.Clock.Now(), orderEvent(done, &c.ID, "SO-1000", 90000, nil))
	books.byOrder[done] = contracts.InvoiceRef{ID: uuid.New(), Number: "INV/2026/000010", Status: "partially_paid", AmountDue: money.Amount{Minor: 40000, Currency: "BDT"}}

	// permissions: a viewer cannot; an unknown contact is 404
	problem(t, env, "POST", "/v1/crm/contacts/"+c.ID.String()+"/erase", viewer, map[string]any{"reason": "called the shop"}, 403, "permission_denied")
	rec := env.Do(t, "POST", "/v1/crm/contacts/"+uuid.New().String()+"/erase", owner, nil)
	testkit.Status(t, rec, 404)

	// blocked, with both reasons named
	rec = env.Do(t, "POST", "/v1/crm/contacts/"+c.ID.String()+"/erase", owner, map[string]any{"reason": "called the shop"})
	testkit.Status(t, rec, 409)
	if testkit.ProblemCode(rec) != "contact_in_use" {
		t.Fatalf("code %s: %s", testkit.ProblemCode(rec), rec.Body)
	}
	var prob struct {
		Detail        string `json:"detail"`
		OpenOrders    int    `json:"open_orders"`
		UnpaidInvoice int    `json:"unpaid_invoices"`
		Blockers      []struct {
			Kind, Number, Status string
		} `json:"blockers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
		t.Fatal(err)
	}
	if prob.OpenOrders != 1 || prob.UnpaidInvoice != 1 || len(prob.Blockers) != 2 || !strings.Contains(prob.Detail, "not finished") || !strings.Contains(prob.Detail, "not settled") {
		t.Fatalf("blockers %+v", prob)
	}
	if prob.Blockers[0].Kind != "open_order" || prob.Blockers[0].Number != "SO-1001" || prob.Blockers[0].Status != "dispatched" ||
		prob.Blockers[1].Kind != "unpaid_invoice" || prob.Blockers[1].Number != "INV/2026/000010" {
		t.Fatalf("blockers %+v", prob.Blockers)
	}
	// nothing was changed
	if got := call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200); got.Name != "Rina Akter" || got.AnonymizedAt != nil {
		t.Fatalf("blocked erasure changed the contact: %+v", got)
	}

	// the order is delivered and the invoice settled: the erasure goes through
	publish(t, env, env.Tenant, "sales.order.delivered", env.Clock.Now().Add(time.Minute), orderEvent(open, &c.ID, "SO-1001", 150000, nil))
	books.byOrder[done] = contracts.InvoiceRef{ID: books.byOrder[done].ID, Number: "INV/2026/000010", Status: "paid", AmountDue: money.Amount{Minor: 0, Currency: "BDT"}}
	rec = env.Do(t, "POST", "/v1/crm/contacts/"+c.ID.String()+"/erase", owner, map[string]any{"reason": "called the shop on 2026-12-20"})
	testkit.Status(t, rec, 200)
	res := testkit.JSON[crm.EraseContactResult](t, rec)
	if res.ContactID != c.ID || len(res.ErasedIDs) != 1 || res.AlreadyErased {
		t.Fatalf("result %+v", res)
	}
	got := call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), owner, nil, 200)
	if got.Name != "Erased contact" || got.Phone != "" || got.Email != "" || got.Notes != "" || got.AnonymizedAt == nil || got.ArchivedAt == nil {
		t.Fatalf("not anonymised: %+v", got)
	}
	// the conversations and the network contribution follow the event (closer, shield subscribe to it)
	arch := outbox(t, env, env.Tenant, crm.EventContactArchived)
	if len(arch) != 1 || arch[0]["reason"] != "erasure" {
		t.Fatalf("archived events %+v", arch)
	}
	// idempotent
	rec = env.Do(t, "POST", "/v1/crm/contacts/"+c.ID.String()+"/erase", owner, nil)
	testkit.Status(t, rec, 200)
	if res := testkit.JSON[crm.EraseContactResult](t, rec); !res.AlreadyErased {
		t.Fatalf("second erasure %+v", res)
	}
	// the other contact is untouched
	if o := call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+other.ID.String(), owner, nil, 200); o.Name != "Someone Else" || o.Phone == "" {
		t.Fatalf("other contact %+v", o)
	}
	// audited with the shop's reason; no name, phone or email in the row
	var rows []string
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		r, err := tx.Query(ctx, `SELECT after::text FROM platform.audit_log WHERE tenant_id = $1 AND action = 'crm.contact.erased' ORDER BY at`, env.Tenant)
		if err != nil {
			return err
		}
		defer r.Close()
		for r.Next() {
			var s string
			if err := r.Scan(&s); err != nil {
				return err
			}
			rows = append(rows, s)
		}
		return r.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || !strings.Contains(rows[0], "called the shop on 2026-12-20") {
		t.Fatalf("audit rows %v", rows)
	}
	for _, r := range rows {
		if strings.Contains(r, "Rina") || strings.Contains(r, "1711500077") || strings.Contains(r, "rina@example.test") {
			t.Fatalf("personal data in the audit row: %s", r)
		}
	}
	// a contact with no orders at all: the reason is bounded, then it goes at once
	third := createContact(t, env, owner, map[string]any{"name": "No Books", "phone": "01711500079"})
	rec = env.Do(t, "POST", "/v1/crm/contacts/"+third.ID.String()+"/erase", owner, map[string]any{"reason": strings.Repeat("x", 501)})
	testkit.Status(t, rec, 400)
	rec = env.Do(t, "POST", "/v1/crm/contacts/"+third.ID.String()+"/erase", owner, nil)
	testkit.Status(t, rec, 200)
}
