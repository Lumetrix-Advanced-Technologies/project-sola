package closer

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// runAction implements every manifest action (the platform validated the
// input against InputSchema, enforced Confirm for dangerous ones and audits the call).
func (s *service) runAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.TenantID == nil {
		return nil, apperr.Invalid("tenant required", apperr.Field("tenant_id", "required", "closer actions are tenant-scoped"))
	}
	tid := *call.TenantID
	if out, handled, err := s.runMetaAction(ctx, tid, call); handled {
		return out, err
	}
	switch call.Key {
	case ActionPauseAll:
		var in struct {
			Reason string `json:"reason"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		reason := strings.TrimSpace(in.Reason)
		if reason == "" {
			reason = "paused from the ops console"
		}
		return s.SetPaused(ctx, tid, true, truncate(reason, 300))
	case ActionResumeAll:
		return s.SetPaused(ctx, tid, false, "")
	case ActionReprocess:
		var in struct {
			MessageID uuid.UUID `json:"message_id"`
		}
		if err := call.DecodeInput(&in); err != nil || in.MessageID == uuid.Nil {
			return nil, apperr.Invalid("invalid input", apperr.Field("message_id", "invalid", "a message id is required"))
		}
		return s.Reprocess(ctx, tid, in.MessageID)
	case ActionBroadcast:
		var in struct {
			BroadcastID uuid.UUID `json:"broadcast_id"`
		}
		if err := call.DecodeInput(&in); err != nil || in.BroadcastID == uuid.Nil {
			return nil, apperr.Invalid("invalid input", apperr.Field("broadcast_id", "invalid", "a broadcast id is required"))
		}
		return s.SendBroadcast(ctx, tid, in.BroadcastID, nil)
	case ActionTestChannel:
		var in struct {
			Channel     string `json:"channel"`
			RecipientID string `json:"recipient_id"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.TestChannel(ctx, tid, in.Channel, strings.TrimSpace(in.RecipientID))
	}
	return nil, apperr.NotFound("action", call.Key)
}

// Reprocess re-runs the agent for one inbound message (the earlier AI reply is detached and flagged "reprocessed").
func (s *service) Reprocess(ctx context.Context, tid, msgID uuid.UUID) (TurnResult, error) {
	var convID uuid.UUID
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		m, err := s.st.getMessage(ctx, tx, msgID)
		if err != nil {
			return err
		}
		if m.Direction != DirIn {
			return apperr.Unprocessable("not_inbound", "only customer messages can be reprocessed")
		}
		convID = m.ConversationID
		return nil
	})
	if err != nil {
		return TurnResult{}, err
	}
	return s.RunTurn(ctx, tid, convID, msgID, true)
}

// TestChannel validates the tenant's credentials for ch with the provider
// (Checker: no message) and, when recipient is set, sends a test message.
// Tokens never appear in the result or the logs.
func (s *service) TestChannel(ctx context.Context, tid uuid.UUID, ch, recipient string) (map[string]any, error) {
	if !ValidChannel(ch) {
		return nil, apperr.Invalid("invalid channel", apperr.Field("channel", "invalid", "messenger, instagram or whatsapp"))
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"channel": ch, "graph_api_version": cfg.GraphAPIVersion, "app_secret_configured": cfg.MetaAppSecret != "",
		"verify_token_configured": cfg.MetaVerifyToken != ""}
	switch ch {
	case channel.WhatsApp:
		out["access_token_configured"] = cfg.WhatsAppAccessToken != ""
		out["phone_number_id_configured"] = cfg.WhatsAppPhoneNumberID != ""
	default:
		out["access_token_configured"] = cfg.MetaPageAccessToken != ""
	}
	prov, name, err := s.provider(cfg, ch, false)
	if err != nil {
		out["ok"], out["error"] = false, apperr.From(err).Message
		return out, nil
	}
	out["provider"] = name
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ok := true
	if c, isChecker := prov.(channel.Checker); isChecker {
		info, err := c.Check(cctx)
		if err != nil {
			ok = false
			out["check_error"] = apperr.From(err).Message
			if apperr.HasCode(err, channel.CodeAuthFailed) {
				s.flagAccountAttentionAll(ctx, tid, ch, err.Error())
			}
		} else {
			out["check"] = info
		}
	}
	if recipient != "" {
		res, err := prov.Send(cctx, channel.OutboundMessage{RecipientID: strings.TrimPrefix(recipient, "+"), Text: testMessage(personaName(cfg.PersonaName, s.tenantName(ctx, tid)))})
		if err != nil {
			ok = false
			out["send_error"] = apperr.From(err).Message
		} else {
			out["sent_message_id"] = res.MessageID
		}
	}
	out["ok"] = ok
	return out, nil
}

// flagAccountAttentionAll marks every connected account of ch needs_attention (credentials are per channel, not per account).
func (s *service) flagAccountAttentionAll(ctx context.Context, tid uuid.UUID, ch, detail string) {
	accts, err := s.ListAccounts(ctx, tid)
	if err != nil {
		return
	}
	for _, a := range accts {
		if a.Channel == ch && a.Status == AccountConnected {
			s.flagAccountAttention(ctx, tid, ch, a.AccountID, detail)
		}
	}
}

// runRetentionJob deletes messages of conversations inactive for longer than
// message_retention_days (security.md §6.3) and re-queues itself for tomorrow.
func (s *service) runRetentionJob(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(apperr.BadRequest("tenant_required", "retention job without tenant"))
	}
	tid := *j.TenantID
	if s.killed(ctx, tid) {
		return jobs.RetryAfter(errKilled, time.Hour)
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	days := cfg.MessageRetentionDays
	if days < 30 {
		days = 30
	}
	before := s.now().AddDate(0, 0, -days)
	var total int64
	for i := 0; i < 50; i++ { // bounded batches per run
		n, err := db.TenantWrite(ctx, s.d.DB, tid, func(tx pgx.Tx) (int64, error) {
			return s.st.purgeOldMessages(ctx, tx, before, 1000)
		})
		if err != nil {
			return err
		}
		total += n
		if n < 1000 {
			break
		}
	}
	if total > 0 {
		s.d.Log.Info("closer: retention purge", "tenant_id", tid, "messages", total, "before", before)
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.ensureRetention(ctx, tx, tid) })
}

// health reports port availability, the brain, the integration mode and webhook routing.
func (s *service) health(ctx context.Context) module.Health {
	details := map[string]any{}
	status := module.HealthOK
	p := map[string]bool{
		"catalog":  ports.Has[contracts.Catalog](s.d.Ports),
		"orders":   ports.Has[contracts.Orders](s.d.Ports),
		"contacts": ports.Has[contracts.Contacts](s.d.Ports),
		"links":    ports.Has[contracts.Links](s.d.Ports),
		"vouchers": ports.Has[contracts.Vouchers](s.d.Ports),
	}
	details["ports"] = p
	if !p["catalog"] || !p["orders"] {
		status = module.HealthDegraded
		details["warning"] = "the agent needs contracts.Catalog and contracts.Orders to quote and take orders"
	}
	var routes map[string]int64
	err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT channel, active_routes FROM closer.route_stats()`)
		if err != nil {
			return err
		}
		defer rows.Close()
		routes = map[string]int64{}
		for rows.Next() {
			var ch string
			var n int64
			if err := rows.Scan(&ch, &n); err != nil {
				return err
			}
			routes[ch] = n
		}
		return rows.Err()
	})
	if err != nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"error": err.Error()}}
	}
	details["webhook_routes"] = routes
	if s.d.Integr != nil {
		details["integrations_mode"] = s.d.Integr.Mode()
		bctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if err := s.d.Integr.Brain().Health(bctx); err != nil {
			details["brain"] = "unavailable (deterministic fallback)"
			if s.d.Config.BrainURL != "" && status == module.HealthOK {
				status = module.HealthDegraded
			}
		} else {
			details["brain"] = "ok"
		}
		if !s.d.Integr.Simulated() {
			details["channel_adapters"] = channel.Adapters.Names()
		}
	}
	details["sandbox_provider"] = ikit.SimulatorName
	s.channelHealth(ctx, details)
	if s.metaHealth(ctx, details) && status == module.HealthOK {
		status = module.HealthDegraded
	}
	if s.metaVersionHealth(ctx, details) && status == module.HealthOK {
		status = module.HealthDegraded
	}
	if s.pastedTokenHealth(ctx, details) && status == module.HealthOK { // pasted tokens in live (A6; meta_connect.go)
		status = module.HealthDegraded
	}
	return module.Health{Status: status, Details: details}
}

// Row caps of the cross-workspace health lists, mirroring the LIMITs of closer.channel_health() (workspace × channel
// rows, migration 0011) and closer.meta_health() (workspaces, migration 0004). A list that reaches its cap says
// "truncated": true, and ops treats a workspace missing from it as unread, never as "none connected" (BUG-1028).
// Variables so tests can lower them.
var (
	channelHealthCap = 1500
	metaHealthCap    = 500
)

// channelHealth adds the inbox channels connected per workspace (closer.channel_accounts, not disconnected): every
// channel the console inbox lists, connected one-click, with a pasted token, by the demo seed or in the simulator.
// meta_connect counts the one-click assets only (N-08). Ids and counters only (D-932); it never degrades the module.
// The list stops at channelHealthCap rows (ordered by workspace); when it does, the last workspace's counts may be
// partial, so that workspace is dropped and the list is marked truncated (BUG-1028).
func (s *service) channelHealth(ctx context.Context, details map[string]any) {
	type row struct {
		TenantID       uuid.UUID `json:"tenant_id"`
		Messenger      int64     `json:"messenger"`
		Instagram      int64     `json:"instagram"`
		WhatsApp       int64     `json:"whatsapp"`
		NeedsAttention int64     `json:"needs_attention"`
	}
	rows := []*row{}
	read := 0
	err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		rs, err := tx.Query(ctx, `SELECT tenant_id, channel, accounts, needs_attention FROM closer.channel_health()`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for read < channelHealthCap && rs.Next() {
			read++
			var tid uuid.UUID
			var ch string
			var n, attention int64
			if err := rs.Scan(&tid, &ch, &n, &attention); err != nil {
				return err
			}
			if len(rows) == 0 || rows[len(rows)-1].TenantID != tid { // ordered by tenant
				rows = append(rows, &row{TenantID: tid})
			}
			r := rows[len(rows)-1]
			switch contracts.Channel(ch) {
			case contracts.ChannelMessenger:
				r.Messenger = n
			case contracts.ChannelInstagram:
				r.Instagram = n
			case contracts.ChannelWhatsApp:
				r.WhatsApp = n
			}
			r.NeedsAttention += attention
		}
		return rs.Err()
	})
	if err != nil {
		details["channels"] = map[string]any{"error": apperr.From(err).Code}
		return
	}
	truncated := read >= channelHealthCap
	if truncated && len(rows) > 0 {
		rows = rows[:len(rows)-1] // the cap may have cut the last workspace's channels: leave it out, never under-count it
	}
	details["channels"] = map[string]any{"workspaces": rows, "truncated": truncated}
}
