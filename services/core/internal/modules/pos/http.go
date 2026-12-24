package pos

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// routes mounts /v1/pos. Every surface is branch-scoped (httpx.BranchScope): a cashier or branch manager sees and
// works the registers of their branches only (403 branch_forbidden otherwise).
func (m *Module) routes(r chi.Router) {
	read := httpx.Require(PermRead)
	sell := httpx.Require(PermSell)
	ret := httpx.Require(PermReturn)
	manage := httpx.Require(PermRegisterManage)
	session := httpx.Require(PermSessionManage)

	r.With(read).Get("/registers", httpx.H(m.listRegisters))
	r.With(manage).Post("/registers", httpx.H(m.createRegister))
	r.With(read).Get("/registers/{id}", httpx.H(m.getRegister))
	r.With(manage).Patch("/registers/{id}", httpx.H(m.updateRegister))
	r.With(session).Post("/registers/{id}/sessions", httpx.H(m.openSession))
	r.With(sell).Post("/registers/{id}/sales", httpx.H(m.sell))
	// the till's offline catalogue (B4): every sellable product with its price and stock, then what changed
	r.With(read).Get("/registers/{id}/catalogue", httpx.H(m.catalogue))

	r.With(read).Get("/sessions", httpx.H(m.listSessions))
	r.With(read).Get("/sessions/{id}", httpx.H(m.getSession))
	r.With(session).Post("/sessions/{id}/close", httpx.H(m.closeSession))
	r.With(read).Get("/sessions/{id}/report", httpx.H(m.report))
	r.With(read).Get("/sessions/{id}/cash-movements", httpx.H(m.listMovements))
	r.With(session).Post("/sessions/{id}/cash-movements", httpx.H(m.addMovement))

	r.With(read).Get("/sales", httpx.H(m.listSales))
	r.With(read).Get("/sales/{id}", httpx.H(m.getSale))
	r.With(read).Get("/sales/{id}/receipt", httpx.H(m.receipt))
	r.With(read).Get("/sales/{id}/returns", httpx.H(m.listReturns))
	r.With(ret).Post("/sales/{id}/returns", httpx.H(m.takeBack))

	// the POS day (B5): the sessions opened on a date, per branch, and whether cash + recorded receipts = sales
	r.With(read).Get("/day", httpx.H(m.day))

	// the phone travels in the body, never in a URL (access logs, proxies)
	r.With(sell).Post("/customers/lookup", httpx.H(m.findCustomer))
}

type page[T any] struct {
	Data []T `json:"data"`
}

func limitOf(r *http.Request) (int, error) {
	n, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return 0, err
	}
	if n < 1 || n > 200 {
		return 0, apperr.Invalid("invalid limit", apperr.Field("limit", "out_of_range", "1 to 200"))
	}
	return n, nil
}

func (m *Module) listRegisters(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	branch, err := httpx.QueryUUID(r, "branch_id")
	if err != nil {
		return err
	}
	archived, err := httpx.QueryBool(r, "archived", false)
	if err != nil {
		return err
	}
	out, err := m.svc.listRegisters(r.Context(), tid, branch, archived)
	if err != nil {
		return err
	}
	return httpx.OK(w, page[Register]{Data: out})
}

func (m *Module) createRegister(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in RegisterInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.createRegister(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, out)
}

func (m *Module) getRegister(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	out, err := m.svc.getRegister(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) updateRegister(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in RegisterPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.updateRegister(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) openSession(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in OpenInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.openSession(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, out)
}

// sell answers 201 with a new sale, 200 with the sale already recorded under the client_id (replayed: true).
func (m *Module) sell(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in SaleInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.sell(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	if out.Replayed {
		return httpx.OK(w, out)
	}
	return httpx.Created(w, out)
}

// catalogue is GET /v1/pos/registers/{id}/catalogue (?updated_since, ?cursor, ?limit): the register's offline catalogue.
func (m *Module) catalogue(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var since *time.Time
	if v := strings.TrimSpace(r.URL.Query().Get("updated_since")); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return apperr.Invalid("invalid updated_since", apperr.Field("updated_since", "invalid", "an RFC 3339 time: the as_of of the last sync"))
		}
		since = &t
	}
	limit, err := httpx.QueryInt(r, "limit", 200)
	if err != nil {
		return err
	}
	if limit < 1 || limit > 500 {
		return apperr.Invalid("invalid limit", apperr.Field("limit", "out_of_range", "1 to 500"))
	}
	out, err := m.svc.catalogue(r.Context(), tid, id, since, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) listSessions(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	branch, err := httpx.QueryUUID(r, "branch_id")
	if err != nil {
		return err
	}
	register, err := httpx.QueryUUID(r, "register_id")
	if err != nil {
		return err
	}
	limit, err := limitOf(r)
	if err != nil {
		return err
	}
	out, err := m.svc.listSessions(r.Context(), tid, branch, register, strings.TrimSpace(r.URL.Query().Get("status")), limit)
	if err != nil {
		return err
	}
	return httpx.OK(w, page[Session]{Data: out})
}

func (m *Module) getSession(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	out, err := m.svc.getSession(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) closeSession(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in CloseInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.closeSession(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) report(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	out, err := m.svc.report(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) listMovements(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	out, err := m.svc.listMovements(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, page[CashMovement]{Data: out})
}

func (m *Module) addMovement(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in MovementInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.addMovement(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, out)
}

func (m *Module) listSales(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var f [3]*uuid.UUID
	for i, k := range []string{"branch_id", "register_id", "session_id"} {
		if f[i], err = httpx.QueryUUID(r, k); err != nil {
			return err
		}
	}
	// ?oversold=true: the sales sold past the stock (D-1680); ?late=true: replayed after their session closed (B4);
	// ?seller_differs=true: the receipt the till printed shows another seller than the branch had at recording (B9)
	var flags [3]*bool
	for i, k := range []string{"oversold", "late", "seller_differs"} {
		if r.URL.Query().Has(k) {
			v, err := httpx.QueryBool(r, k, false)
			if err != nil {
				return err
			}
			flags[i] = &v
		}
	}
	limit, err := limitOf(r)
	if err != nil {
		return err
	}
	// ?number=: the sale a receipt names (its number, the till's provisional number, or the order number)
	number := strings.TrimSpace(r.URL.Query().Get("number"))
	if len(number) > 60 {
		return apperr.Invalid("invalid number", apperr.Field("number", "too_long", "at most 60 characters"))
	}
	out, err := m.svc.listSales(r.Context(), tid, f[0], f[1], f[2], saleFilter{Oversold: flags[0], Late: flags[1], SellerDiffers: flags[2],
		Number: number, Limit: limit})
	if err != nil {
		return err
	}
	return httpx.OK(w, page[Sale]{Data: out})
}

func (m *Module) getSale(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	out, err := m.svc.getSale(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) receipt(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	out, err := m.svc.receipt(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) listReturns(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	out, err := m.svc.returnsOf(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, page[Return]{Data: out})
}

// takeBack answers 201 with a new return, 200 with the return already recorded under the client_id (replayed: true).
func (m *Module) takeBack(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in ReturnInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.takeBack(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	if out.Replayed {
		return httpx.OK(w, out)
	}
	return httpx.Created(w, out)
}

// findCustomer is POST /v1/pos/customers/lookup {"phone"}: the crm contact of a phone number (404 when none), for the
// receipt and the customer's history.
func (m *Module) findCustomer(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in struct {
		Phone string `json:"phone"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	phone := strings.TrimSpace(in.Phone)
	if phone == "" {
		return apperr.Invalid("phone required", apperr.Field("phone", "required", "the customer's phone number"))
	}
	crm, err := ports.Get[contracts.Contacts](m.deps.Ports)
	if err != nil {
		return unavailable("owlKEEPER CRM (contacts)")
	}
	c, err := crm.FindByPhone(r.Context(), tid, phone)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"contact_id": c.ID, "name": c.Name, "phone": c.Phone})
}

// day is GET /v1/pos/day (?date=YYYY-MM-DD, default today in the workspace's time zone; ?branch_id).
func (m *Module) day(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	branch, err := httpx.QueryUUID(r, "branch_id")
	if err != nil {
		return err
	}
	out, err := m.svc.day(r.Context(), tid, r.URL.Query().Get("date"), branch)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func tenantAndID(r *http.Request) (uuid.UUID, uuid.UUID, error) {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	id, err := httpx.URLParamUUID(r, "id")
	return tid, id, err
}
