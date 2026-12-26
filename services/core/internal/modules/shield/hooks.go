package shield

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Provider webhooks (/hooks/shield/...). Providers post without our tenant: the tenant is resolved
// from the provider reference through shield.route_get (SECURITY DEFINER), then the body is verified
// with that tenant's credentials by the adapter. Unsigned updates are only hints (D-057): courier
// statuses are pulled with Track, wallet payments are always verified server-side.

const maxHookBody = 256 << 10

// Hooks implements module.HookRouter.
func (m *Module) Hooks(r chi.Router) {
	r.Post("/courier/{provider}", httpx.H(m.courierHook))
	r.Post("/telephony", httpx.H(m.telephonyHook))
	r.Post("/bkash", httpx.H(m.walletHook("bkash")))
	r.Post("/nagad", httpx.H(m.walletHook("nagad")))
	r.Get("/bkash/callback", httpx.H(m.walletCallback("bkash")))
	r.Get("/nagad/callback", httpx.H(m.walletCallback("nagad")))
}

func readBody(r *http.Request) ([]byte, error) { return httpx.ReadBody(r, maxHookBody) }

// refsIn collects candidate provider references from a JSON webhook body (any provider's field
// names), in the priority order of keys — never in map order: the first reference that resolves
// decides the tenant, so the order must be deterministic (top-level fields before nested ones).
func refsIn(body []byte, keys ...string) []string {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return nil
	}
	found := make([][]string, len(keys))
	var walk func(v map[string]any, depth int)
	walk = func(v map[string]any, depth int) {
		var nested []map[string]any
		for k, x := range v {
			ref := ""
			switch t := x.(type) {
			case string:
				ref = t
			case float64:
				ref = strings.TrimSuffix(strings.TrimRight(strings.TrimRight(jsonNum(t), "0"), "."), ".")
			case map[string]any:
				if depth < 2 {
					nested = append(nested, t)
				}
				continue
			}
			if ref == "" {
				continue
			}
			for i, want := range keys {
				if strings.EqualFold(k, want) {
					found[i] = append(found[i], ref)
				}
			}
		}
		for _, n := range nested {
			walk(n, depth+1)
		}
	}
	walk(m, 0)
	var out []string
	for _, refs := range found {
		out = append(out, refs...)
	}
	return out
}

func jsonNum(f float64) string {
	b, _ := json.Marshal(f)
	return string(b)
}

func ack(w http.ResponseWriter, status string) error {
	return httpx.OK(w, map[string]string{"status": status})
}

func (m *Module) courierHook(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	provider := chi.URLParam(r, "provider")
	if !contains(courierProviders, provider) {
		return apperr.NotFound("courier", provider)
	}
	body, err := readBody(r)
	if err != nil {
		return err
	}
	// Only courier-issued references route a webhook: merchant refs are order numbers, identical
	// across tenants ("SO-2026-000001"), so they are neither registered nor looked up.
	refs := refsIn(body, "tracking_id", "tracking_code", "trackingNumber", "tracking_number", "consignment_id")
	tenantID, _, err := lookupRoute(ctx, m.svc.d.DB, "courier", provider, refs...)
	if err != nil {
		return err
	}
	if tenantID == uuid.Nil {
		inc(m.svc.met.webhooks, "courier", "unknown")
		return ack(w, "ignored") // not ours (or purged): 200 so the provider stops retrying
	}
	if err := httpx.CheckModuleFor(ctx, tenantID); err != nil {
		return err // killed: 503 → the courier retries after release (D-059)
	}
	cfg, err := m.svc.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	prov, err := m.svc.d.Integr.Courier(provider, cfg.Credentials.Provider(provider))
	if err != nil {
		return err
	}
	hdr := r.Header.Clone()
	hdr.Del(courier.HookTokenHeader)
	if tok := r.URL.Query().Get("token"); tok != "" { // providers that authenticate by a token in the callback URL (RedX)
		hdr.Set(courier.HookTokenHeader, tok)
	}
	up, err := prov.ParseStatusWebhook(body, hdr)
	if err != nil {
		inc(m.svc.met.webhooks, "courier", "rejected")
		return err
	}
	if err := m.svc.courierWebhook(ctx, tenantID, provider, up); err != nil {
		if apperr.IsNotFound(err) {
			return ack(w, "ignored")
		}
		return err
	}
	return ack(w, "ok")
}

func (m *Module) telephonyHook(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	body, err := readBody(r)
	if err != nil {
		return err
	}
	refs := refsIn(body, "id", "call_id", "callId")
	var tenantID uuid.UUID
	provider := ""
	for _, p := range telephonyProviders {
		t, _, err := lookupRoute(ctx, m.svc.d.DB, "telephony", p, refs...)
		if err != nil {
			return err
		}
		if t != uuid.Nil {
			tenantID, provider = t, p
			break
		}
	}
	if tenantID == uuid.Nil {
		inc(m.svc.met.webhooks, "telephony", "unknown")
		return ack(w, "ignored")
	}
	if err := httpx.CheckModuleFor(ctx, tenantID); err != nil {
		return err
	}
	ctx = sysCtx(ctx)
	cfg, err := m.svc.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	prov, err := m.svc.d.Integr.Telephony(provider, cfg.Credentials.Provider(provider))
	if err != nil {
		return err
	}
	call, err := prov.ParseResultWebhook(body, r.Header)
	if err != nil {
		inc(m.svc.met.webhooks, "telephony", "rejected")
		return err
	}
	vc, err := db.TenantRead(ctx, m.svc.d.DB, tenantID, func(tx pgx.Tx) (VoiceCall, error) {
		return m.svc.st.callByProviderIDRead(ctx, tx, provider, call.ID)
	})
	if err != nil {
		if apperr.IsNotFound(err) {
			return ack(w, "ignored")
		}
		return err
	}
	inc(m.svc.met.webhooks, "telephony", "applied")
	if err := m.svc.applyCallResult(ctx, tenantID, cfg, vc.ID, call, vc.Polls); err != nil {
		return err
	}
	return ack(w, "ok")
}

// walletHook is a wallet IPN: a hint, verified with the wallet before anything changes.
func (m *Module) walletHook(provider string) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		body, err := readBody(r)
		if err != nil {
			return err
		}
		refs := refsIn(body, "payment_id", "paymentID", "payment_ref_id", "paymentReferenceId")
		tenantID, ref, err := lookupRoute(ctx, m.svc.d.DB, "wallet", provider, refs...)
		if err != nil {
			return err
		}
		if tenantID == uuid.Nil {
			inc(m.svc.met.webhooks, provider, "unknown")
			return ack(w, "ignored")
		}
		if err := httpx.CheckModuleFor(ctx, tenantID); err != nil {
			return err
		}
		cfg, err := m.svc.settings(ctx, tenantID)
		if err != nil {
			return err
		}
		prov, err := m.svc.d.Integr.Wallet(provider, cfg.Credentials.Provider(provider))
		if err != nil {
			return err
		}
		ev, err := prov.ParseWebhook(body, r.Header)
		if err != nil {
			inc(m.svc.met.webhooks, provider, "rejected")
			return err
		}
		if ev.PaymentID != "" {
			ref = ev.PaymentID
		}
		out, err := m.svc.confirmWalletPayment(ctx, tenantID, provider, ref, false)
		if err != nil {
			if apperr.IsNotFound(err) {
				return ack(w, "ignored")
			}
			return err
		}
		inc(m.svc.met.webhooks, provider, "applied")
		return ack(w, out.Status)
	}
}

// walletCallback is where the wallet sends the customer back after paying (bKash:
// ?paymentID=&status=success|failure|cancel, Nagad: ?payment_ref_id=&status=Success|Aborted).
// A "success" only triggers the server-side execute/verify; the customer is then redirected
// to the payment page (or gets JSON).
func (m *Module) walletCallback(provider string) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		q := r.URL.Query()
		ref := orDefault(q.Get("paymentID"), orDefault(q.Get("payment_ref_id"), q.Get("payment_id")))
		if ref == "" {
			return apperr.BadRequest("invalid_callback", "payment reference missing")
		}
		tenantID, _, err := lookupRoute(ctx, m.svc.d.DB, "wallet", provider, ref)
		if err != nil {
			return err
		}
		if tenantID == uuid.Nil {
			return apperr.NotFound("payment", nil)
		}
		if err := httpx.CheckModuleFor(ctx, tenantID); err != nil {
			return err
		}
		status := strings.ToLower(q.Get("status"))
		out, err := m.svc.confirmWalletPayment(ctx, tenantID, provider, ref, status == "success")
		if err != nil {
			return err
		}
		return answerPayment(w, r, out.Status, out.OrderID, out.ReturnURL)
	}
}

// answerPayment answers a payer back from the wallet: a redirect to returnURL with ?payment=status, or (asked for
// JSON, or with no page to return to) {"status", "order_id"}.
func answerPayment(w http.ResponseWriter, r *http.Request, status string, orderID uuid.UUID, returnURL string) error {
	if returnURL != "" && !wantsJSON(r) {
		u, perr := url.Parse(returnURL)
		if perr == nil {
			qq := u.Query()
			qq.Set("payment", status)
			u.RawQuery = qq.Encode()
			http.Redirect(w, r, u.String(), http.StatusFound)
			return nil
		}
	}
	return httpx.OK(w, map[string]string{"status": status, "order_id": orderID.String()})
}

func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}
