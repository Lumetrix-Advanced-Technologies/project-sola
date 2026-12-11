package notify

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Automatic feedback triage (D-1127): end to end against the database.

func (h *harness) report(tok string, body map[string]any) (uuid.UUID, map[string]any) {
	h.t.Helper()
	rec := h.env.Do(h.t, "POST", "/v1/notify/feedback", tok, body)
	if rec.Code != 201 {
		h.t.Fatalf("submit %d %s", rec.Code, rec.Body)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	id, _ := uuid.Parse(out["id"].(string))
	return id, out
}

func (h *harness) item(id uuid.UUID) contracts.FeedbackItem {
	h.t.Helper()
	var f contracts.FeedbackItem
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		var err error
		f, err = h.m.svc.st.feedback(h.ctx, tx, id, false)
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
	return f
}

func (h *harness) clusterOf(id uuid.UUID) FeedbackCluster {
	h.t.Helper()
	f := h.item(id)
	if f.ClusterID == nil {
		h.t.Fatalf("report %s has no cluster", id)
	}
	var c FeedbackCluster
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		var err error
		c, err = h.m.svc.st.cluster(h.ctx, tx, *f.ClusterID, false)
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
	return c
}

func (h *harness) setEmail(id uuid.UUID, email string) {
	h.t.Helper()
	if err := h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `UPDATE notify.feedback SET user_email=$2, user_name='Tester' WHERE id=$1`, id, email)
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) invoke(key string, input any) (any, error) {
	h.t.Helper()
	raw, _ := json.Marshal(input)
	return h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: key, Actor: audit.System("ops-test"), Input: raw}, nil)
}

func (h *harness) sent(template, to string) []Message {
	var out []Message
	for _, m := range h.messages() {
		if m.Template == template && (to == "" || m.Recipient == to) {
			out = append(out, m)
		}
	}
	return out
}

func TestFeedbackAutoTriageEndToEnd(t *testing.T) {
	h := newHarness(t)
	a, b := h.env.Tenant, testkit.NewTenant(t, h.env.DB)
	ua, ub := uuid.New(), uuid.New()
	tokA, tokB := h.env.TokenFor(t, a, ua, "sales"), h.env.TokenFor(t, b, ub, "owner")
	oncall := &fakeChat{}
	h.m.svc.tri.oncall = []messaging.ChatForwarder{oncall}

	// 1. a money problem on the orders page, with the console's recent errors
	id1, ack := h.report(tokA, map[string]any{"text": "bKash charged the shopper twice on the order page", "kind": "bug", "severity": "normal",
		"app": "console", "app_version": "v0.7.0", "page_url": "https://app.owletly.com/sales/orders/0193?q=rahim", "locale": "en-GB",
		"context": map[string]any{"recent_errors": []map[string]any{
			{"kind": "api", "status": 500, "code": "internal", "request_id": "req-7Hq2", "method": "post",
				"route": "/v1/sales/orders/0193?email=rahim@example.com", "message": "failed for rahim@example.com +8801711234567"},
			{"kind": "evil", "message": "dropped"},
		}}})
	if ack["kind"] != "bug" || ack["severity"] != "high" || ack["area"] != "sales" || ack["team"] != TeamKeeper {
		t.Fatalf("classification in the answer %v", ack)
	}
	msg, _ := ack["ack"].(map[string]any)["message"].(string)
	if !strings.Contains(msg, "Orders and sales") || !strings.Contains(msg, "owlKEEPER") || !strings.Contains(msg, "on-call") {
		t.Fatalf("acknowledgement %q", msg)
	}
	f := h.item(id1)
	if f.ReportedSeverity != "normal" || f.Severity != "high" || len(f.SeverityReasons) != 1 || f.SeverityReasons[0] != "money" || f.TriageSource != "auto" {
		t.Fatalf("stored triage %+v", f)
	}
	client := f.Context["client"].(map[string]any)["recent_errors"].([]any)
	first := client[0].(map[string]any)
	if len(client) != 1 || first["route"] != "/v1/sales/orders/0193" || first["method"] != "POST" ||
		strings.Contains(first["message"].(string), "rahim") || strings.Contains(first["message"].(string), "1711234567") {
		t.Fatalf("client context %v", client)
	}
	if f.Context["page"] != "/sales/orders/0193" || f.Context["app_version"] != "v0.7.0" {
		t.Fatalf("context %v", f.Context)
	}
	// the tester's own list: the acknowledgement as an unread update, none of the triage's internals
	rec := h.env.Do(t, "GET", "/v1/notify/feedback", tokA, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"code":"received"`) || !strings.Contains(rec.Body.String(), `"unread":true`) {
		t.Fatalf("my feedback %d %s", rec.Code, rec.Body)
	}
	for _, internal := range []string{"cluster_id", "context", "severity_reasons", "req-7Hq2", "triage_source", "reported_severity"} {
		if strings.Contains(rec.Body.String(), internal) {
			t.Fatalf("tester sees %q: %s", internal, rec.Body)
		}
	}

	// 2. the triage job: a new cluster, status triaged, the team's copy and the email acknowledgement queued
	h.setEmail(id1, "rahim.tester@example.com")
	h.env.RunJobs(t, JobTriageFeedback)
	f = h.item(id1)
	c := h.clusterOf(id1)
	if f.Status != "triaged" || f.AutoTriagedAt == nil || c.Reports != 1 || c.Severity != "high" || c.Team != TeamKeeper || c.Area != "sales" {
		t.Fatalf("after triage %+v / %+v", f, c)
	}
	if acks := h.sent(TplFeedbackReceived, "rahim.tester@example.com"); len(acks) != 1 || !strings.Contains(acks[0].BodyText, "owlKEEPER") ||
		!strings.Contains(acks[0].BodyText, "Lumetrix · Owletly team") {
		t.Fatalf("email acknowledgement %+v", acks)
	}

	// 3. the same problem from another workspace joins the cluster; the same tester repeating themselves is a duplicate
	id2, _ := h.report(tokB, map[string]any{"text": "When the shopper pays with bKash on the order page, the money is taken twice", "app": "console",
		"page_url": "/sales/orders/0200", "kind": "bug"})
	id3, _ := h.report(tokA, map[string]any{"text": "bKash charged the shopper twice on the order page!", "app": "console",
		"page_url": "/sales/orders/0193", "kind": "bug"})
	h.env.RunJobs(t, JobTriageFeedback)
	f2, f3 := h.item(id2), h.item(id3)
	if f2.ClusterID == nil || *f2.ClusterID != c.ID || f2.DuplicateOf != nil || f2.Similarity < 0.45 {
		t.Fatalf("similar report %+v", f2)
	}
	if f3.ClusterID == nil || *f3.ClusterID != c.ID || f3.DuplicateOf == nil || *f3.DuplicateOf != id1 {
		t.Fatalf("duplicate %+v", f3)
	}
	c = h.clusterOf(id1)
	if c.Reports != 3 || c.Workspaces != 2 || c.Reporters != 2 || c.Duplicates != 1 {
		t.Fatalf("cluster counts %+v", c)
	}

	// 4. a different problem starts its own cluster on its own team; praise is never escalated
	id4, _ := h.report(tokB, map[string]any{"text": "I cannot log in after the password reset", "app": "console", "page_url": "/settings", "kind": "bug"})
	id5, _ := h.report(tokB, map[string]any{"text": "Love the new inbox, thank you!", "app": "console", "page_url": "/closer", "kind": "idea"})
	h.env.RunJobs(t, JobTriageFeedback)
	c4, c5 := h.clusterOf(id4), h.clusterOf(id5)
	if c4.ID == c.ID || c4.Area != "identity" || c4.Team != TeamPlatform || c4.Severity != "high" || c4.SeverityReasons[0] != "blocked" {
		t.Fatalf("login cluster %+v", c4)
	}
	if c5.Kind != "praise" || c5.Severity != "low" || needsEscalation(c5) {
		t.Fatalf("praise %+v", c5)
	}

	// 5. escalation: once per cluster and severity, to the on-call address (feedback.forward_to while none is named)
	// and the on-call chat, never with the tester's address
	h.env.RunJobs(t, JobEscalateFeedback)
	h.env.RunJobs(t, JobEscalateFeedback)
	esc := h.sent(TplFeedbackEscalation, "support@owletly.com")
	if len(esc) != 2 || !strings.Contains(esc[0].Subject+esc[1].Subject, "[ON-CALL · HIGH]") {
		t.Fatalf("on-call email %+v", esc)
	}
	if len(oncall.posts) != 2 || !strings.Contains(strings.Join(oncall.posts, "\n"), "ON-CALL · Owletly feedback · HIGH · owlKEEPER") ||
		strings.Contains(strings.Join(oncall.posts, "\n"), "rahim.tester@") {
		t.Fatalf("on-call chat %v", oncall.posts)
	}
	if c = h.clusterOf(id1); c.EscalatedSeverity != "high" || c.EscalatedAt == nil {
		t.Fatalf("escalated %+v", c)
	}
	// a team's own on-call address wins; critical (a blocker) also texts the on-call phones
	h.setSettings(func(m map[string]any) {
		m["feedback"] = map[string]any{"teams": map[string]any{"keeper": map[string]any{"oncall_to": "keeper-oncall@owletly.com"}},
			"oncall_phones": []any{"+8801711000111"}}
	})
	if _, err := h.invoke(ActionFeedbackClusterUpdate, map[string]any{"cluster_id": c.ID, "severity": "blocker"}); err != nil {
		t.Fatal(err)
	}
	h.env.RunJobs(t, JobEscalateFeedback)
	if len(h.sent(TplFeedbackEscalation, "keeper-oncall@owletly.com")) != 1 {
		t.Fatalf("team on-call %+v", h.sent(TplFeedbackEscalation, ""))
	}
	sms := 0
	for _, m := range h.sent(TplFeedbackEscalation, "") {
		if m.Channel == ChannelSMS && strings.Contains(m.BodyText, "ON-CALL BLOCKER") {
			sms++
		}
	}
	if sms != 1 {
		t.Fatalf("critical escalation SMS %d", sms)
	}

	// 6. the team's copy says how it was sorted
	h.env.RunJobs(t, JobForwardFeedback)
	var fwd *Message
	for _, m := range h.sent(TplFeedbackForward, "") {
		m := m
		if strings.Contains(m.BodyText, "bKash charged the shopper twice on the order page\n") {
			fwd = &m
		}
	}
	if fwd == nil || !strings.Contains(fwd.BodyText, "Sorted automatically: bug in Orders and sales → owlKEEPER team") {
		t.Fatalf("team copy %+v", fwd)
	}

	// 7. the daily digest lists the new clusters, once
	for i := 0; i < 2; i++ {
		if err := h.m.svc.runDigest(h.ctx, jobs.Job{}); err != nil {
			t.Fatal(err)
		}
	}
	digests := h.sent(TplFeedbackDigest, "support@owletly.com")
	if len(digests) != 1 || !strings.Contains(digests[0].BodyText, "owlKEEPER") || !strings.Contains(digests[0].BodyText, "Owletly platform") {
		t.Fatalf("digest %+v", digests)
	}
	var undigested int
	_ = h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM notify.feedback_clusters WHERE digested_at IS NULL`).Scan(&undigested)
	})
	if undigested != 0 {
		t.Fatalf("%d clusters not marked digested", undigested)
	}
}

func TestFeedbackClusterOverrideAndStatusFlow(t *testing.T) {
	h := newHarness(t)
	a, b := h.env.Tenant, testkit.NewTenant(t, h.env.DB)
	ua, ub := uuid.New(), uuid.New()
	tokA, tokB := h.env.TokenFor(t, a, ua, "sales"), h.env.TokenFor(t, b, ub, "owner")
	id1, _ := h.report(tokA, map[string]any{"text": "The order page freezes after I click save", "app": "console", "page_url": "/sales/orders/1", "kind": "bug"})
	id2, _ := h.report(tokB, map[string]any{"text": "The order page freezes when I press save", "app": "console", "page_url": "/sales/orders/9", "kind": "bug", "locale": "bn-BD"})
	h.setEmail(id1, "a.tester@example.com")
	h.setEmail(id2, "b.tester@example.com")
	// tester B turned feedback email off: they still see the updates in the app
	if rec := h.env.Do(t, "PUT", "/v1/notify/preferences", tokB, map[string]any{"email": map[string]any{"feedback": false}}); rec.Code != 200 {
		t.Fatalf("prefs %d %s", rec.Code, rec.Body)
	}
	h.env.RunJobs(t, JobTriageFeedback)
	c := h.clusterOf(id1)
	if h.clusterOf(id2).ID != c.ID {
		t.Fatal("not clustered")
	}

	// a person overrides the classification (pinned) and starts work
	res, err := h.invoke(ActionFeedbackClusterUpdate, map[string]any{"cluster_id": c.ID, "area": "stock", "severity": "normal",
		"status": "in_progress", "assignee": "Nusrat", "bug_ref": "BUG-0700", "title": "Saving an order freezes the page"})
	if err != nil {
		t.Fatal(err)
	}
	c = res.(FeedbackCluster)
	if c.Area != "stock" || c.Team != TeamERP || c.OverriddenAt == nil || c.Status != "in_progress" || c.Title != "Saving an order freezes the page" {
		t.Fatalf("override %+v", c)
	}
	for _, id := range []uuid.UUID{id1, id2} {
		f := h.item(id)
		if f.Area != "stock" || f.Team != TeamERP || f.Severity != "normal" || f.Status != "in_progress" || f.TriageSource != "human" ||
			f.Assignee != "Nusrat" || f.BugRef != "BUG-0700" || f.Update == nil || f.Update.Code != "in_progress" {
			t.Fatalf("member follows %+v %+v", f, f.Update)
		}
	}
	// a new similar report inherits the pinned classification and the status
	id3, _ := h.report(tokA, map[string]any{"text": "Order page freezes when saving", "app": "console", "page_url": "/sales/orders/3",
		"kind": "bug", "severity": "blocker"})
	h.env.RunJobs(t, JobTriageFeedback)
	f3 := h.item(id3)
	if f3.ClusterID == nil || *f3.ClusterID != c.ID || f3.Area != "stock" || f3.Severity != "normal" || f3.Status != "in_progress" {
		t.Fatalf("pinned cluster member %+v", f3)
	}

	// fixed: every tester is told in the app, by email unless they turned it off
	if _, err := h.invoke(ActionFeedbackClusterUpdate, map[string]any{"cluster_id": c.ID, "status": "fixed"}); err != nil {
		t.Fatal(err)
	}
	if f := h.item(id1); f.FixedAt == nil || f.Update.Code != "fixed" || !f.Update.Unread {
		t.Fatalf("fixed %+v", f)
	}
	if fb := h.item(id2); fb.Update == nil || fb.Update.Code != "fixed" || !strings.Contains(fb.Update.Message, "ঠিক") {
		t.Fatalf("Bangla in-app update %+v", fb.Update)
	}
	if len(h.sent(TplFeedbackResolved, "a.tester@example.com")) != 1 || len(h.sent(TplFeedbackResolved, "b.tester@example.com")) != 0 {
		t.Fatalf("fixed emails %+v", h.sent(TplFeedbackResolved, ""))
	}
	// released with the version
	if _, err := h.invoke(ActionFeedbackClusterUpdate, map[string]any{"cluster_id": c.ID, "status": "released", "released_in": "v0.7.2"}); err != nil {
		t.Fatal(err)
	}
	f1 := h.item(id1)
	if f1.ReleasedAt == nil || f1.ReleasedIn != "v0.7.2" || !strings.Contains(f1.Update.Message, "v0.7.2") {
		t.Fatalf("released %+v", f1)
	}
	if rel := h.sent(TplFeedbackResolved, "a.tester@example.com"); len(rel) != 2 || !strings.Contains(rel[1].BodyText, "v0.7.2") {
		t.Fatalf("release email %+v", rel)
	}
	// reading the updates clears the badge, for the caller only
	rec := h.env.Do(t, "POST", "/v1/notify/feedback/seen", tokA, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"seen":2`) {
		t.Fatalf("seen %d %s", rec.Code, rec.Body)
	}
	if h.item(id1).Update.Unread || !h.item(id2).Update.Unread {
		t.Fatal("seen touched the wrong reports")
	}
	if rec := h.env.Do(t, "POST", "/v1/notify/feedback/seen", "", nil); rec.Code != 401 {
		t.Fatalf("anonymous seen %d", rec.Code)
	}

	// a released cluster takes no new reports: a similar one starts a new cluster, marked as a possible regression
	id4, _ := h.report(tokB, map[string]any{"text": "The order page freezes after I click save again", "app": "console", "page_url": "/sales/orders/4", "kind": "bug"})
	h.env.RunJobs(t, JobTriageFeedback)
	f4 := h.item(id4)
	if f4.ClusterID == nil || *f4.ClusterID == c.ID || f4.Context["similar_closed"] == nil {
		t.Fatalf("regression hint %+v", f4)
	}

	// merge and move: a person corrects the grouping
	id5, _ := h.report(tokB, map[string]any{"text": "Courier label prints blank", "app": "console", "page_url": "/sales/orders/5", "kind": "bug"})
	h.env.RunJobs(t, JobTriageFeedback)
	c4, c5 := h.clusterOf(id4), h.clusterOf(id5)
	if c4.ID == c5.ID {
		t.Fatal("unrelated reports clustered")
	}
	if _, err := h.invoke(ActionFeedbackClusterMerge, map[string]any{"into_cluster_id": c4.ID, "from_cluster_id": c5.ID}); err != nil {
		t.Fatal(err)
	}
	if got := h.clusterOf(id5); got.ID != c4.ID || got.Reports != 2 {
		t.Fatalf("merged %+v", got)
	}
	if _, err := h.invoke(ActionFeedbackCluster, map[string]any{"cluster_id": c5.ID}); !apperr.IsNotFound(err) {
		t.Fatalf("merged-away cluster still there: %v", err)
	}
	moved, err := h.invoke(ActionFeedbackMove, map[string]any{"feedback_id": id5})
	if err != nil {
		t.Fatal(err)
	}
	if mc := moved.(FeedbackCluster); mc.ID == c4.ID || mc.Reports != 1 || h.clusterOf(id4).Reports != 1 || h.item(id5).TriageSource != "human" {
		t.Fatalf("moved %+v", mc)
	}
	// the board: open clusters, most severe first, with counts per team; one cluster's reports are excerpts
	board, err := h.invoke(ActionFeedbackClusters, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	bm := board.(map[string]any)
	if rows := bm["data"].([]FeedbackCluster); len(rows) != 2 {
		t.Fatalf("board %+v", rows)
	}
	all, _ := h.invoke(ActionFeedbackClusters, map[string]any{"status": []string{"released"}})
	if rows := all.(map[string]any)["data"].([]FeedbackCluster); len(rows) != 1 || rows[0].ID != c.ID || rows[0].Reports != 3 {
		t.Fatalf("released clusters %+v", rows)
	}
	detail, err := h.invoke(ActionFeedbackCluster, map[string]any{"cluster_id": c.ID})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(detail); strings.Contains(string(b), "user_agent") || strings.Contains(string(b), "tester@example.com") ||
		!strings.Contains(string(b), `"similarity"`) {
		t.Fatalf("detail %s", b)
	}
	// validation
	for _, in := range []map[string]any{{"cluster_id": c.ID, "area": "nowhere"}, {"cluster_id": c.ID, "bug_ref": "BUG-1"},
		{"cluster_id": c.ID, "released_in": "v 1"}, {"cluster_id": c.ID, "status": "done"}} {
		if _, err := h.invoke(ActionFeedbackClusterUpdate, in); err == nil {
			t.Fatalf("accepted %v", in)
		}
	}
	if _, err := h.invoke(ActionFeedbackClusterMerge, map[string]any{"into_cluster_id": c.ID, "from_cluster_id": c.ID}); err == nil {
		t.Fatal("merged into itself")
	}
	// the board's actions are global: never run for one workspace
	tid := a
	if _, err := h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: ActionFeedbackClusters, TenantID: &tid,
		Actor: audit.System("ops-test"), Input: json.RawMessage(`{}`)}, nil); err == nil {
		t.Fatal("tenant-scoped run of a global action")
	}
	// every change is audited
	var audits int
	_ = h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.audit_log WHERE action IN ('notify.feedback_cluster.updated',
			'notify.feedback_cluster.merged','notify.feedback.moved','notify.feedback.auto_triaged')`).Scan(&audits)
	})
	if audits < 8 {
		t.Fatalf("audit rows %d", audits)
	}
}

// TestFeedbackPerReportTriageAndSwitch: a person's triage of one report overrides the rules and tells the tester on
// fix; with the switch off reports wait (new, untriaged) and are only copied to the team; the sweep catches up.
func TestFeedbackPerReportTriageAndSwitch(t *testing.T) {
	h := newHarness(t)
	ua := uuid.New()
	tok := h.env.TokenFor(t, h.env.Tenant, ua, "sales")
	_ = h.env.Deps.Flags.Set(h.ctx, nil, FlagFeedbackAutoTriage, false, "test")
	id, out := h.report(tok, map[string]any{"text": "All my products disappeared from the stock list", "app": "console", "page_url": "/stock/products", "kind": "bug"})
	if out["severity"] != "normal" || out["area"] != "" {
		t.Fatalf("switch off still triaged %v", out)
	}
	h.env.RunJobs(t, JobForwardFeedback)
	if f := h.item(id); f.Status != "new" || f.TriageSource != "pending" || f.ForwardedAt == nil {
		t.Fatalf("switch off %+v", f)
	}
	// switched back on: the sweep (and the retriage action) triage what waited
	_ = h.env.Deps.Flags.Set(h.ctx, nil, FlagFeedbackAutoTriage, true, "test")
	if res, err := h.invoke(ActionFeedbackRetriage, map[string]any{"dry_run": true}); err != nil || res.(map[string]any)["would_queue"] != 0 {
		t.Fatalf("too young for the sweep %v %v", res, err) // the submit's own job runs first
	}
	h.env.Clock.Advance(3 * time.Minute)
	if res, err := h.invoke(ActionFeedbackRetriage, map[string]any{}); err != nil || res.(map[string]any)["queued"] != 1 {
		t.Fatalf("retriage %v %v", res, err)
	}
	h.env.RunJobs(t, JobTriageFeedback)
	f := h.item(id)
	if f.Area != "stock" || f.Team != TeamERP || f.Severity != "high" || f.SeverityReasons[0] != "data_loss" || f.ClusterID == nil {
		t.Fatalf("swept %+v", f)
	}
	// a person's triage of the report: kind and severity overridden, fixed → the tester is told
	h.setEmail(id, "s.tester@example.com")
	st, sev := "fixed", "normal"
	got, err := desk{h.m.svc}.TriageFeedback(h.ctx, id, contracts.FeedbackTriage{Status: &st, Severity: &sev})
	if err != nil {
		t.Fatal(err)
	}
	if got.Severity != "normal" || got.TriageSource != "human" || got.FixedAt == nil || got.Update == nil || got.Update.Code != "fixed" {
		t.Fatalf("per-report triage %+v", got)
	}
	if len(h.sent(TplFeedbackResolved, "s.tester@example.com")) != 1 {
		t.Fatal("no fix email")
	}
	bad := "elsewhere"
	if _, err := (desk{h.m.svc}).TriageFeedback(h.ctx, id, contracts.FeedbackTriage{Area: &bad}); err == nil {
		t.Fatal("unknown area accepted")
	}
}

// TestFeedbackClustersArePlatformOnly: clusters span workspaces, so no workspace transaction reads or writes them;
// the testers' endpoints never show another report.
func TestFeedbackClustersArePlatformOnly(t *testing.T) {
	h := newHarness(t)
	a, b := h.env.Tenant, testkit.NewTenant(t, h.env.DB)
	tokA, tokB := h.env.TokenFor(t, a, uuid.New(), "owner"), h.env.TokenFor(t, b, uuid.New(), "owner")
	id, _ := h.report(tokA, map[string]any{"text": "Secret plans: the order page freezes", "app": "console", "page_url": "/sales"})
	h.report(tokB, map[string]any{"text": "The order page freezes", "app": "console", "page_url": "/sales"})
	h.env.RunJobs(t, JobTriageFeedback)
	c := h.clusterOf(id)
	if c.Workspaces != 2 {
		t.Fatalf("cluster %+v", c)
	}
	var visible int
	if err := h.env.DB.InTenantReadTx(h.ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM notify.feedback_clusters`).Scan(&visible)
	}); err != nil || visible != 0 {
		t.Fatalf("a workspace reads clusters: %d %v", visible, err)
	}
	if err := h.env.DB.InTenantTx(h.ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `INSERT INTO notify.feedback_clusters (id, title, kind, severity, first_seen, last_seen, created_at, updated_at)
			VALUES ($1,'x','bug','low',now(),now(),now(),now())`, uuid.New())
		return err
	}); err == nil {
		t.Fatal("a workspace wrote a cluster")
	}
	if err := h.env.DB.InTenantTx(h.ctx, a, func(tx pgx.Tx) error {
		tag, err := tx.Exec(h.ctx, `UPDATE notify.feedback_clusters SET title='hijacked'`)
		if err == nil && tag.RowsAffected() != 0 {
			t.Fatal("a workspace changed a cluster")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if rec := h.env.Do(t, "GET", "/v1/notify/feedback", tokB, nil); strings.Contains(rec.Body.String(), "Secret plans") {
		t.Fatal("another workspace's report in a tester's list")
	}
	// B's "seen" never touches A's reports (RLS and the author filter)
	h.env.Do(t, "POST", "/v1/notify/feedback/seen", tokB, nil)
	if !h.item(id).Update.Unread {
		t.Fatal("B marked A's update seen")
	}
}

// TestFeedbackBackfillDoesNotPageOnCall: reports sent before automatic triage (or while it was off) are sorted by the
// sweep onto the board, but a stale one never pages on-call; a fresh one of the same cluster still does.
func TestFeedbackBackfillDoesNotPageOnCall(t *testing.T) {
	h := newHarness(t)
	tok := h.env.TokenFor(t, h.env.Tenant, uuid.New(), "sales")
	_ = h.env.Deps.Flags.Set(h.ctx, nil, FlagFeedbackAutoTriage, false, "test")
	old, _ := h.report(tok, map[string]any{"text": "bKash charged the shopper twice on the order page", "app": "console", "page_url": "/sales/orders/1", "kind": "bug"})
	_ = h.env.Deps.Flags.Set(h.ctx, nil, FlagFeedbackAutoTriage, true, "test")
	h.env.Clock.Advance(25 * time.Hour)
	if _, err := h.invoke(ActionFeedbackRetriage, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	h.env.RunJobs(t, JobTriageFeedback)
	h.env.RunJobs(t, JobEscalateFeedback)
	if c := h.clusterOf(old); c.Severity != "high" || c.EscalatedAt != nil || len(h.sent(TplFeedbackEscalation, "")) != 0 {
		t.Fatalf("a day-old report paged on-call: %+v", c)
	}
	tok = h.env.TokenFor(t, h.env.Tenant, uuid.New(), "sales") // the first one expired with the day
	fresh, _ := h.report(tok, map[string]any{"text": "bKash charged the shopper twice on the order page today", "app": "console", "page_url": "/sales/orders/2", "kind": "bug"})
	h.env.RunJobs(t, JobTriageFeedback)
	h.env.RunJobs(t, JobEscalateFeedback)
	if c := h.clusterOf(fresh); c.ID != h.clusterOf(old).ID || c.EscalatedAt == nil || len(h.sent(TplFeedbackEscalation, "")) != 1 {
		t.Fatalf("a fresh report of the cluster did not page: %+v", c)
	}
}
