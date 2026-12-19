package checkout

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// PublicRoutes is mounted at /public/v1/checkout (no auth, per-IP rate limit, kill switch). The signed
// token in the path is the only credential; the tenant is read from it, never from the request.
func (m *Module) PublicRoutes(r chi.Router) {
	r.Use(publicHeaders)
	r.Get("/links/{token}", httpx.H(m.publicGetLink))
	r.Post("/links/{token}/quote", httpx.H(m.publicQuote))
	r.Post("/links/{token}/submit", httpx.H(m.publicSubmit))
	r.Get("/orders/{token}/status", httpx.H(m.publicStatus))
	r.Post("/orders/{token}/pay", httpx.H(m.publicRetryPayment))
	r.Post("/orders/{token}/cod", httpx.H(m.publicChooseCOD))
	// the shop's own content (BUG-0600): a policy's text, and the advance-fee page's consent before pay
	r.Get("/links/{token}/policies/{kind}", httpx.H(m.publicPolicy))
	r.Post("/links/{token}/consent", httpx.H(m.publicConsent))
}

// Routes is mounted at /v1/checkout (authenticated, tenant from the credential, module guard).
func (m *Module) Routes(r chi.Router) {
	r.With(httpx.Require(PermRead)).Get("/links", httpx.H(m.listLinks))
	r.With(httpx.Require(PermRead)).Get("/links/{id}", httpx.H(m.getLink))
	r.With(httpx.Require(PermLinkManage)).Post("/links", httpx.H(m.createLink))
	r.With(httpx.Require(PermLinkManage)).Post("/links/{id}/revoke", httpx.H(m.revokeLink))
	r.With(httpx.Require(PermRead)).Get("/stats", httpx.H(m.stats))
	r.With(httpx.Require(PermRead)).Get("/meta", httpx.H(m.meta))
	r.With(httpx.Require(PermSettings)).Put("/settings", httpx.H(m.putSettings))
	// the shop's details and policies on its pages (BUG-0600)
	r.With(httpx.Require(PermRead)).Get("/shop", httpx.H(m.getShop))
	r.With(httpx.Require(PermRead)).Get("/shop/templates", httpx.H(m.shopTemplates))
	r.With(httpx.Require(PermSettings)).Put("/shop/details", httpx.H(m.putShopDetails))
	r.With(httpx.Require(PermSettings)).Put("/shop/policies/{kind}", httpx.H(m.putShopPolicy))
	r.With(httpx.Require(PermSettings)).Delete("/shop/policies/{kind}", httpx.H(m.deleteShopPolicy))
}

// getShop answers the shop's details, published policies and setup checklist (BUG-0600).
func (m *Module) getShop(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.Shop(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// shopTemplates answers the plain policy templates, filled with the shop's details (?lang=en|bn).
func (m *Module) shopTemplates(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.Templates(r.Context(), tid, r.URL.Query().Get("lang"))
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// putShopDetails replaces the shop's legal name, address, phone and e-mail.
func (m *Module) putShopDetails(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in ShopDetailsInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.UpdateShopDetails(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// putShopPolicy publishes a new version of one policy.
func (m *Module) putShopPolicy(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in PublishPolicyInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.PublishPolicy(r.Context(), tid, chi.URLParam(r, "kind"), in)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// deleteShopPolicy takes a policy off the shop's pages.
func (m *Module) deleteShopPolicy(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.WithdrawPolicy(r.Context(), tid, chi.URLParam(r, "kind"))
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// putSettings changes the checkout settings a workspace owns (merchantSettingKeys); every other key stays with
// the operator (403 setting_operator_only). Answers with the effective settings.
func (m *Module) putSettings(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var patch map[string]any
	if err := httpx.Decode(r, &patch); err != nil {
		return err
	}
	cfg, err := m.svc.UpdateMerchantSettings(r.Context(), tid, patch)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"settings": cfg})
}

// publicHeaders hardens every public response: nothing cacheable (the payload is per customer), no
// referrer (the URL is a bearer secret), no sniffing (security.md §4.3).
func publicHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Pragma", "no-cache")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func metaOf(r *http.Request) reqMeta {
	return reqMeta{IP: httpx.ClientIP(r.Context()), UserAgent: r.UserAgent()}
}

// ---------------------------------------------------------------------------------------------------
// Public handlers
// ---------------------------------------------------------------------------------------------------

func (m *Module) publicGetLink(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.PublicView(r.Context(), chi.URLParam(r, "token"), metaOf(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) publicQuote(w http.ResponseWriter, r *http.Request) error {
	var in QuoteRequest
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.Quote(r.Context(), chi.URLParam(r, "token"), in, metaOf(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) publicSubmit(w http.ResponseWriter, r *http.Request) error {
	var in SubmitRequest
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.Submit(r.Context(), chi.URLParam(r, "token"), in, metaOf(r))
	if err != nil {
		return err
	}
	if out.Replayed {
		return httpx.OK(w, out)
	}
	return httpx.Created(w, out)
}

// publicRetryPayment opens a new online payment for a pay-first order whose last attempt failed.
func (m *Module) publicRetryPayment(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.RetryOnline(r.Context(), chi.URLParam(r, "token"), metaOf(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// publicChooseCOD switches a pay-first order that was not paid to cash on delivery.
func (m *Module) publicChooseCOD(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.ChooseCOD(r.Context(), chi.URLParam(r, "token"), metaOf(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) publicPolicy(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.PublicPolicy(r.Context(), chi.URLParam(r, "token"), chi.URLParam(r, "kind"))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) publicConsent(w http.ResponseWriter, r *http.Request) error {
	var in ConsentRequest
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.RecordAdvanceConsent(r.Context(), chi.URLParam(r, "token"), in, metaOf(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) publicStatus(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.OrderStatus(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// ---------------------------------------------------------------------------------------------------
// Tenant handlers
// ---------------------------------------------------------------------------------------------------

func (m *Module) listLinks(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cur, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var after linkCursor
	hasCursor, err := httpx.DecodeCursor(cur, &after)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := linkFilter{Purpose: q.Get("purpose"), Channel: q.Get("channel"), State: q.Get("state")}
	if f.Purpose != "" && !ValidPurpose(f.Purpose) {
		return apperr.Invalid("invalid filter", apperr.Field("purpose", "invalid", "unknown purpose"))
	}
	switch f.State {
	case "", StateOpen, StateSubmitted, StateExpired, StateRevoked:
	default:
		return apperr.Invalid("invalid filter", apperr.Field("state", "invalid", "state must be open, submitted, expired or revoked"))
	}
	if f.OrderID, err = httpx.QueryUUID(r, "order_id"); err != nil {
		return err
	}
	if f.ContactID, err = httpx.QueryUUID(r, "contact_id"); err != nil {
		return err
	}
	switch q.Get("sandbox") {
	case "true", "false":
		b := q.Get("sandbox") == "true"
		f.Sandbox = &b
	case "":
	default:
		return apperr.Invalid("invalid filter", apperr.Field("sandbox", "invalid", "sandbox must be true or false"))
	}
	var cp *linkCursor
	if hasCursor {
		cp = &after
	}
	rows, err := m.svc.List(r.Context(), tid, f, cp, limit)
	if err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context(), tid)
	if err != nil {
		return err
	}
	withURL := httpx.MustPrincipal(r.Context()).Can(PermLinkManage)
	views := make([]LinkView, len(rows))
	for i, l := range rows {
		views[i] = m.svc.view(l, cfg, withURL)
	}
	return httpx.OK(w, httpx.NewPage(views, limit, func(v LinkView) any { return linkCursor{At: v.CreatedAt, ID: v.ID} }))
}

func (m *Module) getLink(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	out, err := m.svc.Get(r.Context(), tid, id, httpx.MustPrincipal(r.Context()).Can(PermLinkManage))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// CreateLinkRequest is the body of POST /v1/checkout/links (staff-created links: share one in a chat, or
// send a draft order's confirmation link). Advance-fee and live links are issued by their modules.
type CreateLinkRequest struct {
	Purpose        string               `json:"purpose"` // checkout (default) | order_status
	Cart           []contracts.CartLine `json:"cart"`
	OrderID        *uuid.UUID           `json:"order_id"`
	ContactID      *uuid.UUID           `json:"contact_id"`
	Channel        contracts.Channel    `json:"channel"`
	TTLMinutes     int                  `json:"ttl_minutes"` // 0 = the link_ttl_hours setting
	ConversationID string               `json:"conversation_id"`
	CampaignID     string               `json:"campaign_id"`
	AdID           string               `json:"ad_id"`
	PostID         string               `json:"post_id"`
	Note           string               `json:"note"`
}

// CreatedLink is the response of a staff link creation.
type CreatedLink struct {
	Link LinkView `json:"link"`
	URL  string   `json:"url"`
}

func (m *Module) createLink(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in CreateLinkRequest
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	purpose := in.Purpose
	if purpose == "" {
		purpose = PurposeCheckout
	}
	if purpose != PurposeCheckout && purpose != PurposeOrderStatus {
		return apperr.Unprocessable("purpose_not_allowed", "staff can create checkout and order_status links; advance-fee and live links are issued by owlERP Shield and owlLIVE")
	}
	if in.TTLMinutes < 0 || in.TTLMinutes > 8760*60 {
		return apperr.Invalid("invalid link", apperr.Field("ttl_minutes", "out_of_range", "ttl_minutes must be between 0 and 525600"))
	}
	if err := m.svc.checkReferences(r.Context(), tid, purpose, in); err != nil {
		return err
	}
	li := contracts.LinkInput{Purpose: purpose, OrderID: in.OrderID, ContactID: in.ContactID, Channel: in.Channel,
		ConversationID: in.ConversationID, Cart: in.Cart, TTL: minutes(in.TTLMinutes)}
	src := &LinkSource{CampaignID: cleanText(in.CampaignID, maxRefLen), AdID: cleanText(in.AdID, maxRefLen), PostID: cleanText(in.PostID, maxRefLen),
		Note: cleanText(in.Note, maxNoteLen)}
	out, err := m.svc.Issue(r.Context(), tid, li, issueOpts{Source: src})
	if err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.Created(w, CreatedLink{Link: m.svc.view(out.Link, cfg, true), URL: out.URL})
}

func (m *Module) revokeLink(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	l, err := m.svc.RevokeOne(r.Context(), tid, id, strings.TrimSpace(in.Reason))
	if err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, m.svc.view(l, cfg, false))
}

func (m *Module) stats(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	days, err := httpx.QueryInt(r, "days", 30)
	if err != nil {
		return err
	}
	if days < 1 || days > 366 {
		return apperr.Invalid("invalid window", apperr.Field("days", "out_of_range", "days must be between 1 and 366"))
	}
	includeSandbox := r.URL.Query().Get("include_sandbox") == "true"
	out, err := m.svc.Stats(r.Context(), tid, days, includeSandbox)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// Meta is the response of GET /v1/checkout/meta: what the console needs to build its forms.
type Meta struct {
	Purposes        []string   `json:"purposes"`
	Creatable       []string   `json:"creatable_purposes"`
	PaymentMethods  []string   `json:"payment_methods"`
	Settings        Settings   `json:"settings"`
	VouchersEnabled bool       `json:"vouchers_enabled"`
	BaseURL         string     `json:"base_url"`
	Districts       []District `json:"districts"`
	Divisions       []Division `json:"divisions"`
	// Payment is what a cart link's page offers right now (country pack, payment_methods, ready online providers).
	Payment *PublicPayment `json:"payment"`
}

func (m *Module) meta(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, Meta{Purposes: Purposes, Creatable: []string{PurposeCheckout, PurposeOrderStatus}, PaymentMethods: AllPaymentMethods,
		Settings: cfg, VouchersEnabled: m.deps.Flags.Enabled(r.Context(), tid, FlagVouchers), BaseURL: m.svc.baseURL(cfg),
		Districts: Districts, Divisions: Divisions, Payment: m.svc.paymentChoices(r.Context(), tid, cfg)})
}
