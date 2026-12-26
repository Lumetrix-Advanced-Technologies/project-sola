package closer

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

type metrics struct {
	messages   *prometheus.CounterVec   // direction, channel, sender
	turns      *prometheus.CounterVec   // intent, outcome
	handoffs   *prometheus.CounterVec   // reason
	webhooks   *prometheus.CounterVec   // channel, result
	brainFalls *prometheus.CounterVec   // op
	guardrail  *prometheus.CounterVec   // reason
	variants   *prometheus.CounterVec   // variant, reason (replies that asked for Owletly's own model)
	broadcasts *prometheus.CounterVec   // result
	orders     *prometheus.CounterVec   // via
	turnTime   *prometheus.HistogramVec // outcome
}

type service struct {
	d  *module.Deps
	st store
	m  metrics

	simMu   sync.Mutex
	sims    map[string]*channel.Simulator // sandbox simulators per channel (never a live adapter)
	metaSim *channel.MetaSimulator        // Meta connect simulator (simulator mode)
}

func newService(d *module.Deps) *service {
	s := &service{d: d, sims: map[string]*channel.Simulator{}}
	if d.Metrics != nil {
		s.m = metrics{
			messages:   d.Metrics.Counter(ModuleID, "messages_total", "Chat messages stored", "direction", "channel", "sender"),
			turns:      d.Metrics.Counter(ModuleID, "agent_turns_total", "AI agent turns by intent and outcome", "intent", "outcome"),
			handoffs:   d.Metrics.Counter(ModuleID, "handoffs_total", "Conversations handed to a human", "reason"),
			webhooks:   d.Metrics.Counter(ModuleID, "webhooks_total", "Provider webhook requests", "channel", "result"),
			brainFalls: d.Metrics.Counter(ModuleID, "brain_fallback_total", "Brain calls answered by the local heuristic", "op"),
			guardrail:  d.Metrics.Counter(ModuleID, "guardrail_rejections_total", "AI replies replaced by templates (core guardrail)", "reason"),
			variants: d.Metrics.Counter(ModuleID, "llm_variant_replies_total",
				"Replies that asked for Owletly's own model, by the variant that phrased them and why own did not", "variant", "reason"),
			broadcasts: d.Metrics.Counter(ModuleID, "broadcast_messages_total", "Broadcast recipients by result", "result"),
			orders:     d.Metrics.Counter(ModuleID, "orders_total", "Orders and checkout links produced by the agent", "via"),
			turnTime: d.Metrics.Histogram(ModuleID, "agent_turn_seconds", "Agent turn latency", []float64{.05, .1, .25, .5, 1, 2, 4, 8, 16},
				"outcome"),
		}
	}
	return s
}

func inc(c *prometheus.CounterVec, labels ...string) {
	if c != nil {
		c.WithLabelValues(labels...).Inc()
	}
}

func (s *service) now() time.Time { return s.d.Clock.Now().UTC() }

// --- ports (resolved at call time; providers may initialise after closer) -----------------------

func (s *service) contacts() (contracts.Contacts, bool) {
	c, err := ports.Get[contracts.Contacts](s.d.Ports)
	return c, err == nil
}

func (s *service) catalog() (contracts.Catalog, error) {
	c, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("catalog_unavailable", "owlERP Stock (contracts.Catalog) is not available")
	}
	return c, nil
}

func (s *service) inventory() (contracts.Inventory, bool) {
	i, err := ports.Get[contracts.Inventory](s.d.Ports)
	return i, err == nil
}

func (s *service) orders() (contracts.Orders, error) {
	o, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("orders_unavailable", "owlKEEPER Sales (contracts.Orders) is not available")
	}
	return o, nil
}

func (s *service) links() (contracts.Links, error) {
	l, err := ports.Get[contracts.Links](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("links_unavailable", "owlKEEPER Checkout (contracts.Links) is not available")
	}
	return l, nil
}

func (s *service) vouchers() (contracts.Vouchers, bool) {
	v, err := ports.Get[contracts.Vouchers](s.d.Ports)
	return v, err == nil
}

// --- events / audit ------------------------------------------------------------------------------

func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ, subject string, data any) error {
	evt, err := events.New(tenantID, typ, subject, data)
	if err != nil {
		return err
	}
	evt.Source = ModuleID
	return s.d.Bus.PublishTx(ctx, tx, evt)
}

func (s *service) audit(ctx context.Context, tx pgx.Tx, action, resource, id string, before, after any) error {
	if s.d.Audit == nil {
		return nil
	}
	return s.d.Audit.Record(ctx, tx, audit.Entry{Action: action, Resource: resource, ResourceID: id, Before: before, After: after})
}

// actorName is who did something, in the platform's actor format: "user:<id> (<name>)" like checkout links
// and the audit log (the name lets the console show it without another lookup); the bare principal subject
// when no audit actor is on the context.
func actorName(ctx context.Context) string {
	if a := audit.ActorFrom(ctx); a.Type != "" {
		return a.String()
	}
	if p, ok := httpx.PrincipalFrom(ctx); ok {
		return p.Subject()
	}
	return audit.ActorFrom(ctx).String()
}

func (s *service) tenantName(ctx context.Context, tenantID uuid.UUID) string {
	if s.d.Platform == nil || s.d.Platform.Tenancy == nil {
		return ""
	}
	t, err := s.d.Platform.Tenancy.GetTenant(ctx, tenantID)
	if err != nil {
		return ""
	}
	return t.Name
}

// killed reports a tenant/global kill switch on closer (D-059: persist, do not process).
func (s *service) killed(ctx context.Context, tenantID uuid.UUID) bool {
	if s.d.Platform == nil || s.d.Platform.Tenancy == nil {
		return false
	}
	k, err := s.d.Platform.Tenancy.IsKilled(ctx, tenantID, ModuleID)
	return err == nil && k
}

// --- channel providers ---------------------------------------------------------------------------

// sandboxSim returns the module-local simulator used for sandbox conversations
// ("Try the agent"): it never reaches a real customer, whatever the integrations mode.
func (s *service) sandboxSim(ch string) *channel.Simulator {
	s.simMu.Lock()
	defer s.simMu.Unlock()
	if sim, ok := s.sims[ch]; ok {
		return sim
	}
	sim := channel.NewSimulator(ikit.Config{Name: ch, Clock: s.d.Clock})
	s.sims[ch] = sim
	return sim
}

// provider resolves the adapter for a conversation: the sandbox simulator,
// the hub simulator (OWLETLY_INTEGRATIONS_MODE=simulator) or the live Graph
// adapter built from the tenant's secret settings (never logged).
func (s *service) provider(cfg Settings, ch string, sandbox bool) (channel.Provider, string, error) {
	if sandbox {
		return s.sandboxSim(ch), ikit.SimulatorName, nil
	}
	if s.d.Integr == nil {
		return s.sandboxSim(ch), ikit.SimulatorName, nil
	}
	p, err := s.d.Integr.Channel(ch, cfg.MetaCredentials(ch))
	if err != nil {
		return nil, "", err
	}
	name := ch
	if s.d.Integr.Simulated() {
		name = ikit.SimulatorName
	}
	return p, name, nil
}

// =================================================================================================
// Inbox use-cases
// =================================================================================================

func (s *service) decorate(c *Conversation, cfg Settings) {
	c.WindowOpen = c.Sandbox || WindowOpen(c.LastInboundAt, s.now(), cfg.MessagingWindowHours)
}

// ListConversations returns one inbox page.
func (s *service) ListConversations(ctx context.Context, tenantID uuid.UUID, f ConversationFilter, limit int) ([]Conversation, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var out []Conversation
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if out, err = s.st.listConversations(ctx, tx, f, limit); err != nil {
			return err
		}
		return s.st.setBilledTypes(ctx, tx, out)
	})
	for i := range out {
		s.decorate(&out[i], cfg)
	}
	return out, err
}

// GetConversation returns one conversation.
func (s *service) GetConversation(ctx context.Context, tenantID, id uuid.UUID) (Conversation, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Conversation{}, err
	}
	var c Conversation
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if c, err = s.st.getConversation(ctx, tx, id, false); err != nil {
			return err
		}
		one := []Conversation{c}
		err = s.st.setBilledTypes(ctx, tx, one)
		c = one[0]
		return err
	})
	s.decorate(&c, cfg)
	return c, err
}

// ListMessages returns messages newest first.
func (s *service) ListMessages(ctx context.Context, tenantID, convID uuid.UUID, beforeAt *time.Time, beforeID uuid.UUID, limit int) ([]Message, error) {
	var out []Message
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := s.st.getConversation(ctx, tx, convID, false); err != nil {
			return err
		}
		var err error
		out, err = s.st.listMessages(ctx, tx, convID, beforeAt, beforeID, limit)
		return err
	})
	return out, err
}

// Overview is the inbox header for the console.
type Overview struct {
	Counts          map[string]int   `json:"counts"`
	Agent           AgentState       `json:"agent"`
	Accounts        []ChannelAccount `json:"channel_accounts"`
	IntegrationMode string           `json:"integrations_mode" ts:"'simulator' | 'live' | (string & {})"`
	Autopilot       bool             `json:"autopilot_flag"`
	BrainProvider   string           `json:"brain"`
}

// Overview returns counters, the agent switchboard and connected accounts.
func (s *service) Overview(ctx context.Context, tenantID uuid.UUID) (Overview, error) {
	out := Overview{Accounts: []ChannelAccount{}, IntegrationMode: "simulator", Autopilot: s.d.Flags.Enabled(ctx, tenantID, FlagAutopilot)}
	if s.d.Integr != nil {
		out.IntegrationMode = s.d.Integr.Mode()
		out.BrainProvider = "owletly-brain"
		if err := s.d.Integr.Brain().Health(ctx); err != nil {
			out.BrainProvider = "core-heuristic"
		}
	}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if out.Counts, err = s.st.conversationCounts(ctx, tx); err != nil {
			return err
		}
		if out.Agent, err = s.st.agentState(ctx, tx, false); err != nil {
			return err
		}
		accts, err := s.st.listAccounts(ctx, tx)
		if accts != nil {
			out.Accounts = accts
		}
		return err
	})
	return out, err
}

// MarkRead clears the unread counter.
func (s *service) MarkRead(ctx context.Context, tenantID, convID uuid.UUID) (Conversation, error) {
	return s.mutate(ctx, tenantID, convID, "", func(tx pgx.Tx, c *Conversation) error {
		c.UnreadCount = 0
		return nil
	})
}

// mutate loads a conversation FOR UPDATE, applies fn, saves it and (when action != "") audits it.
func (s *service) mutate(ctx context.Context, tenantID, convID uuid.UUID, action string, fn func(tx pgx.Tx, c *Conversation) error) (Conversation, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Conversation{}, err
	}
	var out Conversation
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.getConversation(ctx, tx, convID, true)
		if err != nil {
			return err
		}
		before := c
		if err := fn(tx, &c); err != nil {
			return err
		}
		if err := s.st.updateConversation(ctx, tx, &c); err != nil {
			return err
		}
		out = c
		if action == "" {
			return nil
		}
		return s.audit(ctx, tx, action, "closer.conversation", c.ID.String(), auditView(before), auditView(c))
	})
	s.decorate(&out, cfg)
	return out, err
}

// auditView is the non-PII projection of a conversation for the audit log.
func auditView(c Conversation) map[string]any {
	return map[string]any{"status": c.Status, "stage": c.Stage, "autopilot": c.Autopilot, "assignee_user_id": c.AssigneeUserID,
		"outcome": c.Outcome, "handoff_reason": c.HandoffReason}
}

// Assign sets (or clears) the conversation's assignee.
func (s *service) Assign(ctx context.Context, tenantID, convID uuid.UUID, userID *uuid.UUID) (Conversation, error) {
	return s.mutate(ctx, tenantID, convID, "closer.conversation.assigned", func(tx pgx.Tx, c *Conversation) error {
		c.AssigneeUserID = userID
		if c.Status == StatusClosed {
			c.Status, c.ClosedAt = StatusOpen, nil
		}
		return nil
	})
}

// SetAutopilot turns the AI agent on/off for one conversation. Turning it on
// releases a handed-off conversation back to the agent (stage browsing).
func (s *service) SetAutopilot(ctx context.Context, tenantID, convID uuid.UUID, on bool) (Conversation, error) {
	return s.mutate(ctx, tenantID, convID, "closer.conversation.autopilot_changed", func(tx pgx.Tx, c *Conversation) error {
		c.Autopilot = on
		if on && c.Stage == StageHandoff {
			c.Stage, c.HandoffReason, c.HandedOffAt = StageBrowsing, nil, nil
			c.Context.LowConfidenceStreak, c.Context.UnknownStreak, c.Context.NegativeStreak = 0, 0, 0
			c.Context.GuardrailRejections, c.Context.AITurns, c.Context.Awaiting = 0, 0, ""
		}
		return nil
	})
}

// TakeOver hands a conversation to a human from the inbox (autopilot off, stage handoff).
func (s *service) TakeOver(ctx context.Context, tenantID, convID uuid.UUID, userID *uuid.UUID) (Conversation, error) {
	return s.mutate(ctx, tenantID, convID, "closer.conversation.taken_over", func(tx pgx.Tx, c *Conversation) error {
		if userID != nil {
			c.AssigneeUserID = userID
		}
		return s.handoffTx(ctx, tx, c, HandoffManual, "inbox")
	})
}

// handoffTx moves c to the human queue and publishes closer.conversation.handed_off.
func (s *service) handoffTx(ctx context.Context, tx pgx.Tx, c *Conversation, reason, detail string) error {
	now := s.now()
	already := c.Stage == StageHandoff
	c.Stage, c.Autopilot = StageHandoff, false
	c.HandoffReason, c.HandedOffAt = &reason, &now
	c.Context.Awaiting = ""
	if c.Status == StatusClosed {
		c.Status, c.ClosedAt = StatusOpen, nil
	}
	if already {
		return nil
	}
	inc(s.m.handoffs, reason)
	return s.publish(ctx, tx, db0(tx), EvConversationHandedOff, c.ID.String(), map[string]any{
		"conversation_id": c.ID, "contact_id": c.ContactID, "channel": c.Channel, "reason": catalogHandoffReason(reason),
		"detail": detail, "assigned_user_id": c.AssigneeUserID, "sandbox": c.Sandbox})
}

// catalogHandoffReason maps closer reasons onto the catalog enum (manual → customer_request is wrong; use policy).
func catalogHandoffReason(r string) string {
	switch r {
	case HandoffLowConfidence, HandoffCustomerRequest, HandoffComplaint, HandoffPolicy:
		return r
	}
	return HandoffPolicy
}

// Close ends a conversation with an outcome and publishes closer.conversation.closed.
func (s *service) Close(ctx context.Context, tenantID, convID uuid.UUID, outcome string) (Conversation, error) {
	return s.mutate(ctx, tenantID, convID, "closer.conversation.closed", func(tx pgx.Tx, c *Conversation) error {
		return s.closeTx(ctx, tx, c, outcome)
	})
}

func (s *service) closeTx(ctx context.Context, tx pgx.Tx, c *Conversation, outcome string) error {
	if outcome == "" {
		switch {
		case c.OrderID != nil || c.Stage == StageOrdered:
			outcome = "ordered"
		case c.Stage == StageHandoff:
			outcome = "handed_off"
		default:
			outcome = "resolved"
		}
	}
	switch outcome {
	case "ordered", "abandoned", "resolved", "handed_off":
	default:
		return apperr.Invalid("invalid outcome", apperr.Field("outcome", "invalid", "use ordered, abandoned, resolved or handed_off"))
	}
	if c.Status == StatusClosed {
		return nil
	}
	now := s.now()
	c.Status, c.ClosedAt, c.Outcome, c.UnreadCount = StatusClosed, &now, &outcome, 0
	return s.publish(ctx, tx, db0(tx), EvConversationClosed, c.ID.String(), map[string]any{
		"conversation_id": c.ID, "contact_id": c.ContactID, "channel": c.Channel, "outcome": outcome, "order_id": c.OrderID, "sandbox": c.Sandbox})
}

// Reopen reopens a closed conversation.
func (s *service) Reopen(ctx context.Context, tenantID, convID uuid.UUID) (Conversation, error) {
	return s.mutate(ctx, tenantID, convID, "closer.conversation.reopened", func(tx pgx.Tx, c *Conversation) error {
		c.Status, c.ClosedAt, c.Outcome = StatusOpen, nil, nil
		return nil
	})
}

// SetStatus moves a conversation to open/pending (snooze-like "pending" = waiting for the customer).
func (s *service) SetStatus(ctx context.Context, tenantID, convID uuid.UUID, status string) (Conversation, error) {
	if status != StatusOpen && status != StatusPending {
		return Conversation{}, apperr.Invalid("invalid status", apperr.Field("status", "invalid", "use open or pending (close with /close)"))
	}
	return s.mutate(ctx, tenantID, convID, "closer.conversation.status_changed", func(tx pgx.Tx, c *Conversation) error {
		c.Status, c.ClosedAt = status, nil
		return nil
	})
}

// =================================================================================================
// Quick replies
// =================================================================================================

var shortcutRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// QuickReplyInput creates or edits a quick reply.
type QuickReplyInput struct {
	Shortcut *string  `json:"shortcut"`
	Title    *string  `json:"title"`
	Body     *string  `json:"body"`
	Language *string  `json:"language" ts:"'' | 'banglish' | 'bn' | 'en'"`
	Tags     []string `json:"tags"`
}

func (in QuickReplyInput) apply(q *QuickReply) error {
	if in.Shortcut != nil {
		q.Shortcut = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(*in.Shortcut), "/"))
	}
	if in.Title != nil {
		q.Title = strings.TrimSpace(*in.Title)
	}
	if in.Body != nil {
		q.Body = strings.TrimSpace(*in.Body)
	}
	if in.Language != nil {
		q.Language = *in.Language
	}
	if in.Tags != nil {
		q.Tags = in.Tags
	}
	var fes []apperr.FieldError
	if !shortcutRe.MatchString(q.Shortcut) {
		fes = append(fes, apperr.Field("shortcut", "invalid", "1–40 characters: a-z, 0-9, _ or -"))
	}
	if q.Title == "" || len([]rune(q.Title)) > 120 {
		fes = append(fes, apperr.Field("title", "invalid", "1–120 characters"))
	}
	if q.Body == "" || len([]rune(q.Body)) > 2000 {
		fes = append(fes, apperr.Field("body", "invalid", "1–2000 characters"))
	}
	switch q.Language {
	case "", "bn", "en", "banglish":
	default:
		fes = append(fes, apperr.Field("language", "invalid", "use bn, en, banglish or empty"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid quick reply", fes...)
	}
	if q.Tags == nil {
		q.Tags = []string{}
	}
	return nil
}

// ListQuickReplies returns quick replies (most used first).
func (s *service) ListQuickReplies(ctx context.Context, tenantID uuid.UUID, search string) ([]QuickReply, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]QuickReply, error) {
		return s.st.listQuickReplies(ctx, tx, strings.TrimSpace(search))
	})
}

// CreateQuickReply adds a quick reply (409 when the shortcut exists).
func (s *service) CreateQuickReply(ctx context.Context, tenantID uuid.UUID, in QuickReplyInput) (QuickReply, error) {
	q := QuickReply{ID: ids.New(), CreatedBy: actorName(ctx), CreatedAt: s.now()}
	if err := in.apply(&q); err != nil {
		return q, err
	}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		ok, err := s.st.insertQuickReply(ctx, tx, tenantID, q, true)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.Conflict("shortcut_taken", "a quick reply with this shortcut exists")
		}
		q.UpdatedAt = q.CreatedAt
		return s.audit(ctx, tx, "closer.quick_reply.created", "closer.quick_reply", q.ID.String(), nil, q)
	})
	return q, err
}

// UpdateQuickReply edits a quick reply.
func (s *service) UpdateQuickReply(ctx context.Context, tenantID, id uuid.UUID, in QuickReplyInput) (QuickReply, error) {
	var out QuickReply
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		q, err := s.st.getQuickReply(ctx, tx, id)
		if err != nil {
			return err
		}
		before := q
		if err := in.apply(&q); err != nil {
			return err
		}
		if err := s.st.updateQuickReply(ctx, tx, q); err != nil {
			if apperr.IsConflict(err) || strings.Contains(err.Error(), "duplicate key") {
				return apperr.Conflict("shortcut_taken", "a quick reply with this shortcut exists")
			}
			return err
		}
		if out, err = s.st.getQuickReply(ctx, tx, id); err != nil {
			return err
		}
		return s.audit(ctx, tx, "closer.quick_reply.updated", "closer.quick_reply", id.String(), before, out)
	})
	return out, err
}

// DeleteQuickReply removes a quick reply.
func (s *service) DeleteQuickReply(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		ok, err := s.st.deleteQuickReply(ctx, tx, id)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.NotFound("quick_reply", id)
		}
		return s.audit(ctx, tx, "closer.quick_reply.deleted", "closer.quick_reply", id.String(), nil, nil)
	})
}

// =================================================================================================
// Channel accounts
// =================================================================================================

// ConnectInput connects a Meta page / IG account / WhatsApp number.
type ConnectInput struct {
	Channel   string `json:"channel" ts:"! CloserChannel"`
	AccountID string `json:"account_id" ts:"!"`
	Name      string `json:"name"`
}

// ListAccounts returns connected channel accounts.
func (s *service) ListAccounts(ctx context.Context, tenantID uuid.UUID) ([]ChannelAccount, error) {
	out := []ChannelAccount{}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, err := s.st.listAccounts(ctx, tx)
		if a != nil {
			out = a
		}
		return err
	})
	return out, err
}

// ConnectAccount connects (or refreshes) a channel account: claims the webhook
// route and records sha256(the verify token in use) for the subscription handshake.
func (s *service) ConnectAccount(ctx context.Context, tenantID uuid.UUID, in ConnectInput) (ChannelAccount, error) {
	in.Channel, in.AccountID, in.Name = strings.TrimSpace(in.Channel), strings.TrimSpace(in.AccountID), strings.TrimSpace(in.Name)
	var fes []apperr.FieldError
	if !ValidChannel(in.Channel) {
		fes = append(fes, apperr.Field("channel", "invalid", "use messenger, instagram or whatsapp"))
	}
	if in.AccountID == "" || len(in.AccountID) > 128 || in.AccountID == sandboxAccount || in.AccountID == sandboxAPIAccount {
		fes = append(fes, apperr.Field("account_id", "invalid", "the page id, Instagram account id or WhatsApp phone number id"))
	}
	if len(in.Name) > 120 {
		fes = append(fes, apperr.Field("name", "too_long", "at most 120 characters"))
	}
	if len(fes) > 0 {
		return ChannelAccount{}, apperr.Invalid("invalid channel account", fes...)
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ChannelAccount{}, err
	}
	var out ChannelAccount
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.upsertAccount(ctx, tx, tenantID, ChannelAccount{ID: ids.New(), Channel: in.Channel, AccountID: in.AccountID,
			Name: in.Name, CreatedAt: s.now()}, tokenHash(cfg.MetaVerifyToken))
		if err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvAccountConnected, out.ID.String(), map[string]any{"channel_account_id": out.ID,
			"channel": out.Channel, "status": out.Status, "detail": ""}); err != nil {
			return err
		}
		return s.audit(ctx, tx, "closer.channel_account.connected", "closer.channel_account", out.ID.String(), nil, out)
	})
	return out, err
}

// DisconnectAccount stops routing webhooks for an account.
func (s *service) DisconnectAccount(ctx context.Context, tenantID, id uuid.UUID) (ChannelAccount, error) {
	var out ChannelAccount
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if out, err = s.st.setAccountStatus(ctx, tx, tenantID, id, AccountDisconnected, "disconnected by "+actorName(ctx)); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvAccountDisconnected, out.ID.String(), map[string]any{"channel_account_id": out.ID,
			"channel": out.Channel, "status": out.Status, "detail": "disconnected"}); err != nil {
			return err
		}
		return s.audit(ctx, tx, "closer.channel_account.disconnected", "closer.channel_account", out.ID.String(), nil, out)
	})
	return out, err
}

// flagAccountAttention marks an account needs_attention after an auth failure (token expired, permission removed).
func (s *service) flagAccountAttention(ctx context.Context, tenantID uuid.UUID, ch, account, detail string) {
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, ok, err := s.st.accountByRef(ctx, tx, ch, account)
		if err != nil || !ok || a.Status == AccountNeedsAttention {
			return err
		}
		if a, err = s.st.setAccountStatus(ctx, tx, tenantID, a.ID, AccountNeedsAttention, truncate(detail, 300)); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantID, EvAccountNeedsAttention, a.ID.String(), map[string]any{"channel_account_id": a.ID,
			"channel": a.Channel, "status": a.Status, "detail": a.Detail})
	})
	if err != nil {
		s.d.Log.Warn("closer: flag channel account", "channel", ch, "err", err)
	}
}

// =================================================================================================
// Agent switchboard (ops actions)
// =================================================================================================

// SetPaused pauses or resumes autopilot for the whole tenant.
func (s *service) SetPaused(ctx context.Context, tenantID uuid.UUID, paused bool, reason string) (map[string]any, error) {
	var open int
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		st, err := s.st.agentState(ctx, tx, true)
		if err != nil {
			return err
		}
		now := s.now()
		st.AutopilotPaused = paused
		if paused {
			st.PausedReason, st.PausedBy, st.PausedAt = reason, actorName(ctx), &now
		} else {
			st.PausedReason, st.PausedBy, st.PausedAt = "", "", nil
		}
		if err := s.st.saveAgentState(ctx, tx, tenantID, ids.New(), st); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM closer.conversations WHERE status <> 'closed' AND autopilot AND NOT sandbox`).Scan(&open)
	})
	return map[string]any{"autopilot_paused": paused, "open_autopilot_conversations": open}, err
}

// db0 returns the tenant of a tracked tenant transaction (for publishing from helpers that only see tx).
func db0(tx pgx.Tx) uuid.UUID { return currentTenant(tx) }
