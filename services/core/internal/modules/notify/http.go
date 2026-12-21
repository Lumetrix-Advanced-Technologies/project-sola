package notify

import (
	"errors"
	"html/template"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Permissions. Preferences and feedback are self-service for every signed-in member (no permission: each person
// manages only their own); the workspace's delivery log shows other members' addresses, so it needs
// notify.messages.inspect (owners and admins; its verb is not a read verb on purpose, so viewers do not get it).
const PermMessagesInspect = "notify.messages.inspect"

// routes is /v1/notify (authenticated; platform tier: operators without a workspace may send feedback).
func (m *Module) routes(r chi.Router) {
	h := httpx.H
	r.Get("/preferences", h(m.getPreferences))
	r.Put("/preferences", h(m.putPreferences))
	r.Post("/preferences/phone", h(m.startPhone))
	r.Post("/preferences/phone/verify", h(m.verifyPhone))
	r.Delete("/preferences/phone", h(m.removePhone))
	r.With(httpx.Require(PermMessagesInspect)).Get("/messages", h(m.listMessages))
	r.Post("/feedback", h(m.postFeedback))
	r.Get("/feedback", h(m.listMyFeedback))
	r.Post("/feedback/seen", h(m.feedbackSeen))
	r.Put("/feedback/{id}/screenshot", h(m.putScreenshot))
	r.Get("/feedback/{id}/screenshot", h(m.getScreenshot))
}

// person returns the signed-in person (not an API key).
func person(r *http.Request) (httpx.Principal, error) {
	p := httpx.MustPrincipal(r.Context())
	if p.UserID == uuid.Nil || p.IsAPIKey() {
		return p, apperr.Forbidden("user_required", "this endpoint is for signed-in people, not API keys")
	}
	return p, nil
}

// member returns the signed-in person inside a workspace.
func member(r *http.Request) (httpx.Principal, error) {
	p, err := person(r)
	if err != nil {
		return p, err
	}
	if p.TenantID == uuid.Nil {
		return p, apperr.Forbidden("tenant_required", "notification preferences belong to a workspace; switch to one first")
	}
	return p, nil
}

func (m *Module) getPreferences(w http.ResponseWriter, r *http.Request) error {
	p, err := member(r)
	if err != nil {
		return err
	}
	v, err := m.svc.preferencesView(r.Context(), p.TenantID, p.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) putPreferences(w http.ResponseWriter, r *http.Request) error {
	p, err := member(r)
	if err != nil {
		return err
	}
	var in PreferencesPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.updatePreferences(r.Context(), p.TenantID, p.UserID, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) startPhone(w http.ResponseWriter, r *http.Request) error {
	p, err := member(r)
	if err != nil {
		return err
	}
	var in struct {
		Phone  string `json:"phone"`
		Locale string `json:"locale"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.startPhoneVerification(r.Context(), p.TenantID, p.UserID, in.Phone, in.Locale)
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusAccepted, out)
}

func (m *Module) verifyPhone(w http.ResponseWriter, r *http.Request) error {
	p, err := member(r)
	if err != nil {
		return err
	}
	var in struct {
		Code string `json:"code"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.verifyPhone(r.Context(), p.TenantID, p.UserID, strings.TrimSpace(in.Code))
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) removePhone(w http.ResponseWriter, r *http.Request) error {
	p, err := member(r)
	if err != nil {
		return err
	}
	v, err := m.svc.removePhone(r.Context(), p.TenantID, p.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// listMessages is the workspace's delivery log (newest first).
func (m *Module) listMessages(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	before, beforeID, err := decodeCursor(cursor)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := MessageFilter{Channel: q.Get("channel"), Status: q.Get("status"), Template: q.Get("template"), Before: before, BeforeID: beforeID, Limit: limit}
	var out []Message
	err = m.deps.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		out, err = m.svc.st.listMessages(r.Context(), tx, f)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(out, limit, func(x Message) any { return map[string]any{"t": x.CreatedAt, "id": x.ID} }))
}

func (m *Module) postFeedback(w http.ResponseWriter, r *http.Request) error {
	p, err := person(r)
	if err != nil {
		return err
	}
	var in FeedbackInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	f, err := m.svc.submitFeedback(r.Context(), p, in, r.UserAgent())
	if err != nil {
		return err
	}
	// ack: the automatic triage's acknowledgement in the tester's language (D-1127), with where the report went
	return httpx.Created(w, map[string]any{"id": f.ID, "status": f.Status, "created_at": f.CreatedAt,
		"screenshot_upload": "/v1/notify/feedback/" + f.ID.String() + "/screenshot", "ack": f.Update,
		"kind": f.Kind, "severity": f.Severity, "area": f.Area, "team": f.Team})
}

// feedbackSeen records that the person read the updates on their reports (POST /v1/notify/feedback/seen).
func (m *Module) feedbackSeen(w http.ResponseWriter, r *http.Request) error {
	p, err := person(r)
	if err != nil {
		return err
	}
	n, err := m.svc.markFeedbackSeen(r.Context(), tenantPtr(p.TenantID), p.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"seen": n})
}

func (m *Module) listMyFeedback(w http.ResponseWriter, r *http.Request) error {
	p, err := person(r)
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	out, err := m.svc.myFeedback(r.Context(), p, limit, cursor)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) putScreenshot(w http.ResponseWriter, r *http.Request) error {
	p, err := person(r)
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	cfg := m.svc.settings(r.Context(), p.TenantID)
	limit := int64(cfg.Feedback.MaxScreenshotKB)*1024 + 1
	data, err := io.ReadAll(io.LimitReader(r.Body, limit))
	if err != nil {
		return apperr.BadRequest("invalid_body", "could not read the image")
	}
	if err := m.svc.attachScreenshot(r.Context(), p, id, data); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) getScreenshot(w http.ResponseWriter, r *http.Request) error {
	p, err := person(r)
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var own bool
	err = m.svc.inScope(r.Context(), tenantPtr(p.TenantID), func(tx pgx.Tx) error {
		f, err := m.svc.st.feedback(r.Context(), tx, id, false)
		if err != nil {
			return err
		}
		own = f.UserID == p.UserID && deref(f.TenantID) == p.TenantID
		return nil
	})
	if err != nil {
		return err
	}
	if !own {
		return apperr.NotFound("feedback", id)
	}
	sh, err := desk{m.svc}.FeedbackScreenshot(r.Context(), id)
	if err != nil {
		return err
	}
	serveImage(w, sh)
	return nil
}

// --- hooks (/hooks/notify) -----------------------------------------------------------------------------------

func (m *Module) hooks(r chi.Router) {
	r.Post("/sms/{provider}", httpx.H(m.smsHook))
}

// smsHook takes a provider's signed delivery report or reply (Twilio, the Android gateway, the simulator).
func (m *Module) smsHook(w http.ResponseWriter, r *http.Request) error {
	name := chi.URLParam(r, "provider")
	parser, ok := m.svc.tr.receipts[name]
	if !ok {
		return apperr.NotFound("sms provider", name)
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		return apperr.BadRequest("invalid_body", "could not read the body")
	}
	rcs, err := parser.ParseReceipts(r, body, m.svc.now())
	if errors.Is(err, messaging.ErrBadSignature) {
		return apperr.Unauthorized("invalid signature")
	}
	if err != nil {
		return apperr.BadRequest("invalid_receipt", "the receipt could not be read")
	}
	if m.svc.replayedCallback(r.Context(), name, r, body) {
		rcs = nil // a signed callback seen before (a replay inside the signature's time window): acknowledged, not applied
	}
	if err := m.svc.applyReceipts(r.Context(), name, rcs); err != nil {
		return err
	}
	if name == messaging.ProviderTwilio {
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Response></Response>`))
		return nil
	}
	return httpx.NoContent(w)
}

// --- public (/public/v1/notify) ------------------------------------------------------------------------------

func (m *Module) publicRoutes(r chi.Router) {
	r.Get("/unsubscribe", m.unsubscribePage)
	r.Post("/unsubscribe", m.unsubscribePost)
}

var unsubPage = template.Must(template.New("u").Parse(`<!doctype html>
<html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex"><title>Owletly</title></head>
<body style="font-family:-apple-system,'Segoe UI',Roboto,'Noto Sans Bengali',Arial,sans-serif;background:#F3F8F7;color:#0E2E32;padding:32px">
<main style="max-width:480px;margin:auto;background:#fff;border-radius:12px;padding:28px">
<h1 style="font-size:20px">Owletly</h1>
<p>{{.Message}}</p>
{{if .Token}}<form method="post" action="?t={{.Token}}"><button type="submit" style="background:#239588;color:#fff;border:0;border-radius:8px;padding:10px 18px;font-weight:600">{{.Button}}</button></form>{{end}}
<p style="font-size:13px;color:#415F62">Lumetrix · Owletly team</p>
</main></body></html>`))

func writePage(w http.ResponseWriter, status int, data map[string]any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_ = unsubPage.Execute(w, data)
}

var unsubCopy = map[string]map[string]string{
	"en": {"confirm": "Stop these Owletly emails? Account and security messages still arrive.", "button": "Stop these emails",
		"done": "Done: you will not receive these emails any more. You can turn them back on in the console's notification settings.",
		"bad":  "This link is invalid or has expired."},
	"bn": {"confirm": "এই Owletly ইমেইলগুলো বন্ধ করবেন? অ্যাকাউন্ট ও নিরাপত্তার বার্তা আসতে থাকবে।", "button": "এ ধরনের ইমেইল বন্ধ করুন",
		"done": "সম্পন্ন: এ ধরনের ইমেইল আর পাঠানো হবে না। কনসোলের নোটিফিকেশন সেটিংসে আবার চালু করতে পারেন।",
		"bad":  "লিংকটি সঠিক নয় বা এর মেয়াদ শেষ।"},
}

func pageLang(r *http.Request) string {
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "bn") {
		return "bn"
	}
	return "en"
}

// unsubscribePage confirms first: link scanners follow GET links, so only a POST changes anything.
func (m *Module) unsubscribePage(w http.ResponseWriter, r *http.Request) {
	lang := pageLang(r)
	tok := r.URL.Query().Get("t")
	if _, err := m.svc.parseUnsubscribe(tok); err != nil {
		writePage(w, http.StatusBadRequest, map[string]any{"Lang": lang, "Message": unsubCopy[lang]["bad"]})
		return
	}
	writePage(w, http.StatusOK, map[string]any{"Lang": lang, "Message": unsubCopy[lang]["confirm"], "Button": unsubCopy[lang]["button"], "Token": tok})
}

// unsubscribePost applies the opt-out (the page's button, or a mail client's RFC 8058 one-click POST).
func (m *Module) unsubscribePost(w http.ResponseWriter, r *http.Request) {
	lang := pageLang(r)
	u, err := m.svc.parseUnsubscribe(r.URL.Query().Get("t"))
	if err != nil {
		writePage(w, http.StatusBadRequest, map[string]any{"Lang": lang, "Message": unsubCopy[lang]["bad"]})
		return
	}
	if err := httpx.CheckModuleFor(r.Context(), u.TenantID); err != nil && apperr.From(err).Code == "module_killed" {
		httpx.Problem(w, r, err)
		return
	}
	if err := m.svc.applyUnsubscribe(r.Context(), u); err != nil {
		httpx.Problem(w, r, err)
		return
	}
	writePage(w, http.StatusOK, map[string]any{"Lang": lang, "Message": unsubCopy[lang]["done"]})
}
