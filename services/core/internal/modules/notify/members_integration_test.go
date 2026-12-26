package notify

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// fakeMembers stands in for identity's contracts.WorkspaceMembers.
type fakeMembers struct {
	members map[uuid.UUID]contracts.WorkspaceMember
}

func (f fakeMembers) Member(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.WorkspaceMember, bool, error) {
	m, ok := f.members[id]
	return m, ok, nil
}

func (f fakeMembers) MembersWithRole(context.Context, uuid.UUID, ...string) ([]contracts.WorkspaceMember, error) {
	return nil, nil
}

// Public beta C5: a notice to one member reaches a member who is not an owner (an admin who approves the autopilot)
// through identity's WorkspaceMembers port; an unknown member is 404, and without the port only owners are reachable.
// The autopilot's approval request carries its link in the email and the SMS text.
func TestNoticeToAMemberWhoIsNotAnOwner(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.owner(tid, "own@example.com")
	n, err := ports.Get[contracts.Notifier](h.env.Deps.Ports)
	must.NoErr(t, err)
	admin := uuid.New()
	notice := contracts.Notice{Template: TplPilotApproval, Audience: contracts.NoticeUser, UserID: admin, DedupeKey: "pilot:approval:a1",
		Data: map[string]string{"title": "Confirm an order", "amount": "BDT 1,200.00", "expires": "26 Dec 2026, 10:00",
			"action_url": "https://api.example.test/public/v1/pilot/decide/tok"}}

	// without identity's members port: an admin is not reachable (only owners are)
	if _, err := n.Notify(h.ctx, tid, notice); !apperr.IsNotFound(err) {
		t.Fatalf("without the port: %v", err)
	}
	ports.ProvideAs[contracts.WorkspaceMembers](h.env.Deps.Ports, "test", fakeMembers{members: map[uuid.UUID]contracts.WorkspaceMember{
		admin: {WorkspaceUser: contracts.WorkspaceUser{ID: admin, Name: "Admin Ayesha", Email: "adm@example.com"}, Roles: []string{"admin"}}}})
	res, err := n.Notify(h.ctx, tid, notice)
	if err != nil || res.Queued != 1 {
		t.Fatalf("admin notice %+v %v", res, err)
	}
	if res, err := n.Notify(h.ctx, tid, notice); err != nil || res.Queued != 0 || res.Skipped != 2 { // the email a duplicate, the SMS without a verified phone
		t.Fatalf("the same dedupe key queued again %+v %v", res, err)
	}
	if _, err := n.Notify(h.ctx, tid, contracts.Notice{Template: TplPilotApproval, Audience: contracts.NoticeUser, UserID: uuid.New(),
		Data: notice.Data}); !apperr.IsNotFound(err) {
		t.Fatalf("an unknown member: %v", err)
	}
	// the stored copy (the delivery log) never holds the approver's link (BUG-1416): a placeholder, and the link kept
	// apart only until the message is sent
	queued := h.messages()
	if len(queued) != 1 || strings.Contains(queued[0].BodyText+queued[0].BodyHTML, "/public/v1/pilot/decide/tok") ||
		!strings.Contains(queued[0].BodyText, linkPlaceholder("action_url")) || queued[0].links["action_url"] != notice.Data["action_url"] {
		t.Fatalf("queued %+v (links %v)", queued, queued[0].links)
	}
	h.m.svc.tr.mailSim.Reset()
	h.env.RunJobs(t, JobDeliver)
	ms := h.messages()
	if len(ms) != 1 || ms[0].Recipient != "adm@example.com" || ms[0].Template != TplPilotApproval ||
		!strings.Contains(ms[0].Subject, "Confirm an order") || strings.Contains(ms[0].BodyText+ms[0].BodyHTML, "/public/v1/pilot/decide/tok") ||
		!strings.Contains(ms[0].BodyText, "Hello Admin Ayesha") || !strings.Contains(ms[0].BodyText, "one tap") || ms[0].links != nil {
		t.Fatalf("messages %+v", ms)
	}
	// the email that left carries the link, in the text and the button; the admin is told they are a member, not the
	// owner (BUG-1420)
	sent := h.m.svc.tr.mailSim.To("adm@example.com")
	if len(sent) != 1 || !strings.Contains(sent[0].Text, notice.Data["action_url"]) || !strings.Contains(sent[0].HTML, `href="`+notice.Data["action_url"]+`"`) ||
		strings.Contains(sent[0].Text+sent[0].HTML, "link-removed.invalid") {
		t.Fatalf("sent %+v", sent)
	}
	if !strings.Contains(sent[0].Text, "because you are a member of") || strings.Contains(sent[0].Text, "because you own") {
		t.Fatalf("an admin told they own the workspace: %s", sent[0].Text)
	}
	var stored []byte
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT links FROM notify.messages WHERE id=$1`, ms[0].ID).Scan(&stored)
	}); err != nil || stored != nil {
		t.Fatalf("the link kept after sending: %s %v", stored, err)
	}
	tp := templates[TplPilotApproval]
	if !tp.Urgent || tp.Category != CatAlerts || len(tp.Channels) != 2 {
		t.Fatalf("pilot_approval must be an urgent email and SMS alert: %+v", tp)
	}
	d := sampleData()
	d["money_out"], d["two_step"] = "yes", "yes"
	r, err := tp.render(d, renderInput{Locale: "en", Workspace: "Dhaka Threads"}, false)
	if err != nil || !strings.Contains(r.Text, "only after you sign in to Owletly with two-step login") || !strings.Contains(r.SMS, d["action_url"]) {
		t.Fatalf("money-out copy %q / %q %v", r.Text, r.SMS, err)
	}
}
