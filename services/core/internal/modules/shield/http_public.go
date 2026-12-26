package shield

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// --- public payment page ---------------------------------------------------------------------

// PublicRoutes mounts /public/v1/shield (advance-fee payment page).
func (m *Module) PublicRoutes(r chi.Router) {
	r.Get("/advance/{token}", httpx.H(m.publicAdvance))
	r.Post("/advance/{token}/pay", httpx.H(m.publicPay))
	r.Get("/advance/{token}/return", httpx.H(m.publicReturn))
}

// publicReturn is where payments' return page sends the payer back (?payment_attempt=&status=, a hint only): the
// attempt is read from payments (which pulled the provider first), applied, and the payer is redirected to the
// advance page with ?payment=paid|unallocated|failed|pending (or gets JSON).
func (m *Module) publicReturn(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	tid, adv, err := m.svc.resolveAdvanceToken(ctx, chi.URLParam(r, "token"))
	if err != nil {
		return err
	}
	if err := httpx.CheckModuleFor(ctx, tid); err != nil {
		return err
	}
	attemptID := uuid.Nil
	if raw := r.URL.Query().Get("payment_attempt"); raw != "" {
		if id, perr := uuid.Parse(raw); perr == nil {
			attemptID = id
		}
	}
	if attemptID == uuid.Nil && adv.PaymentAttemptID != nil {
		attemptID = *adv.PaymentAttemptID
	}
	if attemptID == uuid.Nil {
		return apperr.NotFound("payment", nil)
	}
	out, err := m.svc.confirmAttempt(ctx, tid, adv.OrderID, attemptID)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if out.ReturnURL != "" && !wantsJSON(r) {
		u, perr := url.Parse(out.ReturnURL)
		if perr == nil {
			qq := u.Query()
			qq.Set("payment", out.Status)
			u.RawQuery = qq.Encode()
			http.Redirect(w, r, u.String(), http.StatusFound)
			return nil
		}
	}
	return httpx.OK(w, map[string]string{"status": out.Status, "order_id": out.OrderID.String()})
}

// getCompliance answers GET /v1/shield/compliance: the advance-fee rules of the workspace's country with their
// sources, the settings that may conflict with them (warnings) and the counsel status (never legal advice).
func (m *Module) getCompliance(w http.ResponseWriter, r *http.Request) error {
	return httpx.Call(w, r, m.svc.compliance)
}

// publicAdvance is the advance's view: JSON for API clients and the checkout page, the shopper page for a browser
// on shield's own link (Accept: text/html; BUG-1136, advance_page.go).
func (m *Module) publicAdvance(w http.ResponseWriter, r *http.Request) error {
	token := chi.URLParam(r, "token")
	v, err := m.publicAdvanceView(r, token)
	if wantsHTML(r) {
		return m.renderAdvancePage(w, r, v, err)
	}
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) publicAdvanceView(r *http.Request, token string) (AdvanceView, error) {
	tid, adv, err := m.svc.resolveAdvanceToken(r.Context(), token)
	if err != nil {
		return AdvanceView{}, err
	}
	if err := httpx.CheckModuleFor(r.Context(), tid); err != nil {
		return AdvanceView{}, err
	}
	return m.svc.advanceView(r.Context(), tid, adv)
}

func (m *Module) publicPay(w http.ResponseWriter, r *http.Request) error {
	tid, adv, err := m.svc.resolveAdvanceToken(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		return err
	}
	if err := httpx.CheckModuleFor(r.Context(), tid); err != nil {
		return err
	}
	var in struct {
		Provider  string `json:"provider"`
		ReturnURL string `json:"return_url"`
	}
	if err := httpx.DecodeOptional(r, &in); err != nil {
		return err
	}
	if len(in.ReturnURL) > 1000 {
		return apperr.Invalid("invalid return_url", apperr.Field("return_url", "too_long", "at most 1000 characters"))
	}
	out, err := m.svc.startPayment(r.Context(), tid, adv, strings.ToLower(strings.TrimSpace(in.Provider)), in.ReturnURL)
	return httpx.Reply(w, out, err)
}
