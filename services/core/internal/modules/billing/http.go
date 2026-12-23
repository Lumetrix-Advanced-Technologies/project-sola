package billing

import (
	"bytes"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// Roles allowed on top of the permission check: the RBAC map gives billing.read and billing.manage to exactly these
// roles (BUG-0439); the role gate stays as defence in depth should the map ever widen again.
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
	r.With(read).Get("/invoices/{id}/document", httpx.H(m.getInvoiceDocument)) // the Mushak-6.3 PDF (mushak.go)
	r.With(manage).Post("/invoices/{id}/pay", httpx.H(m.postPay))
	r.With(read).Get("/notifications", httpx.H(m.listNotifications))
	r.With(read).Post("/notifications/{id}/dismiss", httpx.H(m.dismissNotification))
	r.With(read).Get("/dunning", httpx.H(m.listDunning))
	r.With(read).Get("/tax-profile", httpx.H(m.getTaxProfile))
	r.With(manage).Put("/tax-profile", httpx.H(m.putTaxProfile))
	r.With(manage).Post("/invoices/{id}/vds-certificate", httpx.H(m.postVDSCertificate))
	// per-module billing (2026-12-07): the catalogue, quotes and the configurator; refunds owed
	r.With(read).Get("/catalog", httpx.H(m.getCatalog))
	r.With(read).Post("/quote", httpx.H(m.postQuote))
	r.With(manage).Post("/subscription/modules", httpx.H(m.postModules))
	r.With(read).Get("/refunds", httpx.H(m.getRefunds))
	// usage of the limits (usage.go, P2-14: counted and warned about, never enforced yet)
	r.With(read).Get("/usage", httpx.H(m.getUsage))
	// action tokens (tokens_http.go, ADR-0027)
	m.tokenRoutes(r)
}

func (m *Module) getCatalog(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.tenantCatalog(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) postQuote(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in ModulesInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.quoteForTenant(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) postModules(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in ModulesInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.TaxProfile != nil && !in.TaxProfile.empty() {
		if _, err := m.svc.putTaxProfile(r.Context(), tid, *in.TaxProfile); err != nil {
			return err
		}
	}
	out, err := m.svc.configureModules(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) getRefunds(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	out, err := m.svc.workspaceRefunds(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) getTaxProfile(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.getTaxProfile(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) putTaxProfile(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in TaxProfileInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.putTaxProfile(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) postVDSCertificate(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in VDSCertificateInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	in.InvoiceID = id
	inv, err := m.svc.recordVDSCertificate(r.Context(), tid, in)
	if err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context())
	if err != nil {
		return err
	}
	return httpx.OK(w, m.svc.decorate(cfg, inv)[0])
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
		// TaxProfile optionally saves the buyer details / declarations first (the checkout form asks for them).
		TaxProfile *TaxProfileInput `json:"tax_profile"`
		// Provider is the payer's choice for the purchase invoice on the Bangladesh rail (bkash | nagad; "" = the
		// rail's first usable provider). Ignored where the provider collects its own subscriptions (Stripe).
		Provider string `json:"provider"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.PlanCode == "" {
		return apperr.Invalid("plan required", apperr.Field("plan_code", "required", "plan_code is required"))
	}
	if in.TaxProfile != nil && !in.TaxProfile.empty() {
		if _, err := m.svc.putTaxProfile(r.Context(), tid, *in.TaxProfile); err != nil {
			return err
		}
	}
	res, err := m.svc.choosePlan(r.Context(), tid, in.PlanCode, in.Provider)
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
	var inv Invoice
	err = m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		if inv, err = m.svc.st.invoice(r.Context(), tx, tid, id, false); err != nil {
			return err
		}
		inv.CreditNotes, err = m.svc.st.creditNotes(r.Context(), tx, tid, id)
		for i := range inv.CreditNotes {
			inv.RefundedMinor += inv.CreditNotes[i].AmountMinor
			inv.CreditNotes[i].Account = accountOf(inv) // a refund leaves the account that collected the invoice
		}
		return err
	})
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
	provider, err := payProviderParam(r)
	if err != nil {
		return err
	}
	res, err := m.svc.payInvoice(r.Context(), tid, id, provider)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

// payProviderParam reads the payer's provider choice of POST invoices/{id}/pay: the optional JSON body
// {"provider": "bkash" | "nagad"} or ?provider= (an empty body is allowed: the invoice's last provider, else the
// rail's default).
func payProviderParam(r *http.Request) (string, error) {
	provider := r.URL.Query().Get("provider")
	if r.Body == nil {
		return provider, nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, httpx.MaxBodyBytes+1))
	if err != nil {
		return "", apperr.BadRequest("invalid_body", "could not read the body")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return provider, nil
	}
	var in struct {
		Provider string `json:"provider"`
	}
	if err := httpx.DecodeBytes(body, &in); err != nil {
		return "", err
	}
	return orStr(strings.TrimSpace(in.Provider), provider), nil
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
	r.Get("/document/{token}", httpx.H(m.publicDocument)) // the e-mailed PDF link (mushak.go)
	// the site's pricing page (read-only, rate limited per IP by the platform)
	r.Get("/catalog", httpx.H(m.publicCatalog))
	r.Get("/quote", httpx.H(m.publicQuote))
	r.Post("/quote", httpx.H(m.publicQuote))
}

func (m *Module) publicCatalog(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	v, err := m.svc.publicCatalog(r.Context(), q.Get("country"), q.Get("currency"))
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	return httpx.OK(w, v)
}

func (m *Module) publicQuote(w http.ResponseWriter, r *http.Request) error {
	var in PublicQuoteInput
	if r.Method == http.MethodPost {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	} else {
		q := r.URL.Query()
		in = PublicQuoteInput{Modules: splitCodes(q.Get("modules")), SwitchOff: splitCodes(q.Get("switch_off")), Country: q.Get("country"),
			Currency: q.Get("currency"), Interval: q.Get("interval"), Consumer: q.Get("consumer") == "true", Tiers: splitCodes(q.Get("tiers"))}
		// extra seats and outlets with tiers (D-1134); a value that is not a number is the quote's 400
		for key, dst := range map[string]*int{"extra_seats": &in.ExtraSeats, "outlets": &in.Outlets} {
			if raw := q.Get(key); raw != "" {
				n, err := strconv.Atoi(raw)
				if err != nil {
					return apperr.Invalid("invalid "+key, apperr.Field(key, "invalid", "a whole number"))
				}
				*dst = n
			}
		}
	}
	out, err := m.svc.publicQuote(r.Context(), in)
	if err != nil {
		return err
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Cache-Control", "public, max-age=300")
	}
	return httpx.OK(w, out)
}

func (m *Module) publicPay(w http.ResponseWriter, r *http.Request) error {
	to, err := m.svc.payLink(r.Context(), chi.URLParam(r, "token"), r.URL.Query().Get("provider"))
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
	r.Get("/nagad", httpx.H(m.hookNagad))
	r.Post("/nagad", httpx.H(m.hookNagad))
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

// hookNagad is Nagad's unsigned callback (?t=<return token>&payment_ref_id=&status=): only a hint to pull.
func (m *Module) hookNagad(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	out, err := m.svc.nagadHint(r.Context(), q.Get("t"), q)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"received": true, "outcome": out})
}
