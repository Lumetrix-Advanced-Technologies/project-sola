package pilot

import (
	"bytes"
	"html/template"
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

// The digest's stop link (task C7): every owner and admin's daily digest carries a link of their own,
//
//	GET  /public/v1/pilot/stop/{token}   what stopping does, and whether it is stopped (HTML; JSON with Accept) — never stops
//	POST /public/v1/pilot/stop/{token}   stops it: every policy off and the flag off (safety.go stop), in that person's name
//
// The token is the workspace, the person and the expiry (StopLinkTTL) signed with OWLETLY_LINK_SECRET under its own
// purpose (an approval link never works here), so nothing is stored. It is not single use: stopping twice changes
// nothing more. Stopping only ever switches things OFF, so it is one tap with no sign-in, while its person is still an
// active owner or admin of the workspace (403 approver_left otherwise). Releasing a stop needs an owner signed in. A
// bad, tampered or expired token is 404, and the decide routes' per-address limit applies.

// StopPath is the public route of a stop link.
const StopPath = "/public/v1/pilot/stop/"

// StopLinkTTL is how long a digest's stop link works (two digests' worth).
const StopLinkTTL = 48 * time.Hour

// stopURL is a person's stop link on the API's public origin.
func (s *service) stopURL(tid, userID uuid.UUID, expiresAt time.Time) string {
	return strings.TrimRight(s.d.Config.APIBaseURL(), "/") + StopPath + s.signedToken(purposeStopLink, tid, userID, expiresAt)
}

// StopLinkView is what a stop link shows (GET, and the answer of the POST).
type StopLinkView struct {
	Workspace  string `json:"workspace"`
	Person     string `json:"person"`
	Enabled    bool   `json:"enabled"` // the flag pilot.enabled now
	Stopped    bool   `json:"stopped"` // a stop not yet released
	Done       bool   `json:"done,omitempty"`
	ConsoleURL string `json:"console_url"`
}

func (s *service) stopLinkView(r *http.Request, tid uuid.UUID, person string) StopLinkView {
	ctx := r.Context()
	v := StopLinkView{Person: person, Enabled: s.d.Flags.Enabled(ctx, tid, FlagEnabled),
		ConsoleURL: strings.TrimRight(s.d.Config.ConsoleBaseURL(), "/") + "/pilot/policies"}
	if st, err := s.currentStop(ctx, tid); err == nil && st != nil {
		v.Stopped = true
	}
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if prof, err := ws.Profile(ctx, tid); err == nil {
			v.Workspace = prof.Name
		}
	}
	return v
}

func (m *Module) stopLinkPerson(r *http.Request) (uuid.UUID, httpx.Principal, error) {
	tid, userID, ok := m.svc.parseSigned(purposeStopLink, chi.URLParam(r, "token"), m.svc.d.Clock.Now())
	if !ok {
		return uuid.Nil, httpx.Principal{}, apperr.NotFound("pilot.link", "link")
	}
	p, err := m.svc.memberPrincipal(r.Context(), tid, userID)
	return tid, p, err
}

// stopPage is GET /public/v1/pilot/stop/{token}: it explains and offers the button; it never stops (a link preview
// changes nothing).
func (m *Module) stopPage(w http.ResponseWriter, r *http.Request) {
	linkHeaders(w)
	tid, p, err := m.stopLinkPerson(r)
	if err != nil {
		m.stopLinkError(w, r, err)
		return
	}
	m.stopLinkAnswer(w, r, http.StatusOK, m.svc.stopLinkView(r, tid, p.Name), "")
}

// stopPost is POST /public/v1/pilot/stop/{token}: stops the autopilot in the link's person's name.
func (m *Module) stopPost(w http.ResponseWriter, r *http.Request) {
	linkHeaders(w)
	tid, p, err := m.stopLinkPerson(r)
	if err != nil {
		m.stopLinkError(w, r, err)
		return
	}
	ctx := httpx.WithPrincipal(r.Context(), p) // the audit rows name the person
	if _, err := m.svc.stop(ctx, tid, p, StopViaLink, "from the daily digest's link"); err != nil {
		m.stopLinkError(w, r, err)
		return
	}
	v := m.svc.stopLinkView(r.WithContext(ctx), tid, p.Name)
	v.Done = true
	m.stopLinkAnswer(w, r, http.StatusOK, v, "")
}

func (m *Module) stopLinkError(w http.ResponseWriter, r *http.Request, err error) {
	ae := apperr.From(err)
	if wantsJSON(r) {
		httpx.Problem(w, r, err)
		return
	}
	msg := ae.Message
	if ae.Status() >= 500 {
		msg = "Owletly could not open this link just now. Try again in a minute, or stop the autopilot in Owletly."
	}
	if ae.Kind == apperr.KindNotFound {
		msg = "This link is not valid any more: it expired or was never sent. Stop the autopilot in Owletly instead."
	}
	m.stopLinkAnswer(w, r, ae.Status(), StopLinkView{ConsoleURL: strings.TrimRight(m.svc.d.Config.ConsoleBaseURL(), "/") + "/pilot/policies"}, msg)
}

func (m *Module) stopLinkAnswer(w http.ResponseWriter, r *http.Request, status int, v StopLinkView, msg string) {
	if wantsJSON(r) {
		_ = httpx.JSON(w, status, v)
		return
	}
	var buf bytes.Buffer
	if err := stopTpl.Execute(&buf, map[string]any{"V": v, "Error": msg}); err != nil {
		httpx.Problem(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

var stopTpl = template.Must(template.New("stop").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex"><title>Owletly autopilot · stop</title>
<style>
body{font-family:system-ui,"Noto Sans Bengali",sans-serif;background:#f4f6f6;color:#14201f;margin:0;padding:16px;line-height:1.45}
main{max-width:520px;margin:0 auto;background:#fff;border-radius:14px;padding:20px;box-shadow:0 1px 3px rgba(0,0,0,.12)}
h1{font-size:19px;margin:0 0 4px} .muted{color:#5b6b69;font-size:14px}
button,a.btn{display:block;width:100%;box-sizing:border-box;text-align:center;padding:12px;border-radius:10px;font-weight:600;font-size:16px;cursor:pointer;text-decoration:none;margin-top:14px}
button.stop{background:#b42318;border:1px solid #b42318;color:#fff} a.btn{background:#fff;border:1px solid #9aa8a6;color:#14201f}
.note{background:#f0f6f5;border-radius:10px;padding:10px 12px;margin-top:14px;font-size:14px} .err{background:#fdecec;color:#8a1c1c}
</style></head><body><main>
{{with .Error}}<p class="note err" role="alert">{{.}}</p>{{else}}{{with .V}}
<p class="muted">{{if .Workspace}}{{.Workspace}} · {{end}}Owletly autopilot · অটোপাইলট</p>
<h1>Stop the autopilot · অটোপাইলট বন্ধ করুন</h1>
{{if .Done}}<p class="note" role="status">Stopped: every action is off and the autopilot does nothing more. An owner can release it in Owletly; each action is then switched on again one by one. · বন্ধ হয়েছে: সব কাজ বন্ধ, অটোপাইলট আর কিছুই করবে না।</p>
{{else if .Stopped}}<p class="note" role="status">The autopilot is stopped already. · অটোপাইলট আগেই বন্ধ করা হয়েছে।</p>
{{else}}<p class="muted">One tap switches every autopilot action off for the whole workspace, at once. Nothing it already did is undone. · এক ট্যাপে পুরো ওয়ার্কস্পেসের সব অটোপাইলট কাজ এখনই বন্ধ হবে।</p>
<form method="post" action=""><button class="stop" type="submit">Stop the autopilot now · এখনই বন্ধ করুন</button></form>{{end}}
{{end}}{{end}}
<a class="btn" href="{{.V.ConsoleURL}}">Open the autopilot in Owletly · Owletly-তে অটোপাইলট দেখুন</a>
</main></body></html>`))
