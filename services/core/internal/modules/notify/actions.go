package notify

import (
	"context"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Actions (ops console, audited by ops).
const (
	ActionStatus            = "notify.status"
	ActionSendTest          = "notify.send_test"
	ActionMailDNSCheck      = "notify.mail_dns_check"
	ActionSuppressionAdd    = "notify.suppression_add"
	ActionSuppressionRemove = "notify.suppression_remove"
	ActionSuppressionList   = "notify.suppression_list"
	ActionRetryFailed       = "notify.retry_failed"
	ActionPurgeMessages     = "notify.purge_messages"
	ActionFeedbackList      = "notify.feedback_list"
	ActionFeedbackTriage    = "notify.feedback_triage"
)

func obj(required []any, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var channelProp = map[string]any{"type": "string", "enum": []any{ChannelEmail, ChannelSMS}}

func actionSpecs() []module.ActionSpec {
	statusEnum := make([]any, len(FeedbackStatuses))
	for i, s := range FeedbackStatuses {
		statusEnum[i] = s
	}
	specs := []module.ActionSpec{
		{Key: ActionStatus, Title: "Sending status", Scope: module.ScopeGlobal,
			Description: "Which transports this server uses (SMTP or simulator, SMS routes, bounce reader, chat), and the queue: messages waiting, failed in the last 24 hours. Never shows a secret."},
		{Key: ActionSendTest, Title: "Send a test message", Scope: module.ScopeGlobal,
			Description: "Sends a test email or SMS now, through the real transport, and reports the outcome (deliverability check after DNS changes; use a mail-tester address for a spam score).",
			InputSchema: obj([]any{"channel", "to"}, map[string]any{"channel": channelProp,
				"to":     map[string]any{"type": "string", "minLength": 3, "maxLength": 254, "description": "Email address or phone number."},
				"locale": map[string]any{"type": "string", "enum": []any{"en", "bn"}}})},
		{Key: ActionMailDNSCheck, Title: "Check the mail DNS records", Scope: module.ScopeGlobal,
			Description: "Looks up MX, SPF, DKIM, DMARC, MTA-STS and TLS-RPT of the sending domain and the reverse DNS of the mail host (kb/runbooks/email-and-sms.md §3).",
			InputSchema: obj(nil, map[string]any{
				"domain":   map[string]any{"type": "string", "pattern": `^[a-z0-9.-]+\.[a-z]{2,}$`, "description": "Default: the domain of email.from_address."},
				"selector": map[string]any{"type": "string", "pattern": `^[a-z0-9-]{1,63}$`, "default": "owl1"}})},
		{Key: ActionSuppressionAdd, Title: "Block an address", Scope: module.ScopeGlobal,
			Description: "Stops every message to an email address or phone number (abuse, a wrong number, a person's request).",
			InputSchema: obj([]any{"channel", "address"}, map[string]any{"channel": channelProp,
				"address": map[string]any{"type": "string", "minLength": 3, "maxLength": 254},
				"reason":  map[string]any{"type": "string", "enum": []any{"manual", "invalid", "unsubscribe"}, "default": "manual"},
				"detail":  map[string]any{"type": "string", "maxLength": 300}})},
		{Key: ActionSuppressionRemove, Title: "Unblock an address", Scope: module.ScopeGlobal, Dangerous: true,
			Description: "Removes an address from the suppression list. A hard bounce or a spam complaint was recorded for a reason: sending again harms the server's reputation.",
			InputSchema: obj([]any{"channel", "address"}, map[string]any{"channel": channelProp,
				"address": map[string]any{"type": "string", "minLength": 3, "maxLength": 254}})},
		{Key: ActionSuppressionList, Title: "List blocked addresses", Scope: module.ScopeGlobal,
			Description: "The suppression list, newest first (addresses masked).",
			InputSchema: obj(nil, map[string]any{"channel": channelProp, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 500}})},
		{Key: ActionRetryFailed, Title: "Retry failed messages", Scope: module.ScopeGlobal,
			Description: "Queues again the messages that failed in the last N hours (after fixing the mail server or an SMS route). Account messages are never re-sent: their one-time passwords and codes were not stored. Neither are messages that carried a capability link (the autopilot's approve and stop links): the link is dropped when a message fails.",
			InputSchema: obj(nil, map[string]any{"since_hours": map[string]any{"type": "integer", "minimum": 1, "maximum": 168, "default": 24},
				"channel": channelProp, "dry_run": map[string]any{"type": "boolean", "default": false}})},
		{Key: ActionPurgeMessages, Title: "Purge old delivery records", Scope: module.ScopeGlobal, Dangerous: true,
			Description: "Deletes delivery records older than N days (default: retention.messages_days), expired screenshots, closed reports and expired blocks now instead of at the next clean-up.",
			InputSchema: obj(nil, map[string]any{"older_than_days": map[string]any{"type": "integer", "minimum": 1, "maximum": 3650},
				"dry_run": map[string]any{"type": "boolean", "default": false}})},
		{Key: ActionFeedbackList, Title: "Feedback reports", Scope: module.ScopeGlobal,
			Description: "Testers' reports, newest first (text shortened; full report and screenshot through the ops feedback view).",
			InputSchema: obj(nil, map[string]any{
				"status":    map[string]any{"type": "array", "uniqueItems": true, "items": map[string]any{"type": "string", "enum": statusEnum}},
				"severity":  map[string]any{"type": "string", "enum": []any{"low", "normal", "high", "blocker"}},
				"tenant_id": map[string]any{"type": "string", "format": "uuid"},
				"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 100}})},
		{Key: ActionFeedbackTriage, Title: "Triage a feedback report", Scope: module.ScopeGlobal,
			Description: "Sets status, assignee, the bug-log reference (BUG-NNNN) and a note; notify_submitter emails the author when it is closed.",
			InputSchema: obj([]any{"feedback_id"}, map[string]any{
				"feedback_id":      map[string]any{"type": "string", "format": "uuid"},
				"status":           map[string]any{"type": "string", "enum": statusEnum},
				"assignee":         map[string]any{"type": "string", "maxLength": 200},
				"bug_ref":          map[string]any{"type": "string", "pattern": `^(BUG-[0-9]{4,5})?$`},
				"note":             map[string]any{"type": "string", "maxLength": 2000},
				"notify_submitter": map[string]any{"type": "boolean", "default": false}})},
	}
	return append(specs, triageActionSpecs(statusEnum)...)
}

// RunAction implements module.ActionRunner.
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.Actor.Type != "" {
		ctx = audit.WithActor(ctx, call.Actor)
	}
	s := m.svc
	if out, ok, err := s.runTriageAction(ctx, call); ok {
		return out, err
	}
	switch call.Key {
	case ActionStatus:
		return s.statusReport(ctx)
	case ActionSendTest:
		var in struct{ Channel, To, Locale string }
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.sendTest(ctx, in.Channel, in.To, in.Locale)
	case ActionMailDNSCheck:
		var in struct{ Domain, Selector string }
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		if in.Domain == "" {
			in.Domain = strings.SplitN(s.settings(ctx, uuid.Nil).Email.FromAddress+"@", "@", 3)[1]
		}
		if in.Selector == "" {
			in.Selector = "owl1"
		}
		return mailDNSCheck(ctx, net.DefaultResolver, in.Domain, in.Selector), nil
	case ActionSuppressionAdd:
		var in struct{ Channel, Address, Reason, Detail string }
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		if in.Reason == "" {
			in.Reason = "manual"
		}
		changed, err := s.suppressAddr(ctx, in.Channel, in.Address, in.Reason, in.Detail, nil)
		return map[string]any{"blocked": true, "changed": changed, "address": hint(in.Channel, normAddr(in.Channel, in.Address))}, err
	case ActionSuppressionRemove:
		var in struct{ Channel, Address string }
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		n, err := s.unsuppress(ctx, in.Channel, in.Address)
		return map[string]any{"removed": n}, err
	case ActionSuppressionList:
		var in struct {
			Channel string
			Limit   int
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		var out []Suppression
		err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			var err error
			out, err = s.st.listSuppressions(ctx, tx, in.Channel, in.Limit)
			return err
		})
		return map[string]any{"data": out}, err
	case ActionRetryFailed:
		var in struct {
			SinceHours int    `json:"since_hours"`
			Channel    string `json:"channel"`
			DryRun     bool   `json:"dry_run"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		if in.SinceHours == 0 {
			in.SinceHours = 24
		}
		return s.retryFailed(ctx, time.Duration(in.SinceHours)*time.Hour, in.Channel, in.DryRun)
	case ActionPurgeMessages:
		var in struct {
			OlderThanDays int  `json:"older_than_days"`
			DryRun        bool `json:"dry_run"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.maintain(ctx, in.OlderThanDays, in.DryRun)
	case ActionFeedbackList:
		var in struct {
			Status   []string   `json:"status"`
			Severity string     `json:"severity"`
			TenantID *uuid.UUID `json:"tenant_id"`
			Limit    int        `json:"limit"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		p, err := desk{s}.ListFeedback(ctx, contracts.FeedbackQuery{Status: in.Status, Severity: in.Severity, TenantID: in.TenantID, Limit: in.Limit})
		if err != nil {
			return nil, err
		}
		// the action result is audited by ops: keep it short (no user agent, text shortened)
		rows := make([]map[string]any, 0, len(p.Data))
		for _, f := range p.Data {
			rows = append(rows, map[string]any{"id": f.ID, "tenant_id": f.TenantID, "created_at": f.CreatedAt, "kind": f.Kind,
				"severity": f.Severity, "status": f.Status, "app": f.App, "page_url": f.PageURL, "user_email": f.UserEmail,
				"text": excerpt(f.Text, 280), "has_screenshot": f.HasScreenshot, "assignee": f.Assignee, "bug_ref": f.BugRef,
				"area": f.Area, "team": f.Team, "cluster_id": f.ClusterID, "duplicate_of": f.DuplicateOf, "triage_source": f.TriageSource})
		}
		return map[string]any{"data": rows, "next_cursor": p.NextCursor}, nil
	case ActionFeedbackTriage:
		var in struct {
			FeedbackID      uuid.UUID `json:"feedback_id"`
			Status          *string   `json:"status"`
			Assignee        *string   `json:"assignee"`
			BugRef          *string   `json:"bug_ref"`
			Note            *string   `json:"note"`
			NotifySubmitter bool      `json:"notify_submitter"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		f, err := desk{s}.TriageFeedback(ctx, in.FeedbackID, contracts.FeedbackTriage{Status: in.Status, Assignee: in.Assignee,
			BugRef: in.BugRef, Note: in.Note, NotifySubmitter: in.NotifySubmitter})
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": f.ID, "status": f.Status, "assignee": f.Assignee, "bug_ref": f.BugRef, "triaged_at": f.TriagedAt}, nil
	}
	return nil, apperr.NotFound("action", call.Key)
}

// statusReport is notify.status.
func (s *service) statusReport(ctx context.Context) (map[string]any, error) {
	out := map[string]any{"transports": s.tr.status(), "templates": TemplateIDs()}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var queued, failed, held int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status IN ('queued','sending')),
			count(*) FILTER (WHERE status='failed' AND updated_at > $1),
			count(*) FILTER (WHERE status='queued' AND not_before > $2)
			FROM notify.messages`, s.now().Add(-24*time.Hour), s.now()).Scan(&queued, &failed, &held); err != nil {
			return err
		}
		out["queue"] = map[string]any{"waiting": queued, "held_quiet_or_rate": held, "failed_24h": failed}
		return nil
	})
	return out, err
}

// sendTest sends test_message now and reports the outcome.
func (s *service) sendTest(ctx context.Context, channel, to, locale string) (map[string]any, error) {
	server := s.tr.mailer.Name()
	if channel == ChannelEmail && s.tr.realEmail() {
		server = s.tr.cfg.SMTP.Redacted()
	}
	if channel == ChannelSMS {
		server = strings.Join(s.tr.realSMS(), ",")
		if server == "" {
			server = "simulator"
		}
	}
	real, m, err := s.sendNow(ctx, outgoing{Channel: channel, Template: TplTest, Recipient: to, Locale: locale,
		Data: map[string]string{"server": server}}, 30*time.Second)
	out := map[string]any{"message_id": m.ID, "status": m.Status, "provider": m.Provider, "left_the_server": real}
	if err != nil {
		out["error"] = clip(err.Error(), 300)
		if m.ID == uuid.Nil {
			return nil, err
		}
	}
	return out, nil
}

// retryFailed re-queues recent failures: never account messages, whose secrets were not stored, nor a template with
// Links, whose link was dropped when the message failed (linksJSON), so a retry would send its placeholder.
func (s *service) retryFailed(ctx context.Context, since time.Duration, channel string, dryRun bool) (map[string]any, error) {
	var ids []Message
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+msgCols+` FROM notify.messages WHERE status='failed' AND category NOT IN ('account')
			AND NOT (template = ANY($3)) AND updated_at > $1 AND ($2 = '' OR channel = $2) ORDER BY created_at LIMIT 500`,
			s.now().Add(-since), channel, linkTemplates())
		if err != nil {
			return err
		}
		for rows.Next() {
			m, err := scanMessage(rows)
			if err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, m)
		}
		rows.Close()
		if err := rows.Err(); err != nil || dryRun {
			return err
		}
		now := s.now()
		for _, m := range ids {
			cfg := s.settings(ctx, deref(m.TenantID))
			m.Status, m.StatusReason, m.Attempts, m.NotBefore = StatusQueued, "retried by an operator", 0, nil
			if err := s.st.updateMessage(ctx, tx, m, now); err != nil {
				return err
			}
			if err := s.schedule(ctx, tx, m, cfg); err != nil {
				return err
			}
		}
		return nil
	})
	key := "requeued"
	if dryRun {
		key = "would_requeue"
	}
	return map[string]any{key: len(ids), "dry_run": dryRun}, err
}

// purgeAlpha removes the platform rows of the alpha (module.AlphaPurger).
func (s *service) purgeAlpha(ctx context.Context, dryRun bool) (map[string]int64, error) {
	out := map[string]int64{}
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		for kind, where := range map[string]string{
			"platform_messages": "notify.messages WHERE tenant_id IS NULL",
			"platform_feedback": "notify.feedback WHERE tenant_id IS NULL",
			"feedback_clusters": "notify.feedback_clusters", // platform data spanning workspaces (alpha reports)
			"suppressions":      "notify.suppressions",
		} {
			var n int64
			if dryRun {
				if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+where).Scan(&n); err != nil {
					return err
				}
			} else {
				tag, err := tx.Exec(ctx, `DELETE FROM `+where)
				if err != nil {
					return err
				}
				n = tag.RowsAffected()
			}
			out[kind] = n
		}
		return nil
	})
	return out, err
}

// --- DNS check -------------------------------------------------------------------------------------------------

// resolver is net.Resolver's subset used by the check (tests fake it).
type resolver interface {
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
	LookupHost(ctx context.Context, host string) ([]string, error)
	LookupAddr(ctx context.Context, addr string) ([]string, error)
}

// DNSCheck is one record of the mail DNS checklist.
type DNSCheck struct {
	Record string `json:"record"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Found  string `json:"found,omitempty"`
	Want   string `json:"want"`
}

// mailDNSCheck looks up the records a self-hosted sender needs (Gmail's and Yahoo's sender rules: SPF, DKIM and
// DMARC aligned on the From domain, a matching PTR, TLS).
func mailDNSCheck(ctx context.Context, r resolver, domain, selector string) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	mailHost := "mail." + domain
	txt := func(name, prefix string) (string, bool) {
		recs, err := r.LookupTXT(ctx, name)
		if err != nil {
			return "", false
		}
		for _, t := range recs {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(t)), strings.ToLower(prefix)) {
				return clip(t, 300), true
			}
		}
		return "", false
	}
	var checks []DNSCheck
	mx := DNSCheck{Record: "MX", Name: domain, Want: mailHost + "."}
	if recs, err := r.LookupMX(ctx, domain); err == nil {
		var hosts []string
		for _, x := range recs {
			hosts = append(hosts, x.Host)
			if strings.EqualFold(strings.TrimSuffix(x.Host, "."), mailHost) {
				mx.OK = true
			}
		}
		mx.Found = strings.Join(hosts, ", ")
	}
	checks = append(checks, mx)
	for _, c := range []struct{ rec, name, prefix, want string }{
		{"SPF", domain, "v=spf1", "v=spf1 mx -all (or ip4:<mail IP>)"},
		{"DKIM", selector + "._domainkey." + domain, "v=DKIM1", "v=DKIM1; k=rsa; p=<public key of selector " + selector + ">"},
		{"DMARC", "_dmarc." + domain, "v=DMARC1", "v=DMARC1; p=none (then quarantine); rua=mailto:dmarc@" + domain},
		{"MTA-STS", "_mta-sts." + domain, "v=STSv1", "v=STSv1; id=<date>"},
		{"TLS-RPT", "_smtp._tls." + domain, "v=TLSRPTv1", "v=TLSRPTv1; rua=mailto:tls-reports@" + domain},
	} {
		found, ok := txt(c.name, c.prefix)
		checks = append(checks, DNSCheck{Record: c.rec, Name: c.name, OK: ok, Found: found, Want: c.want})
	}
	ptr := DNSCheck{Record: "PTR", Name: mailHost, Want: "every address of " + mailHost + " points back to " + mailHost}
	if addrs, err := r.LookupHost(ctx, mailHost); err == nil && len(addrs) > 0 {
		ptr.OK = true
		var found []string
		for _, a := range addrs {
			names, err := r.LookupAddr(ctx, a)
			match := false
			for _, n := range names {
				match = match || strings.EqualFold(strings.TrimSuffix(n, "."), mailHost)
			}
			if err != nil || !match {
				ptr.OK = false
			}
			found = append(found, a+" → "+strings.Join(names, ","))
		}
		ptr.Found = strings.Join(found, "; ")
	}
	checks = append(checks, ptr)
	all := true
	for _, c := range checks {
		all = all && c.OK
	}
	return map[string]any{"domain": domain, "selector": selector, "ok": all, "checks": checks}
}
