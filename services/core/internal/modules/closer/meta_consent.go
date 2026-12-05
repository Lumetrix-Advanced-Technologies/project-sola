package closer

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// The simulator's TEST consent page for one-click Meta connect (ADR-0012 simulator pattern): it stands in for the
// Facebook Login for Business dialog (pick Pages and Instagram accounts) and the WhatsApp Embedded Signup popup (pick
// a number), so dev and e2e connect without Meta. Served only in simulator mode at
// GET|POST /public/v1/closer/meta/consent?state=… (the state is the only credential: hashed, single use, 15 minutes).
// The decision redirects (303) to the session's return URL with ?meta=<kind>&state=&code= (WhatsApp also waba_id,
// phone_number_id, business_id) exactly like the console's JS SDK callback receives them; the console then posts
// them to /v1/connect/meta/<kind>/complete. Every line says TEST; it never asks for a password.

// MetaConsentPath is the TEST consent page (public router of closer).
const MetaConsentPath = "/public/v1/closer/meta/consent"

var metaStateRe = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)

// PublicRoutes implements module.PublicRouter (/public/v1/closer).
func (m *Module) PublicRoutes(r chi.Router) {
	r.Get("/meta/consent", httpx.H(m.metaConsentPage))
	r.Post("/meta/consent", httpx.H(m.metaConsentDecision))
	m.dataDeletionRoutes(r) // meta_data_deletion.go
}

func consentHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
}

type consentView struct {
	State    string
	Kind     string
	Shop     string
	Pages    []channel.MetaSimPage
	Numbers  []channel.MetaSimNumber
	Done     bool
	Denied   bool
	Code     string
	WABAID   string
	PhoneID  string
	Business string
}

var consentTpl = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>TEST · Meta consent (owletly simulator)</title>
<style>
body{font-family:system-ui,sans-serif;background:#f5f6f8;color:#1c1e21;margin:0;padding:24px}
main{max-width:520px;margin:0 auto;background:#fff;border-radius:12px;padding:24px;box-shadow:0 1px 3px rgba(0,0,0,.12)}
.test{background:#fff4ce;border:1px solid #e0b100;border-radius:8px;padding:8px 12px;font-weight:600;margin-bottom:16px}
h1{font-size:20px;margin:0 0 8px} fieldset{border:1px solid #dadde1;border-radius:8px;margin:12px 0;padding:8px 12px}
label{display:block;padding:6px 0} small{color:#606770} .row{display:flex;gap:8px;margin-top:16px}
button{flex:1;padding:10px;border-radius:6px;border:1px solid #1877f2;background:#1877f2;color:#fff;font-weight:600;cursor:pointer}
button.secondary{background:#fff;color:#1877f2} code{word-break:break-all;background:#f0f2f5;padding:2px 4px;border-radius:4px}
</style></head><body><main>
<div class="test">TEST — owletly Meta simulator. No real Facebook, Instagram or WhatsApp account is used.</div>
{{if .Done}}
  {{if .Denied}}<h1>TEST: connection cancelled</h1><p>Nothing was shared with owletly.</p>
  {{else}}<h1>TEST: consent recorded</h1>
  <p>Post these values to <code>/v1/connect/meta/{{.Kind}}/complete</code> (the console does it for you):</p>
  <p>state: <code>{{.State}}</code></p><p>code: <code>{{.Code}}</code></p>
  {{if .PhoneID}}<p>waba_id: <code>{{.WABAID}}</code> · phone_number_id: <code>{{.PhoneID}}</code> · business_id: <code>{{.Business}}</code></p>{{end}}
  {{end}}
{{else}}
<h1>{{if eq .Kind "whatsapp"}}TEST: connect a WhatsApp number{{else}}TEST: connect Facebook Pages &amp; Instagram{{end}}</h1>
<p><small>owletly (TEST app) asks to manage messages{{if eq .Kind "facebook"}}, comments and webhooks of the Pages and Instagram accounts you choose{{else}} of the WhatsApp Business number you choose; the shop's own WhatsApp account pays for its conversations{{end}}.</small></p>
<form method="post" action="">
<input type="hidden" name="state" value="{{.State}}">
{{if eq .Kind "whatsapp"}}
<fieldset><legend>TEST WhatsApp numbers of {{.Shop}}</legend>
{{range $i, $n := .Numbers}}<label><input type="radio" name="phone_number_id" value="{{$n.PhoneNumberID}}" {{if eq $i 0}}checked{{end}}> {{$n.Display}} — {{$n.VerifiedName}}</label>{{end}}
</fieldset>
{{else}}
<fieldset><legend>TEST Pages</legend>
{{range .Pages}}<label><input type="checkbox" name="page_ids" value="{{.ID}}" checked> {{.Name}} <small>({{.Category}})</small></label>{{end}}
</fieldset>
<fieldset><legend>TEST Instagram accounts</legend>
{{range .Pages}}{{if .Instagram}}<label><input type="checkbox" name="ig_ids" value="{{.Instagram.ID}}" checked> @{{.Instagram.Username}} <small>(linked to {{.Name}})</small></label>{{end}}{{end}}
</fieldset>
{{end}}
<div class="row"><button class="secondary" type="submit" name="decision" value="deny">Cancel</button>
<button type="submit" name="decision" value="allow">TEST: Allow</button></div>
</form>
{{end}}
</main></body></html>`))

// consentSession resolves the state of the consent page to its tenant and open session (simulator only).
func (s *service) consentSession(ctx context.Context, state string) (uuid.UUID, metaSession, error) {
	if !s.simulated() {
		return uuid.Nil, metaSession{}, apperr.NotFound("route", nil)
	}
	if !metaStateRe.MatchString(state) {
		return uuid.Nil, metaSession{}, apperr.BadRequest("invalid_state", "the consent link is invalid")
	}
	hash := metaStateHash(state)
	var tid *uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT closer.meta_session_route($1, $2)`, hash, s.now()).Scan(&tid)
	}); err != nil {
		return uuid.Nil, metaSession{}, err
	}
	if tid == nil {
		return uuid.Nil, metaSession{}, apperr.Unprocessable("meta_session_invalid", "this consent link expired or was used; start again in owletly")
	}
	var sess metaSession
	err := s.d.DB.InTenantReadTx(ctx, *tid, func(tx pgx.Tx) error {
		var ok bool
		var err error
		sess, ok, err = s.st.metaSessionByHash(ctx, tx, hash, false)
		if err == nil && !ok {
			err = apperr.Unprocessable("meta_session_invalid", "this consent link expired or was used; start again in owletly")
		}
		return err
	})
	return *tid, sess, err
}

func (m *Module) renderConsent(w http.ResponseWriter, v consentView) error {
	var buf bytes.Buffer
	if err := consentTpl.Execute(&buf, v); err != nil {
		return apperr.Internal(err)
	}
	consentHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, err := w.Write(buf.Bytes())
	return err
}

func (m *Module) metaConsentPage(w http.ResponseWriter, r *http.Request) error {
	s := m.svc
	state := r.URL.Query().Get("state")
	tid, sess, err := s.consentSession(r.Context(), state)
	if err != nil {
		return err
	}
	world := channel.SimulatedMetaWorld(tid.String(), s.tenantName(r.Context(), tid))
	return m.renderConsent(w, consentView{State: state, Kind: sess.Kind, Shop: s.tenantName(r.Context(), tid), Pages: world.Pages, Numbers: world.Numbers})
}

func (m *Module) metaConsentDecision(w http.ResponseWriter, r *http.Request) error {
	s := m.svc
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		return apperr.BadRequest("invalid_form", "cannot read the form")
	}
	state := r.PostForm.Get("state")
	tid, sess, err := s.consentSession(ctx, state)
	if err != nil {
		return err
	}
	if sess.Decision != "" {
		return apperr.Conflict("meta_consent_decided", "this consent was already answered; start again in owletly")
	}
	shop := s.tenantName(ctx, tid)
	world := channel.SimulatedMetaWorld(tid.String(), shop)
	allow := r.PostForm.Get("decision") == "allow"
	grant := channel.MetaSimGrant{Kind: sess.Kind, Seed: tid.String(), Shop: shop}
	if allow {
		if grant.Nonce, err = randomURLToken(12); err != nil {
			return apperr.Internal(err)
		}
		switch sess.Kind {
		case contracts.MetaKindWhatsApp:
			n, ok := world.Number(r.PostForm.Get("phone_number_id"))
			if !ok {
				return apperr.Invalid("choose a number", apperr.Field("phone_number_id", "required", "pick one of the TEST numbers"))
			}
			grant.WABA, grant.Phone = n.WABAID, n.PhoneNumberID
		default:
			for _, id := range r.PostForm["page_ids"] {
				if _, ok := world.Page(id); !ok || slices.Contains(grant.Pages, id) {
					return apperr.Invalid("unknown page", apperr.Field("page_ids", "invalid", "pick TEST pages from the list"))
				}
				grant.Pages = append(grant.Pages, id)
			}
			for _, id := range r.PostForm["ig_ids"] {
				ok := false
				for _, pid := range grant.Pages {
					if p, _ := world.Page(pid); p.Instagram != nil && p.Instagram.ID == id {
						ok = true
					}
				}
				if !ok {
					return apperr.Invalid("unknown Instagram account", apperr.Field("ig_ids", "invalid", "an Instagram account needs its page"))
				}
				grant.Instagram = append(grant.Instagram, id)
			}
			if len(grant.Pages) == 0 {
				return apperr.Invalid("choose a page", apperr.Field("page_ids", "required", "pick at least one TEST page"))
			}
		}
	}
	code, decision, codeHash := "", "denied", ""
	if allow {
		code, decision = channel.SimMetaCode(grant), "allowed"
		codeHash = metaCodeHash(code)
	}
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		ok, err := s.st.setMetaSessionConsent(ctx, tx, sess.ID, decision, codeHash, grant)
		if err == nil && !ok {
			err = apperr.Conflict("meta_consent_decided", "this consent was already answered; start again in owletly")
		}
		return err
	}); err != nil {
		return err
	}
	q := url.Values{"meta": {sess.Kind}, "state": {state}}
	view := consentView{State: state, Kind: sess.Kind, Done: true, Denied: !allow, Code: code}
	if allow {
		q.Set("code", code)
		if sess.Kind == contracts.MetaKindWhatsApp {
			n, _ := world.Number(grant.Phone)
			q.Set("waba_id", n.WABAID)
			q.Set("phone_number_id", n.PhoneNumberID)
			q.Set("business_id", n.BusinessID)
			view.WABAID, view.PhoneID, view.Business = n.WABAID, n.PhoneNumberID, n.BusinessID
		}
	} else {
		q.Set("error", "access_denied")
	}
	if sess.ReturnURL == "" {
		return m.renderConsent(w, view)
	}
	u, err := url.Parse(sess.ReturnURL)
	if err != nil {
		return m.renderConsent(w, view)
	}
	cur := u.Query()
	for k, vs := range q {
		cur[k] = vs
	}
	u.RawQuery = cur.Encode()
	consentHeaders(w)
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
	return nil
}
