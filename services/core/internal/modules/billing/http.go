package billing

import (
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/sola/core/internal/integrations/payment"
	"github.com/patihash/sola/core/internal/platform/apperr"
	"github.com/patihash/sola/core/internal/platform/httpx"
	"github.com/patihash/sola/core/internal/platform/rbac"
)

// Roles allowed on top of the permission check (the RBAC map grants billing.read to every role through the
// viewer rule and billing.manage to admin; billing narrows both until rbac can express it).
var (
	readRoles   = []string{rbac.Owner, rbac.Admin, rbac.Accountant}
	manageRoles = []string{rbac.Owner}
)

// gate requires perm AND one of roles.
func gate(perm string, roles []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := httpx.Check(r.Context(), perm); err != nil {
				httpx.Problem(w, r, err)
				return
			}
			p, _ := httpx.PrincipalFrom(r.Context())
			if !slices.ContainsFunc(p.Roles, func(role string) bool { return slices.Contains(roles, role) }) {
				httpx.Problem(w, r, apperr.Forbidden("permission_denied", "billing is limited to the workspace owner (and admins and accountants for reading)").
					WithMeta("permission", perm))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (m *Module) routes(r chi.Router) {
	read, manage := gate(PermRead, readRoles), gate(PermManage, manageRoles)
	r.With(read).Get("/subscription", httpx.H(m.getSubscription))
	r.With(read).Get("/plans", httpx.H(m.getPlans))
	r.With(manage).Post("/subscription/checkout", httpx.H(m.postChoosePlan))
	r.With(manage).Post("/subscription/change-plan", httpx.H(m.postChoosePlan))
	r.With(manage).Post("/subscription/cancel", httpx.H(m.postCancel))
	r.With(manage).Post("/subscription/resume", httpx.H(m.postResume))
	r.With(manage).Post("/portal", httpx.H(m.postPortal))
	r.With(read).Get("/invoices", httpx.H(m.listInvoices))
	r.With(read).Get("/invoices/{id}", httpx.H(m.getInvoice))
	r.With(manage).Post("/invoices/{id}/pay", httpx.H(m.postPay))
	r.With(read).Get("/notifications", httpx.H(m.listNotifications))
	r.With(read).Post("/notifications/{id}/dismiss", httpx.H(m.dismissNotification))
	r.With(read).Get("/dunning", httpx.H(m.listDunning))
}

func (m *Module) getSubscription(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.view(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) getPlans(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	plans, err := m.svc.plans(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": plans})
}

func (m *Module) postChoosePlan(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in struct {
		PlanCode string `json:"plan_code"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.PlanCode == "" {
		return apperr.Invalid("plan required", apperr.Field("plan_code", "required", "plan_code is required"))
	}
	res, err := m.svc.choosePlan(r.Context(), tid, in.PlanCode)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) postCancel(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	res, err := m.svc.cancel(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) postResume(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	res, err := m.svc.resume(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) postPortal(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	next, err := m.svc.portal(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"next_action": next})
}

func (m *Module) listInvoices(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var after struct {
		At time.Time `json:"a"`
		ID uuid.UUID `json:"i"`
	}
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context())
	if err != nil {
		return err
	}
	var rows []Invoice
	err = m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		rows, err = m.svc.st.listInvoices(r.Context(), tx, tid, has, after.At, after.ID, limit+1)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(m.svc.decorate(cfg, rows...), limit, func(i Invoice) any {
		return map[string]any{"a": i.IssuedAt, "i": i.ID}
	}))
}

func (m *Module) getInvoice(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context())
	if err != nil {
		return err
	}
	inv, err := m.svc.readInvoice(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, m.svc.decorate(cfg, inv)[0])
}

func (m *Module) postPay(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	res, err := m.svc.payInvoice(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) listNotifications(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	all, err := httpx.QueryBool(r, "all", false)
	if err != nil {
		return err
	}
	var out []Notification
	err = m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		out, err = m.svc.st.notifications(r.Context(), tx, tid, all, 100)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) dismissNotification(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	err = m.svc.d.DB.InTenantTx(r.Context(), tid, func(tx pgx.Tx) error {
		return m.svc.st.dismissNotification(r.Context(), tx, tid, id, m.svc.now())
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) listDunning(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var out []DunningEvent
	err = m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		out, err = m.svc.st.dunningEvents(r.Context(), tx, tid, 100)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

// --- public links ----------------------------------------------------------------------------------------------------

func (m *Module) publicRoutes(r chi.Router) {
	r.Get("/pay/{token}", httpx.H(m.publicPay))
	r.Get("/return/{token}", httpx.H(m.publicReturn))
}

func (m *Module) publicPay(w http.ResponseWriter, r *http.Request) error {
	to, err := m.svc.payLink(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, to, http.StatusSeeOther)
	return nil
}

func (m *Module) publicReturn(w http.ResponseWriter, r *http.Request) error {
	to, err := m.svc.returnFrom(r.Context(), chi.URLParam(r, "token"), r.URL.Query())
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, to, http.StatusSeeOther)
	return nil
}

// --- hooks -----------------------------------------------------------------------------------------------------------

// maxHookBody bounds webhook bodies (Stripe events are far smaller).
const maxHookBody = 1 << 20

func (m *Module) hooks(r chi.Router) {
	r.Post("/stripe", httpx.H(m.hookStripe))
	r.Post("/simulator", httpx.H(m.hookSimulator))
	r.Get("/bkash", httpx.H(m.hookBkash))
	r.Post("/bkash", httpx.H(m.hookBkash))
}

func readHookBody(r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxHookBody+1))
	if err != nil {
		return nil, apperr.BadRequest("invalid_body", "could not read the body")
	}
	if len(body) > maxHookBody {
		return nil, apperr.BadRequest("body_too_large", "webhook body too large")
	}
	return body, nil
}

func (m *Module) hookStripe(w http.ResponseWriter, r *http.Request) error {
	body, err := readHookBody(r)
	if err != nil {
		return err
	}
	out, err := m.svc.webhook(r.Context(), payment.NameStripe, payment.WebhookInput{Body: body, Header: r.Header.Clone(), Query: r.URL.Query()})
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"received": true, "outcome": out})
}

func (m *Module) hookSimulator(w http.ResponseWriter, r *http.Request) error {
	body, err := readHookBody(r)
	if err != nil {
		return err
	}
	name := r.Header.Get(payment.SimProviderHeader)
	out, err := m.svc.simulatorWebhook(r.Context(), name, payment.WebhookInput{Body: body, Header: r.Header.Clone(), Query: r.URL.Query()})
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"received": true, "outcome": out})
}

func (m *Module) hookBkash(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	out, err := m.svc.bkashHint(r.Context(), q.Get("t"), q)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"received": true, "outcome": out})
}
