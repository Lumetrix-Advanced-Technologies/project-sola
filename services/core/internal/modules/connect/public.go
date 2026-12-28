package connect

import (
	"bytes"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Public routes /public/v1/connect (no auth; rate-limited by the router):
//
//	GET  /oauth/callback       the platforms' OAuth redirect (code + state); 303 to the console. Only the browser that
//	                           started the request (its binding cookie) completes it at once; any other gets
//	                           ?connect=confirm&confirm=<token> for the starter to confirm (consent.go)
//	POST /oauth/callback       key-grant platforms (WooCommerce) POST the keys server-to-server; they wait for the
//	                           browser's return (GET above) or the starter's confirmation
//	GET  /simulator/consent    the commerce simulator's TEST consent page (simulator mode only)
//	POST /simulator/consent    the owner's decision on it; 303 to the OAuth callback
//	GET  /l/{slug}?v=          a catalog landing link: 303 to a fresh checkout link for the visitor (landing.go)
//
// Hooks /hooks/connect/{platform} (and /hooks/connect/simulator) receive signed webhooks (webhooks.go).

// PublicRoutes implements module.PublicRouter.
func (m *Module) PublicRoutes(r chi.Router) {
	r.Get("/oauth/callback", m.callback)
	r.Post("/oauth/callback", m.callbackPost)
	r.Get("/simulator/consent", httpx.H(m.consentPage))
	r.Post("/simulator/consent", httpx.H(m.consentDecision))
	r.Get("/l/{slug}", m.landing) // catalog landing links (landing.go)
}

// Hooks implements module.HookRouter.
func (m *Module) Hooks(r chi.Router) {
	r.Post("/{platform}", httpx.H(m.hook))
}

func securityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
}

// callback redirects (303) to the console with ?connect=connected|error; a request that cannot be routed at all
// (unknown state) answers a problem document instead (no redirect target is known).
func (m *Module) callback(w http.ResponseWriter, r *http.Request) {
	securityHeaders(w)
	q := r.URL.Query()
	name, bind := takeBindCookie(r, q.Get("state")) // consent binding (consent.go)
	redirectURI := ""
	next, err := m.svc.callback(r.Context(), q, nil, "redirect", bind, func(st stateRow) { redirectURI = st.RedirectURI })
	if name != "" { // single use: expired with the attributes Start set it with (EDGE-12)
		expireBindCookie(w, r, name, redirectURI)
	}
	if err != nil {
		httpx.Problem(w, r, err)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (m *Module) callbackPost(w http.ResponseWriter, r *http.Request) {
	securityHeaders(w)
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		httpx.Problem(w, r, apperr.BadRequest("invalid_body", "cannot read body"))
		return
	}
	if _, err := m.svc.Callback(r.Context(), r.URL.Query(), body, "key_post", ""); err != nil {
		httpx.Problem(w, r, err)
		return
	}
	_ = httpx.OK(w, map[string]string{"status": "ok"})
}

func (m *Module) simulatedOnly() error {
	if !m.svc.d.Integr.Simulated() {
		return apperr.NotFound("route", nil)
	}
	return nil
}

func (m *Module) consentOrigin(r *http.Request) string {
	cfg, err := m.svc.settings(r.Context(), uuid.Nil)
	if err != nil {
		return ""
	}
	return strings.TrimRight(cfg.CallbackBaseURL, "/")
}

func (m *Module) consentPage(w http.ResponseWriter, r *http.Request) error {
	if err := m.simulatedOnly(); err != nil {
		return err
	}
	sim := m.svc.d.Integr.CommerceSimulator()
	v, err := sim.ConsentPage(r.URL.Query(), m.consentOrigin(r))
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := commerce.RenderConsent(&buf, v, commerce.ConsentPath); err != nil {
		return apperr.Internal(err)
	}
	securityHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	_, err = w.Write(buf.Bytes())
	return err
}

func (m *Module) consentDecision(w http.ResponseWriter, r *http.Request) error {
	if err := m.simulatedOnly(); err != nil {
		return err
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		return apperr.BadRequest("invalid_form", "cannot read the form")
	}
	sim := m.svc.d.Integr.CommerceSimulator()
	v, err := sim.ConsentPage(r.PostForm, m.consentOrigin(r))
	if err != nil {
		return err
	}
	next, err := sim.Approve(commerce.ConsentDecision{View: v, Allow: r.PostForm.Get("decision") == "allow", ShopName: r.PostForm.Get("shop_name"),
		OtherAccount: r.PostForm.Get("account_choice") == "other"})
	if err != nil {
		return err
	}
	securityHeaders(w)
	http.Redirect(w, r, next, http.StatusSeeOther)
	return nil
}

func (m *Module) hook(w http.ResponseWriter, r *http.Request) error {
	status, err := m.svc.Ingest(r.Context(), chi.URLParam(r, "platform"), r)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]string{"status": status})
}
