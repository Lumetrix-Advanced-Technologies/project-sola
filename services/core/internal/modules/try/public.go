package try

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// publicRoutes mounts the unauthenticated customer API at /public/v1/try. The tenant comes from the signed
// link token (never from the URL or body); every response is private and uncacheable. The platform
// has already applied the per-IP rate limit and the global kill switch; the tenant's enablement, suspension
// and tenant-level kill switch are checked per request (httpx.CheckModuleFor) once the token names the tenant.
func (m *Module) publicRoutes(r chi.Router) {
	r.Use(noStore)
	r.Get("/experiences/{token}", httpx.H(m.publicExperience))
	r.Post("/experiences/{token}/events", httpx.H(m.publicEvent))
	r.Post("/experiences/{token}/checkout", httpx.H(m.publicCheckout))
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		next.ServeHTTP(w, r)
	})
}

func metaOf(r *http.Request) clientMeta {
	return clientMeta{IP: httpx.ClientIP(r.Context()), UserAgent: r.UserAgent()}
}

func (m *Module) publicExperience(w http.ResponseWriter, r *http.Request) error {
	e, err := m.svc.Experience(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		return err
	}
	return httpx.OK(w, e)
}

func (m *Module) publicEvent(w http.ResponseWriter, r *http.Request) error {
	var in EventInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	res, err := m.svc.RecordEvent(r.Context(), chi.URLParam(r, "token"), in, metaOf(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) publicCheckout(w http.ResponseWriter, r *http.Request) error {
	var in CheckoutInput
	if r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	res, err := m.svc.Checkout(r.Context(), chi.URLParam(r, "token"), in, metaOf(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}
