package pilot

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"html/template"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// The phone path (task C5): every approver of an approval gets a link of their own by email and SMS,
//
//	GET  /public/v1/pilot/decide/{token}   the proposal (HTML; JSON with Accept: application/json) — never decides
//	POST /public/v1/pilot/decide/{token}   decision=approve|reject (form or JSON): decides once
//
// The token is the capability: "<payload>.<signature>", the payload (version, workspace, link id, expiry) signed with
// OWLETLY_LINK_SECRET (the previous secrets verify too, a rotation), so nothing secret is stored; the link row
// (pilot.approval_links) makes it single use and names its approver. It works until the approval's expiry, once, and
// only while its approver is still an active owner or admin who holds the action's permission: the decision is made in
// their name through the same checks as the console's (decideApproval). One tap approves or rejects — except money
// out, which the link only rejects: approving it needs a signed-in console session (with two-step login above the
// two-step threshold), and the page says so with a link to the console's Approvals page. Every refusal of a bad,
// unknown or expired token is the same 404, so the route never says whether a link exists; the public mount's per-IP
// limit applies and the decide routes have a stricter one of their own (decideRate).

// DecidePath is the public route of an approver's link.
const DecidePath = "/public/v1/pilot/decide/"

// decideRate limits the link routes per client address (on top of the public mount's limit): a person opens a link
// and taps once; a script guessing tokens is stopped.
var decideRate = cache.Rate{Limit: 30, Per: time.Minute, Burst: 10}

const tokenVersion = 1

func linkPayload(tid, linkID uuid.UUID, exp int64) []byte {
	b := make([]byte, 0, 41)
	b = append(b, tokenVersion)
	b = append(b, tid[:]...)
	b = append(b, linkID[:]...)
	return binary.BigEndian.AppendUint64(b, uint64(exp))
}

// Purposes of the signed links: each signs its own prefix, so an approval link never works as a stop link (stoplink.go)
// or the other way round.
const (
	purposeApprovalLink = "pilot.approval_link:"
	purposeStopLink     = "pilot.stop_link:"
)

func linkSig(secret, purpose string, payload []byte) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(purpose))
	mac.Write(payload)
	return mac.Sum(nil)[:20]
}

// signedToken is "<payload>.<signature>" of a link (deterministic: a retried notification sends the same link).
func (s *service) signedToken(purpose string, tid, id uuid.UUID, expiresAt time.Time) string {
	p := linkPayload(tid, id, expiresAt.Unix())
	return base64.RawURLEncoding.EncodeToString(p) + "." + base64.RawURLEncoding.EncodeToString(linkSig(s.d.Config.LinkSecret, purpose, p))
}

// decideToken is an approver's link token.
func (s *service) decideToken(tid, linkID uuid.UUID, expiresAt time.Time) string {
	return s.signedToken(purposeApprovalLink, tid, linkID, expiresAt)
}

// decideURL is an approver's link on the API's public origin.
func (s *service) decideURL(tid, linkID uuid.UUID, expiresAt time.Time) string {
	return strings.TrimRight(s.d.Config.APIBaseURL(), "/") + DecidePath + s.decideToken(tid, linkID, expiresAt)
}

// parseToken verifies an approval link token's signature (current secret, then the previous ones) and expiry.
func (s *service) parseToken(tok string, now time.Time) (tid, linkID uuid.UUID, ok bool) {
	return s.parseSigned(purposeApprovalLink, tok, now)
}

// parseSigned verifies a signed link token of a purpose: the payload's workspace and id while it has not expired.
func (s *service) parseSigned(purpose, tok string, now time.Time) (tid, linkID uuid.UUID, ok bool) {
	p64, s64, found := strings.Cut(tok, ".")
	if !found || len(tok) > 200 {
		return uuid.Nil, uuid.Nil, false
	}
	payload, err1 := base64.RawURLEncoding.Strict().DecodeString(p64)
	sig, err2 := base64.RawURLEncoding.Strict().DecodeString(s64)
	if err1 != nil || err2 != nil || len(payload) != 41 || payload[0] != tokenVersion {
		return uuid.Nil, uuid.Nil, false
	}
	signed := false
	for _, secret := range append([]string{s.d.Config.LinkSecret}, s.d.Config.LinkSecretPrevious...) {
		if secret != "" && hmac.Equal(linkSig(secret, purpose, payload), sig) {
			signed = true // keep going: constant work whatever matches
		}
	}
	exp := int64(binary.BigEndian.Uint64(payload[33:]))
	if !signed || now.Unix() >= exp {
		return uuid.Nil, uuid.Nil, false
	}
	copy(tid[:], payload[1:17])
	copy(linkID[:], payload[17:33])
	return tid, linkID, true
}

// approvalLink is one row of pilot.approval_links.
type approvalLink struct {
	ID         uuid.UUID
	ApprovalID uuid.UUID
	UserID     uuid.UUID
	ExpiresAt  time.Time
	UsedAt     *time.Time
	Decision   *string
}

// LinkView is what an approver's link shows (GET, and the answer of the POST).
type LinkView struct {
	Workspace string   `json:"workspace"`
	Approver  string   `json:"approver"`
	Approval  Approval `json:"approval"`
	TitleBN   string   `json:"title_bn"`
	// Description is the action's catalogue description; Amount the amount it moves or commits, formatted.
	Description string   `json:"description"`
	Amount      string   `json:"amount,omitempty"`
	Reasons     []string `json:"reasons"`
	// Open: the link may still decide (unused, the approval pending and not past its time). CanApprove: one tap
	// approves it (not money out); SignInURL: where money out is approved (the console's Approvals page).
	Open       bool    `json:"open"`
	CanApprove bool    `json:"can_approve"`
	SignInURL  string  `json:"sign_in_url"`
	Used       bool    `json:"used"`
	Decision   *string `json:"decision,omitempty"` // what this link decided
	Done       string  `json:"done,omitempty"`     // the POST's outcome: approved | rejected
}

// resolveLink reads a link, its approval and the approval's proposal (any refusal: the same 404).
func (s *service) resolveLink(ctx context.Context, tok string) (uuid.UUID, approvalLink, Approval, Proposal, error) {
	notFound := apperr.NotFound("pilot.link", "link")
	now := s.d.Clock.Now()
	tid, linkID, ok := s.parseToken(tok, now)
	if !ok {
		return uuid.Nil, approvalLink{}, Approval{}, Proposal{}, notFound
	}
	var l approvalLink
	var a Approval
	var pr Proposal
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id, approval_id, user_id, expires_at, used_at, decision FROM pilot.approval_links
			WHERE tenant_id=$1 AND id=$2`, tid, linkID).Scan(&l.ID, &l.ApprovalID, &l.UserID, &l.ExpiresAt, &l.UsedAt, &l.Decision); err != nil {
			return err
		}
		var err error
		if a, err = s.st.approval(ctx, tx, tid, l.ApprovalID, false); err != nil {
			return err
		}
		pr, err = s.st.proposal(ctx, tx, tid, a.ProposalID, false)
		return err
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || apperr.IsNotFound(err) {
			return uuid.Nil, approvalLink{}, Approval{}, Proposal{}, notFound
		}
		return uuid.Nil, approvalLink{}, Approval{}, Proposal{}, err
	}
	if !now.Before(l.ExpiresAt) {
		return uuid.Nil, approvalLink{}, Approval{}, Proposal{}, notFound
	}
	return tid, l, a, pr, nil
}

// approverOf is the link's approver as a principal: an active owner or admin of the workspace now (403 otherwise),
// with the permissions of their roles over the catalogue's and pilot's own (the only ones a decision checks).
func (s *service) approverOf(ctx context.Context, tid uuid.UUID, l approvalLink) (httpx.Principal, error) {
	return s.memberPrincipal(ctx, tid, l.UserID)
}

// memberPrincipal is a link's person as a principal (the approval and the stop links): an active owner or admin of the
// workspace now (403 approver_left otherwise), with the permissions of their roles over the catalogue's and pilot's own.
func (s *service) memberPrincipal(ctx context.Context, tid, userID uuid.UUID) (httpx.Principal, error) {
	wm, err := ports.Get[contracts.WorkspaceMembers](s.d.Ports)
	if err != nil {
		return httpx.Principal{}, apperr.Unavailable("members_unavailable", "the workspace's members are not available")
	}
	m, ok, err := wm.Member(ctx, tid, userID)
	if err != nil {
		return httpx.Principal{}, err
	}
	if !ok || !slices.ContainsFunc(m.Roles, func(r string) bool { return slices.Contains(approverRoles, r) }) {
		return httpx.Principal{}, apperr.Forbidden("approver_left", "this link's approver no longer approves the autopilot in this workspace")
	}
	keys := []string{PermRead, PermApprove, PermStop}
	for _, a := range catalogue {
		keys = append(keys, a.Permission)
	}
	return httpx.Principal{UserID: m.ID, TenantID: tid, Roles: m.Roles, Name: m.Name, Email: m.Email,
		Permissions: rbac.Build(keys).ForRoles(m.Roles), BranchIDs: m.BranchIDs}, nil
}

func (s *service) linkView(ctx context.Context, tid uuid.UUID, l approvalLink, a Approval, pr Proposal, approver string) LinkView {
	now := s.d.Clock.Now()
	v := LinkView{Approver: approver, Approval: a, TitleBN: titleBN[a.Action], Reasons: pr.Reasons, Used: l.UsedAt != nil, Decision: l.Decision,
		SignInURL: strings.TrimRight(s.d.Config.ConsoleBaseURL(), "/") + "/pilot/approvals?approval=" + a.ID.String()}
	if act, ok := ActionByCode(a.Action); ok {
		v.Description = act.Description
	}
	if a.AmountMinor != nil && a.Currency != nil {
		v.Amount = money.New(*a.AmountMinor, *a.Currency).Format()
	}
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if prof, err := ws.Profile(ctx, tid); err == nil {
			v.Workspace = prof.Name
		}
	}
	v.Open = l.UsedAt == nil && a.Status == ApprovalPending && now.Before(a.ExpiresAt)
	v.CanApprove = v.Open && !a.MoneyOut
	if a.Status == ApprovalPending && !now.Before(a.ExpiresAt) {
		v.Approval.Status = ApprovalExpired // the expiry job has not run yet: the link is dead already
	}
	return v
}

// PublicRoutes implements module.PublicRouter (/public/v1/pilot): the approvers' links and the digest's stop links.
func (m *Module) PublicRoutes(r chi.Router) {
	limit := httpx.RateLimitByIP(m.deps.Cache, "public:pilot:decide", decideRate)
	r.With(limit).Get("/decide/{token}", m.decidePage)
	r.With(limit).Post("/decide/{token}", m.decidePost)
	// the digest's stop link (task C7, stoplink.go)
	r.With(limit).Get("/stop/{token}", m.stopPage)
	r.With(limit).Post("/stop/{token}", m.stopPost)
}

func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json") || strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
}

func linkHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
}

// decidePage is GET /public/v1/pilot/decide/{token}: it shows the proposal and the buttons; it never decides (a mail
// scanner or a link preview that opens the link changes nothing).
func (m *Module) decidePage(w http.ResponseWriter, r *http.Request) {
	linkHeaders(w)
	s, ctx := m.svc, r.Context()
	tid, l, a, pr, err := s.resolveLink(ctx, chi.URLParam(r, "token"))
	if err != nil {
		m.linkError(w, r, err)
		return
	}
	name := ""
	if wm, err := ports.Get[contracts.WorkspaceMembers](s.d.Ports); err == nil {
		if mem, ok, err := wm.Member(ctx, tid, l.UserID); err == nil && ok {
			name = mem.Name
		}
	}
	m.linkAnswer(w, r, http.StatusOK, s.linkView(ctx, tid, l, a, pr, name), "")
}

// decidePost is POST /public/v1/pilot/decide/{token} with decision=approve|reject (a form field, or JSON
// {"decision": ...}) and an optional reason: decides once, in the approver's name.
func (m *Module) decidePost(w http.ResponseWriter, r *http.Request) {
	linkHeaders(w)
	s, ctx := m.svc, r.Context()
	tid, l, a, _, err := s.resolveLink(ctx, chi.URLParam(r, "token"))
	if err != nil {
		m.linkError(w, r, err)
		return
	}
	var in struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		if err := httpx.Decode(r, &in); err != nil {
			m.linkError(w, r, err)
			return
		}
	} else {
		if err := r.ParseForm(); err != nil {
			m.linkError(w, r, apperr.BadRequest("invalid_form", "the form could not be read"))
			return
		}
		in.Decision, in.Reason = r.PostForm.Get("decision"), r.PostForm.Get("reason")
	}
	if in.Decision != "approve" && in.Decision != "reject" {
		m.linkError(w, r, apperr.Invalid("invalid decision", apperr.Field("decision", "invalid", "approve | reject")))
		return
	}
	if l.UsedAt != nil {
		m.linkError(w, r, errLinkUsed)
		return
	}
	p, err := s.approverOf(ctx, tid, l)
	if err != nil {
		m.linkError(w, r, err)
		return
	}
	linkID := l.ID
	ctx = httpx.WithPrincipal(ctx, p) // the audit rows name the approver
	if _, err := s.decideApproval(ctx, tid, p, a.ID, decision{approve: in.Decision == "approve", via: ViaLink, reason: in.Reason, linkID: &linkID}); err != nil {
		m.linkError(w, r, err)
		return
	}
	// read it back: the page shows what was decided
	tid, l, a, pr, err := s.resolveLink(ctx, chi.URLParam(r, "token"))
	if err != nil {
		m.linkError(w, r, err)
		return
	}
	done := ApprovalRejected
	if in.Decision == "approve" {
		done = ApprovalApproved
	}
	v := s.linkView(ctx, tid, l, a, pr, p.Name)
	v.Done = done
	m.linkAnswer(w, r, http.StatusOK, v, "")
}

// linkError answers a refusal: problem+json for a JSON client, the page with the message otherwise.
func (m *Module) linkError(w http.ResponseWriter, r *http.Request, err error) {
	ae := apperr.From(err)
	if wantsJSON(r) {
		httpx.Problem(w, r, err)
		return
	}
	status := ae.Status()
	msg := ae.Message
	if status >= 500 {
		msg = "Owletly could not open this link just now. Try again in a minute."
	}
	if ae.Kind == apperr.KindNotFound {
		msg = "This link is not valid any more: it was used, it expired, or it was never sent. Open the approvals in Owletly."
	}
	m.linkAnswer(w, r, status, LinkView{SignInURL: strings.TrimRight(m.svc.d.Config.ConsoleBaseURL(), "/") + "/pilot/approvals"}, msg)
}

func (m *Module) linkAnswer(w http.ResponseWriter, r *http.Request, status int, v LinkView, msg string) {
	if wantsJSON(r) {
		_ = httpx.JSON(w, status, v)
		return
	}
	var buf bytes.Buffer
	if err := decideTpl.Execute(&buf, map[string]any{"V": v, "Error": msg}); err != nil {
		httpx.Problem(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

var decideTpl = template.Must(template.New("decide").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex"><title>Owletly autopilot · approval</title>
<style>
body{font-family:system-ui,"Noto Sans Bengali",sans-serif;background:#f4f6f6;color:#14201f;margin:0;padding:16px;line-height:1.45}
main{max-width:520px;margin:0 auto;background:#fff;border-radius:14px;padding:20px;box-shadow:0 1px 3px rgba(0,0,0,.12)}
h1{font-size:19px;margin:0 0 4px} .bn{color:#3b4a48} .muted{color:#5b6b69;font-size:14px} .amount{font-size:22px;font-weight:650;margin:10px 0}
.badge{display:inline-block;border-radius:999px;padding:2px 10px;font-size:13px;background:#fff1d6;color:#7a4b00;margin:4px 4px 0 0}
.row{display:flex;gap:10px;margin-top:18px;flex-wrap:wrap} form{flex:1;min-width:140px;margin:0}
button,a.btn{display:block;width:100%;box-sizing:border-box;text-align:center;padding:12px;border-radius:10px;font-weight:600;font-size:16px;cursor:pointer;text-decoration:none}
button.ok{background:#239588;border:1px solid #239588;color:#fff} button.no,a.btn{background:#fff;border:1px solid #9aa8a6;color:#14201f}
.note{background:#f0f6f5;border-radius:10px;padding:10px 12px;margin-top:14px;font-size:14px} .err{background:#fdecec;color:#8a1c1c}
</style></head><body><main>
{{with .Error}}<p class="note err" role="alert">{{.}}</p>{{if $.V.SignInURL}}<p><a class="btn" href="{{$.V.SignInURL}}">Open the approvals in Owletly · Owletly-তে অনুমোদন দেখুন</a></p>{{end}}{{else}}{{with .V}}
<p class="muted">{{if .Workspace}}{{.Workspace}} · {{end}}Owletly autopilot · অটোপাইলট</p>
<h1>{{.Approval.Title}}</h1>{{if .TitleBN}}<p class="bn" lang="bn">{{.TitleBN}}</p>{{end}}
{{if .Amount}}<p class="amount">{{.Amount}}</p>{{end}}
<p class="muted">{{.Description}}</p>
{{if .Approval.MoneyOut}}<span class="badge">Money out · টাকা বাইরে যায়</span>{{end}}{{if .Approval.TwoStep}}<span class="badge">Two-step login · দুই ধাপের লগইন</span>{{end}}
{{if .Done}}<p class="note" role="status">{{if eq .Done "approved"}}Approved: the autopilot does it now, as you allowed. · অনুমোদিত: অটোপাইলট এখনই কাজটি করবে।{{else}}Rejected: nothing is done. · বাতিল: কিছুই করা হবে না।{{end}}</p>
{{else if .Open}}
<p class="muted">Waits for an answer until {{.Approval.ExpiresAt.Format "2 Jan 2006, 15:04 MST"}}; this link works once. · এই লিঙ্ক একবারই কাজ করে।</p>
<div class="row">
{{if .CanApprove}}<form method="post" action=""><input type="hidden" name="decision" value="approve"><button class="ok" type="submit">Approve · অনুমোদন</button></form>{{end}}
<form method="post" action=""><input type="hidden" name="decision" value="reject"><button class="no" type="submit">Reject · বাতিল</button></form>
</div>
{{if not .CanApprove}}<p class="note">Money leaves your business with this action, so it is approved only after you sign in to Owletly{{if .Approval.TwoStep}} with two-step login{{end}}. · এই কাজে টাকা বাইরে যায়, তাই Owletly-তে সাইন ইন করেই অনুমোদন করা যায়।</p>
<p><a class="btn" href="{{.SignInURL}}">Sign in to approve · সাইন ইন করে অনুমোদন</a></p>{{end}}
{{else}}<p class="note" role="status">{{if .Used}}This link was already used{{if .Decision}} ({{.Decision}}){{end}}.{{else if eq .Approval.Status "approved"}}Already approved{{with .Approval.DecidedByName}} by {{.}}{{end}}.{{else if eq .Approval.Status "rejected"}}Already rejected{{with .Approval.DecidedByName}} by {{.}}{{end}}.{{else}}Nobody answered in time: nothing was done.{{end}} · এই অনুমোদনের সিদ্ধান্ত হয়ে গেছে।</p>
<p><a class="btn" href="{{.SignInURL}}">Open the approvals in Owletly · Owletly-তে অনুমোদন দেখুন</a></p>{{end}}
{{end}}{{end}}
</main></body></html>`))
