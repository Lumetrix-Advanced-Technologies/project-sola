package pilot_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/pilot"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func (w *world) approvals(token, status string) pilot.ApprovalsView {
	w.t.Helper()
	rec := w.env.Do(w.t, "GET", "/v1/pilot/approvals?status="+status, token, nil)
	testkit.Status(w.t, rec, 200)
	return testkit.JSON[pilot.ApprovalsView](w.t, rec)
}

// approvalOf is the approval of a proposal, as the owner's inbox lists it.
func (w *world) approvalOf(proposal uuid.UUID) pilot.ApprovalView {
	w.t.Helper()
	for _, a := range w.approvals(w.owner, "all").Data {
		if a.ProposalID == proposal {
			return a
		}
	}
	w.t.Fatalf("no approval of proposal %s", proposal)
	return pilot.ApprovalView{}
}

func (w *world) decide(token string, id uuid.UUID, verb string, body any, want int, code string) pilot.ApprovalView {
	w.t.Helper()
	rec := w.env.Do(w.t, "POST", "/v1/pilot/approvals/"+id.String()+"/"+verb, token, body)
	if rec.Code != want || (code != "" && testkit.ProblemCode(rec) != code) {
		w.t.Fatalf("%s %s = %d %s, want %d %s", verb, id, rec.Code, rec.Body, want, code)
	}
	if want != 200 {
		return pilot.ApprovalView{}
	}
	return testkit.JSON[pilot.ApprovalView](w.t, rec)
}

var linkRe = regexp.MustCompile(`/public/v1/pilot/decide/[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)

// linksSent are the decide links notify queued for an approval request, by recipient address: kept apart from the
// stored body (notify.messages.links, BUG-1416) until the message is sent.
func (w *world) linksSent() map[string]string {
	w.t.Helper()
	out := map[string]string{}
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(w.ctx, `SELECT recipient, coalesce(links->>'action_url', '') FROM notify.messages WHERE template=$1 AND channel='email' ORDER BY created_at`,
			pilot.NotifyTemplate)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var to, body string
			if err := rows.Scan(&to, &body); err != nil {
				return err
			}
			out[to] = linkRe.FindString(body)
		}
		return rows.Err()
	}); err != nil {
		w.t.Fatal(err)
	}
	return out
}

var linkIP atomic.Int32

// link calls an approver's link from its own client address (the decide routes are limited per address).
func (w *world) link(method, path, form, accept string) *httptest.ResponseRecorder {
	w.t.Helper()
	return w.linkFrom(fmt.Sprintf("203.0.113.%d", linkIP.Add(1)%250+1), method, path, form, accept)
}

func (w *world) linkFrom(ip, method, path, form, accept string) *httptest.ResponseRecorder {
	w.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(form))
	req.RemoteAddr = "127.0.0.1:4000"
	req.Header.Set("X-Forwarded-For", ip)
	if form != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	rec := httptest.NewRecorder()
	w.env.Handler.ServeHTTP(rec, req)
	return rec
}

func (w *world) linkView(path string) pilot.LinkView {
	w.t.Helper()
	rec := w.link("GET", path, "", "application/json")
	testkit.Status(w.t, rec, 200)
	return testkit.JSON[pilot.LinkView](w.t, rec)
}

// approvalAudit counts the approval rows of a proposal by action, with their actor types.
func (w *world) approvalAudit(proposal uuid.UUID) map[string][]string {
	w.t.Helper()
	out := map[string][]string{}
	for _, r := range w.auditOf(proposal) {
		if r.resource == "pilot.approval" {
			out[r.action] = append(out[r.action], r.actorType)
		}
	}
	return out
}

// An "approve" proposal waits in the inbox and is told to every approver — the owner and an admin, each with a link
// of their own — and nothing runs. The console approves it with the action's permission: its job runs the command
// once as the agent principal; a second decision is refused. A rejection releases the day's budget it held. A person
// without pilot.approve (an accountant) or without the action's permission cannot decide; an approver's link opened
// with GET changes nothing.
func TestApprovalsInboxApproveAndReject(t *testing.T) {
	w := newWorld(t)
	const confirm = "sales.order.confirm"
	adminToken, adminID := w.member("admin@pilot.test", []string{"admin"})
	accountant, _ := w.member("books@pilot.test", []string{"accountant"})
	w.put(w.owner, confirm, map[string]any{"mode": "approve", "daily_count": 1}, 200, "")
	pid := w.product("AP-INBOX")
	o := w.draftOrder(pid)
	w.env.Drain(t)
	p := w.theProposal(pilot.RuleConfirmNewDraft, o)
	if p.Status != pilot.StatusAwaitingApproval {
		t.Fatalf("proposal %+v", p)
	}
	inbox := w.approvals(w.owner, "")
	if len(inbox.Data) != 1 || inbox.Pending != 1 || inbox.TTLHours != 24 {
		t.Fatalf("inbox %+v", inbox)
	}
	a := inbox.Data[0]
	if a.ProposalID != p.ID || a.Status != pilot.ApprovalPending || a.Action != confirm || a.MoneyOut || a.TwoStep || !a.CallerCanDecide ||
		a.Proposal.ID != p.ID || a.Title != "Confirm an order" || a.AmountMinor == nil || a.ExpiresAt.Sub(a.CreatedAt) != pilot.ApprovalTTL {
		t.Fatalf("approval %+v", a)
	}
	// the accountant sees it (pilot.read) but may not decide it
	if v := w.approvals(accountant, "pending"); len(v.Data) != 1 || v.Data[0].CallerCanDecide || v.Data[0].Blocked != "permission_denied" ||
		v.Data[0].Permission != pilot.PermApprove {
		t.Fatalf("accountant's view %+v", v.Data)
	}
	if v := w.approvals(accountant, "pending"); v.Pending != 0 {
		t.Fatalf("an accountant who cannot decide counts %d pending", v.Pending)
	}
	w.decide(accountant, a.ID, "approve", nil, 403, "permission_denied")
	w.runJobs()
	if s := w.order(o).Status; s != "draft" {
		t.Fatalf("an approval ran before anyone approved it: %s", s)
	}

	// every approver was told, each with their own link
	if n := w.env.RunJobs(t, pilot.JobNotifyApproval); n != 1 {
		t.Fatalf("%d notify jobs", n)
	}
	links := w.linksSent()
	if len(links) != 2 || links["owner@pilot.test"] == "" || links["admin@pilot.test"] == "" || links["owner@pilot.test"] == links["admin@pilot.test"] {
		t.Fatalf("links %v", links)
	}
	// a GET (a mail scanner, a link preview) shows it and decides nothing
	page := w.link("GET", links["admin@pilot.test"], "", "")
	if page.Code != 200 || !strings.Contains(page.Body.String(), "Confirm an order") || !strings.Contains(page.Body.String(), `value="approve"`) ||
		page.Header().Get("Cache-Control") != "no-store" || !strings.Contains(page.Header().Get("Content-Security-Policy"), "form-action 'self'") {
		t.Fatalf("page %d %s", page.Code, page.Body)
	}
	if v := w.linkView(links["admin@pilot.test"]); !v.Open || !v.CanApprove || v.Approval.Status != pilot.ApprovalPending || v.Workspace != "Pilot Test Ltd." {
		t.Fatalf("link view %+v", v)
	}
	if a := w.approvalOf(p.ID); a.Status != pilot.ApprovalPending {
		t.Fatalf("a GET decided: %+v", a)
	}

	// the owner approves in the console: queued, run once by its job as the agent principal
	got := w.decide(w.owner, a.ID, "approve", map[string]any{"reason": "a known customer"}, 200, "")
	if got.Status != pilot.ApprovalApproved || got.DecidedBy == nil || *got.DecidedBy != w.ownerID || got.DecidedVia == nil ||
		*got.DecidedVia != pilot.ViaConsole || got.Proposal.Status != pilot.StatusQueued || got.Reason != "a known customer" {
		t.Fatalf("approved %+v", got)
	}
	w.decide(adminToken, a.ID, "reject", nil, 409, "approval_decided")
	if n := w.runJobs(); n != 1 {
		t.Fatalf("%d execute jobs", n)
	}
	if pr := w.proposal(p.ID); pr.Status != pilot.StatusExecuted || pr.Attempts != 1 || w.executions(p.ID) != 1 || pr.Outcome != pilot.OutcomeApprove {
		t.Fatalf("after approval %+v", pr)
	}
	if s := w.order(o).Status; s == "draft" {
		t.Fatal("the approved proposal did not confirm the order")
	}
	if rows := w.approvalAudit(p.ID); len(rows[pilot.AuditApprovalRequested]) != 1 || rows[pilot.AuditApprovalRequested][0] != audit.ActorSystem ||
		len(rows[pilot.AuditApprovalApproved]) != 1 || rows[pilot.AuditApprovalApproved][0] != audit.ActorUser {
		t.Fatalf("audit %+v", rows)
	}
	// the admin's link of the decided approval decides nothing more
	if rec := w.link("POST", links["admin@pilot.test"], "decision=reject", ""); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "already approved") {
		t.Fatalf("link after the decision: %d %s", rec.Code, rec.Body)
	}
	if v := w.linkView(links["admin@pilot.test"]); v.Open || v.Approval.Status != pilot.ApprovalApproved || v.Approval.DecidedByName == "" {
		t.Fatalf("decided link view %+v", v)
	}

	// the day's count limit holds the approved one; a rejection releases it, so the next is asked again
	o2 := w.draftOrder(pid)
	w.env.Drain(t)
	if p2 := w.theProposal(pilot.RuleConfirmNewDraft, o2); p2.Status != pilot.StatusRefused {
		t.Fatalf("over the day's count %+v", p2)
	}
	w.put(w.owner, confirm, map[string]any{"mode": "approve", "daily_count": 2}, 200, "")
	o3 := w.draftOrder(pid)
	w.env.Drain(t)
	p3 := w.theProposal(pilot.RuleConfirmNewDraft, o3)
	a3 := w.approvalOf(p3.ID)
	rej := w.decide(adminToken, a3.ID, "reject", map[string]any{"reason": "the customer cancelled by phone"}, 200, "")
	if rej.Status != pilot.ApprovalRejected || rej.Proposal.Status != pilot.StatusRejected || *rej.DecidedBy != adminID ||
		!containsReason(rej.Proposal.Reasons, pilot.ReasonRejected) {
		t.Fatalf("rejected %+v", rej)
	}
	o4 := w.draftOrder(pid)
	w.env.Drain(t)
	if p4 := w.theProposal(pilot.RuleConfirmNewDraft, o4); p4.Status != pilot.StatusAwaitingApproval {
		t.Fatalf("a rejection held the day's budget: %+v", p4)
	}
	w.runJobs()
	if s := w.order(o3).Status; s != "draft" {
		t.Fatalf("a rejected proposal ran: %s", s)
	}
	if v := w.approvals(w.owner, "rejected"); len(v.Data) != 1 || v.Data[0].ID != a3.ID || v.Data[0].CallerCanDecide || v.Data[0].Blocked != "decided" {
		t.Fatalf("rejected list %+v", v.Data)
	}
	w.decide(w.owner, ids.New(), "approve", nil, 404, "")
	if rec := w.env.Do(t, "GET", "/v1/pilot/approvals?status=maybe", w.owner, nil); rec.Code != 422 && rec.Code != 400 {
		t.Fatalf("bad status filter %d", rec.Code)
	}
}

func containsReason(rs []string, r string) bool {
	for _, v := range rs {
		if v == r {
			return true
		}
	}
	return false
}

// The phone path: one tap on an approver's link approves (not money out) — its job runs the command once — and the
// link works once; a tampered or unknown token is the same 404 as an expired one; a link of an approver who is no
// longer an admin decides nothing. Unanswered, an approval expires with its links: the proposal expires, nothing runs.
func TestApprovalLinkOneTapOnceAndExpiry(t *testing.T) {
	w := newWorld(t)
	const confirm = "sales.order.confirm"
	_, adminID := w.member("admin2@pilot.test", []string{"admin"})
	w.put(w.owner, confirm, map[string]any{"mode": "approve"}, 200, "")
	pid := w.product("AP-LINK")
	o := w.draftOrder(pid)
	w.env.Drain(t)
	p := w.theProposal(pilot.RuleConfirmNewDraft, o)
	w.env.RunJobs(t, pilot.JobNotifyApproval)
	links := w.linksSent()
	own := links["owner@pilot.test"]
	if own == "" {
		t.Fatalf("links %v", links)
	}

	// tampered: the same 404 as no link at all
	tampered := own[:len(own)-2] + map[bool]string{true: "AA", false: "BB"}[!strings.HasSuffix(own, "AA")]
	for _, bad := range []string{tampered, pilot.DecidePath + "nonsense", pilot.DecidePath + "x.y",
		pilot.DecidePath + w.pilot.DecideToken(w.tid, ids.New(), w.env.Clock.Now().Add(time.Hour))} {
		if rec := w.link("GET", bad, "", "application/json"); rec.Code != 404 {
			t.Fatalf("GET %s = %d %s", bad, rec.Code, rec.Body)
		}
		if rec := w.link("POST", bad, "decision=approve", ""); rec.Code != 404 || !strings.Contains(rec.Body.String(), "not valid any more") {
			t.Fatalf("POST %s = %d %s", bad, rec.Code, rec.Body)
		}
	}
	if rec := w.link("POST", own, "decision=maybe", "application/json"); rec.Code != 422 && rec.Code != 400 {
		t.Fatalf("bad decision %d %s", rec.Code, rec.Body)
	}

	// one tap approves, in the owner's name
	rec := w.link("POST", own, "decision=approve", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Approved: the autopilot does it now") {
		t.Fatalf("approve by link %d %s", rec.Code, rec.Body)
	}
	a := w.approvalOf(p.ID)
	if a.Status != pilot.ApprovalApproved || a.DecidedVia == nil || *a.DecidedVia != pilot.ViaLink || a.DecidedBy == nil || *a.DecidedBy != w.ownerID {
		t.Fatalf("approved by link %+v", a)
	}
	// once: the same link again is refused, and the job runs the command once
	if rec := w.link("POST", own, "decision=approve", "application/json"); rec.Code != 409 || testkit.ProblemCode(rec) != "link_used" {
		t.Fatalf("second tap %d %s", rec.Code, rec.Body)
	}
	if v := w.linkView(own); v.Open || !v.Used || v.Decision == nil || *v.Decision != "approve" {
		t.Fatalf("used link %+v", v)
	}
	w.runJobs()
	if pr := w.proposal(p.ID); pr.Status != pilot.StatusExecuted || w.executions(p.ID) != 1 {
		t.Fatalf("after the link %+v (%d executions)", pr, w.executions(p.ID))
	}
	if rows := w.approvalAudit(p.ID); len(rows[pilot.AuditApprovalApproved]) != 1 || rows[pilot.AuditApprovalApproved][0] != audit.ActorUser {
		t.Fatalf("audit %+v", rows)
	}

	// a second proposal: the admin is demoted before tapping, so their link decides nothing
	o2 := w.draftOrder(pid)
	w.env.Drain(t)
	p2 := w.theProposal(pilot.RuleConfirmNewDraft, o2)
	w.env.RunJobs(t, pilot.JobNotifyApproval)
	adminLink := ""
	for _, l := range w.linksSentAll()["admin2@pilot.test"] {
		if w.linkView(l).Approval.ProposalID == p2.ID {
			adminLink = l
		}
	}
	if adminLink == "" {
		t.Fatal("no admin link for the second proposal")
	}
	testkit.Status(t, w.env.Do(t, "PATCH", "/v1/identity/users/"+adminID.String(), w.owner, map[string]any{"roles": []string{"viewer"}}), 200)
	if rec := w.link("POST", adminLink, "decision=approve", "application/json"); rec.Code != 403 || testkit.ProblemCode(rec) != "approver_left" {
		t.Fatalf("a demoted admin's link %d %s", rec.Code, rec.Body)
	}

	// nobody answers: after 24 hours the approval and the proposal expire, the links are dead, nothing runs
	w.env.Clock.Advance(pilot.ApprovalTTL + time.Minute)
	if v := w.link("GET", adminLink, "", "application/json"); v.Code != 404 {
		t.Fatalf("an expired link %d %s", v.Code, v.Body)
	}
	if err := w.pilot.ExpireApprovals(w.ctx); err != nil {
		t.Fatal(err)
	}
	if err := w.pilot.ExpireApprovals(w.ctx); err != nil { // once
		t.Fatal(err)
	}
	w.signIn()
	a2 := w.approvalOf(p2.ID)
	if a2.Status != pilot.ApprovalExpired || a2.DecidedVia == nil || *a2.DecidedVia != pilot.ViaExpiry || a2.Proposal.Status != pilot.StatusExpired ||
		!containsReason(a2.Proposal.Reasons, pilot.ReasonApprovalExpired) {
		t.Fatalf("expired %+v", a2)
	}
	if rows := w.approvalAudit(p2.ID); len(rows[pilot.AuditApprovalExpired]) != 1 || rows[pilot.AuditApprovalExpired][0] != audit.ActorSystem {
		t.Fatalf("expiry audit %+v", rows)
	}
	w.decide(w.owner, a2.ID, "approve", nil, 409, "approval_decided")
	w.runJobs()
	if s := w.order(o2).Status; s != "draft" {
		t.Fatalf("an expired approval ran: %s", s)
	}
}

// linksSentAll are every decide link notify queued, by recipient address.
func (w *world) linksSentAll() map[string][]string {
	w.t.Helper()
	out := map[string][]string{}
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(w.ctx, `SELECT recipient, coalesce(links->>'action_url', '') FROM notify.messages WHERE template=$1 AND channel='email' ORDER BY created_at`,
			pilot.NotifyTemplate)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var to, body string
			if err := rows.Scan(&to, &body); err != nil {
				return err
			}
			out[to] = append(out[to], linkRe.FindString(body))
		}
		return rows.Err()
	}); err != nil {
		w.t.Fatal(err)
	}
	return out
}

// Money out is never approved from the link: the page offers a rejection and the console's sign-in, the POST of an
// approval is 403 sign_in_required. In the console, money out above the two-step threshold (here of an amount the
// proposal does not know) needs a session with two-step login: without it 403 mfa_required, with it the purchase
// order is sent once. A rejection from the link is one tap even for money out.
func TestMoneyOutApprovalNeedsSignInAndTwoStep(t *testing.T) {
	w := newWorld(t)
	const send = "stock.purchase_order.send"
	w.put(w.owner, send, map[string]any{"mode": "approve"}, 200, "")
	newPO := func() (uuid.UUID, pilot.Proposal) {
		po := idOnly{ID: w.reorderPOAs(w.owner, nil)}
		// drafted by stock's reorder rules (origin reorder), announced as its tick would
		if err := w.pilot.HandleEvent(w.ctx, pilot.RuleSendReorderPO, w.sameEvent(ids.New(), "stock.purchase_order.created",
			map[string]any{"po_id": po.ID, "origin": "reorder"})); err != nil {
			t.Fatal(err)
		}
		return po.ID, w.theProposal(pilot.RuleSendReorderPO, po.ID)
	}
	po, p := newPO()
	if p.Status != pilot.StatusAwaitingApproval || !p.TwoStep {
		t.Fatalf("proposal %+v", p)
	}
	a := w.approvalOf(p.ID)
	if !a.MoneyOut || !a.TwoStep || a.CallerCanDecide || a.Blocked != "mfa_required" {
		t.Fatalf("money-out approval %+v", a)
	}
	w.env.RunJobs(t, pilot.JobNotifyApproval)
	own := w.linksSent()["owner@pilot.test"]
	v := w.linkView(own)
	if !v.Open || v.CanApprove || !strings.Contains(v.SignInURL, "/pilot/approvals?approval="+a.ID.String()) {
		t.Fatalf("money-out link %+v", v)
	}
	page := w.link("GET", own, "", "")
	if strings.Contains(page.Body.String(), `value="approve"`) || !strings.Contains(page.Body.String(), `value="reject"`) ||
		!strings.Contains(page.Body.String(), "Sign in to approve") {
		t.Fatalf("money-out page %s", page.Body)
	}
	if rec := w.link("POST", own, "decision=approve", "application/json"); rec.Code != 403 || testkit.ProblemCode(rec) != "sign_in_required" {
		t.Fatalf("money out by link %d %s", rec.Code, rec.Body)
	}
	if v := w.linkView(own); !v.Open || v.Used { // a refused tap does not use the link up
		t.Fatalf("after the refused tap %+v", v)
	}

	// the console without two-step login: refused; rejecting would not need it
	w.decide(w.owner, a.ID, "approve", nil, 403, "mfa_required")
	// with two-step login: approved, and the purchase order is sent once by the agent principal
	mfa := w.twoStepSession()
	if got := w.decide(mfa, a.ID, "approve", nil, 200, ""); got.Status != pilot.ApprovalApproved {
		t.Fatalf("two-step approval %+v", got)
	}
	w.runJobs()
	if pr := w.proposal(p.ID); pr.Status != pilot.StatusExecuted || w.executions(p.ID) != 1 {
		t.Fatalf("after the two-step approval %+v", pr)
	}
	if got := testkit.JSON[idOnly](t, w.env.Do(t, "GET", "/v1/stock/purchase-orders/"+po.String(), w.owner, nil)); got.State != "sent" {
		t.Fatalf("po %s", got.State)
	}

	// a money-out rejection is one tap from the link
	_, p2 := newPO()
	w.env.RunJobs(t, pilot.JobNotifyApproval)
	var link2 string
	for _, l := range w.linksSentAll()["owner@pilot.test"] {
		if w.linkView(l).Approval.ProposalID == p2.ID {
			link2 = l
		}
	}
	if rec := w.link("POST", link2, "decision=reject", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Rejected") {
		t.Fatalf("money-out rejection by link %d %s", rec.Code, rec.Body)
	}
	if pr := w.proposal(p2.ID); pr.Status != pilot.StatusRejected {
		t.Fatalf("rejected by link %+v", pr)
	}
}

// twoStepSession turns two-step login on for the owner and returns the two-step session it answers.
func (w *world) twoStepSession() string {
	w.t.Helper()
	rec := w.env.Do(w.t, "POST", "/v1/identity/mfa/totp/setup", w.owner, map[string]string{"password": "long-enough-pass"})
	testkit.Status(w.t, rec, 200)
	setup := testkit.JSON[struct {
		Secret string `json:"secret"`
	}](w.t, rec)
	code, err := auth.TOTPCode(setup.Secret, w.env.Clock.Now())
	if err != nil {
		w.t.Fatal(err)
	}
	rec = w.env.Do(w.t, "POST", "/v1/identity/mfa/totp/enable", w.owner, map[string]string{"code": code})
	testkit.Status(w.t, rec, 200)
	s := testkit.JSON[struct {
		Session struct {
			AccessToken string `json:"access_token"`
			MFA         bool   `json:"mfa"`
		} `json:"session"`
	}](w.t, rec).Session
	if s.AccessToken == "" || !s.MFA {
		w.t.Fatalf("no two-step session: %+v", s)
	}
	return s.AccessToken
}

// The decide routes are limited per client address on top of the public mount's limit: a script guessing tokens from
// one address is stopped with 429, another address is not.
func TestDecideLinkIsRateLimited(t *testing.T) {
	w := newWorld(t)
	path := pilot.DecidePath + url.PathEscape(w.pilot.DecideToken(w.tid, ids.New(), w.env.Clock.Now().Add(time.Hour)))
	limited := false
	for i := 0; i < 40 && !limited; i++ {
		rec := w.linkFrom("198.51.100.7", "GET", path, "", "application/json")
		limited = rec.Code == http.StatusTooManyRequests
	}
	if !limited {
		t.Fatal("40 guesses from one address were never limited")
	}
	if rec := w.linkFrom("198.51.100.8", "GET", path, "", "application/json"); rec.Code != 404 {
		t.Fatalf("another address %d", rec.Code)
	}
}

// pilot.approvals and pilot.approval_links are tenant tables with forced RLS: another workspace's transaction sees no
// row, and a branch manager's inbox lists their branches' approvals only.
func TestApprovalsRowLevelSecurity(t *testing.T) {
	w := newWorld(t)
	w.put(w.owner, "sales.order.confirm", map[string]any{"mode": "approve"}, 200, "")
	o := w.draftOrder(w.product("AP-RLS"))
	w.env.Drain(t)
	w.theProposal(pilot.RuleConfirmNewDraft, o)
	w.env.RunJobs(t, pilot.JobNotifyApproval)
	other := testkit.NewTenant(t, w.env.DB)
	for _, table := range []string{"pilot.approvals", "pilot.approval_links"} {
		var mine, theirs int
		if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT count(*) FROM `+table).Scan(&mine)
		}); err != nil {
			t.Fatal(err)
		}
		if err := w.env.DB.InTenantReadTx(w.ctx, other, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT count(*) FROM `+table).Scan(&theirs)
		}); err != nil {
			t.Fatal(err)
		}
		if mine == 0 || theirs != 0 {
			t.Fatalf("%s: mine %d, another workspace's %d", table, mine, theirs)
		}
	}
	// a branch manager (no pilot.approve) sees only their branch's approvals: this one has no branch they reach
	b := w.branch("AP1", "Dhaka")
	mgr, _ := w.member("mgr@pilot.test", []string{"branch_manager"}, b)
	if v := w.approvals(mgr, "all"); len(v.Data) != 0 || v.Pending != 0 {
		t.Fatalf("branch manager's inbox %+v", v)
	}
}

// The inbox keeps each branch's approvals to the people of that branch (BUG-1418), and its pending count is what waits
// for the caller's own decision (BUG-1419): a branch-A approval is listed for A's manager and hidden from B's (its GET
// by id 404), a manager without pilot.approve counts none pending, an accountant neither, and an approval past its
// time stops counting before the sweep reaches it; the sweep then expires it.
func TestApprovalsInboxByBranchAndPendingCount(t *testing.T) {
	w := newWorld(t)
	const confirm = "sales.order.confirm"
	pid := w.product("AP-BRANCH")
	type branch struct {
		ID                 uuid.UUID `json:"id"`
		DefaultWarehouseID uuid.UUID `json:"default_warehouse_id"`
	}
	mk := func(code, district string) branch {
		b := testkit.JSON[branch](t, w.env.Do(t, "POST", "/v1/stock/branches", w.owner, map[string]any{"code": code, "name": "Branch " + code,
			"address": map[string]any{"line1": "1 Main Road", "district": district, "division": district}}))
		if b.ID == uuid.Nil || b.DefaultWarehouseID == uuid.Nil {
			t.Fatalf("branch %+v", b)
		}
		w.call("POST", "/v1/stock/moves", map[string]any{"kind": "receipt", "ref": "RCPT-" + code, "lines": []map[string]any{{"product_id": pid,
			"qty": 10, "warehouse_id": b.DefaultWarehouseID, "unit_cost_minor": 60000}}}, 201)
		return b
	}
	a, b := mk("BRA", "Chattogram"), mk("BRB", "Sylhet")
	mgrA, _ := w.member("mgr-a@pilot.test", []string{"branch_manager"}, a.ID)
	mgrB, _ := w.member("mgr-b@pilot.test", []string{"branch_manager"}, b.ID)
	accountant, _ := w.member("books-br@pilot.test", []string{"accountant"})
	w.put(w.owner, confirm, map[string]any{"mode": "approve"}, 200, "")
	rec := w.env.Do(t, "POST", "/v1/sales/orders", w.owner, map[string]any{"channel": "manual", "branch_id": a.ID,
		"customer":         map[string]any{"name": "Karim Uddin", "phone": "01812345678"},
		"shipping_address": map[string]any{"line1": "House 3, Road 1", "area": "Agrabad", "district": "Chattogram"},
		"lines":            []map[string]any{{"product_id": pid, "qty": "1"}}, "payment_method": "cod", "submit": false})
	testkit.Status(t, rec, 201)
	o := testkit.JSON[idOnly](t, rec).ID
	w.env.Drain(t)
	p := w.theProposal(pilot.RuleConfirmNewDraft, o)
	if p.Status != pilot.StatusAwaitingApproval || p.BranchID == nil || *p.BranchID != a.ID {
		t.Fatalf("a branch-A proposal %+v", p)
	}
	ap := w.approvalOf(p.ID)

	// A's manager sees it (pilot.read) and cannot decide it (no pilot.approve): listed, not pending for them
	if v := w.approvals(mgrA, "pending"); len(v.Data) != 1 || v.Data[0].ID != ap.ID || v.Data[0].CallerCanDecide || v.Pending != 0 {
		t.Fatalf("A's inbox %+v", v)
	}
	testkit.Status(t, w.env.Do(t, "GET", "/v1/pilot/approvals/"+ap.ID.String(), mgrA, nil), 200)
	// B's manager sees nothing of it
	if v := w.approvals(mgrB, "all"); len(v.Data) != 0 || v.Pending != 0 {
		t.Fatalf("B's inbox %+v", v)
	}
	testkit.Status(t, w.env.Do(t, "GET", "/v1/pilot/approvals/"+ap.ID.String(), mgrB, nil), 404)
	// the owner may decide it: pending 1; the accountant sees it, may not decide it: pending 0
	if v := w.approvals(w.owner, "pending"); v.Pending != 1 {
		t.Fatalf("owner's pending %+v", v)
	}
	if v := w.approvals(accountant, "pending"); len(v.Data) != 1 || v.Pending != 0 {
		t.Fatalf("accountant's pending %+v", v)
	}

	// past its time, before the sweep: no longer pending for anyone, and refused if decided
	w.env.Clock.Advance(pilot.ApprovalTTL + time.Minute)
	w.signIn()
	owner := w.owner
	if v := w.approvals(owner, "pending"); v.Pending != 0 || len(v.Data) != 1 || v.Data[0].Blocked != "expired" {
		t.Fatalf("past its time %+v", v)
	}
	w.decide(owner, ap.ID, "approve", nil, 409, "approval_expired")
	if err := w.pilot.ExpireApprovals(w.ctx); err != nil {
		t.Fatal(err)
	}
	if got := w.proposal(p.ID); got.Status != pilot.StatusExpired || !containsReason(got.Reasons, pilot.ReasonApprovalExpired) {
		t.Fatalf("after the sweep %+v", got)
	}
	if s := w.order(o).Status; s != "draft" {
		t.Fatalf("an expired approval ran: %s", s)
	}
}

// An approval never runs what the policy no longer allows: the policy switched off between the approval and its job
// skips the proposal (policy_changed); a proposal of an "act" the policy now asks about first gets its approval.
func TestApprovedProposalIsDecidedAgainBeforeItRuns(t *testing.T) {
	w := newWorld(t)
	const confirm = "sales.order.confirm"
	w.put(w.owner, confirm, map[string]any{"mode": "approve"}, 200, "")
	pid := w.product("AP-AGAIN")
	o := w.draftOrder(pid)
	w.env.Drain(t)
	p := w.theProposal(pilot.RuleConfirmNewDraft, o)
	w.decide(w.owner, w.approvalOf(p.ID).ID, "approve", nil, 200, "")
	w.put(w.owner, confirm, map[string]any{"mode": "off"}, 200, "")
	w.runJobs()
	if pr := w.proposal(p.ID); pr.Status != pilot.StatusSkipped || !containsReason(pr.Reasons, pilot.ReasonPolicyChanged) || w.executions(p.ID) != 0 {
		t.Fatalf("approved, then switched off: %+v", pr)
	}
	if s := w.order(o).Status; s != "draft" {
		t.Fatalf("ran after the policy was switched off: %s", s)
	}

	// an "act" queued in the quiet hours, then the policy asks first: the job records it awaiting, with its approval
	w.plan("alpha")
	w.actNow(confirm, map[string]any{"quiet_hours": map[string]any{"start": "00:00", "end": "23:59"}})
	o2 := w.draftOrder(pid)
	w.env.Drain(t)
	p2 := w.theProposal(pilot.RuleConfirmNewDraft, o2)
	if p2.Status != pilot.StatusQueued || p2.NotBefore == nil {
		t.Fatalf("act in the quiet hours %+v", p2)
	}
	w.put(w.owner, confirm, map[string]any{"mode": "approve"}, 200, "")
	if err := w.pilot.RunExecute(w.ctx, w.tid, p2.ID); err != nil {
		t.Fatal(err)
	}
	if pr := w.proposal(p2.ID); pr.Status != pilot.StatusAwaitingApproval || !containsReason(pr.Reasons, pilot.ReasonPolicyChanged) {
		t.Fatalf("act turned approve: %+v", pr)
	}
	if a := w.approvalOf(p2.ID); a.Status != pilot.ApprovalPending {
		t.Fatalf("its approval %+v", a)
	}
}
