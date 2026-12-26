package closer

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// TurnResult is the outcome of one agent turn (also the sandbox response).
type TurnResult struct {
	Conversation  Conversation         `json:"conversation"`
	Inbound       Message              `json:"inbound"`
	Replies       []Message            `json:"replies"`
	Understanding *brain.Understanding `json:"understanding,omitempty" ts:"Understanding"`
	Skipped       string               `json:"skipped,omitempty"`
	HandoffReason HandoffReason        `json:"handoff_reason,omitempty"`
	OrderID       *uuid.UUID           `json:"order_id,omitempty"`
	CheckoutURL   string               `json:"checkout_url,omitempty"`
}

var (
	errKilled    = errors.New("closer: module killed for this tenant (D-059); turn deferred")
	errBusy      = apperr.Conflict("turn_in_progress", "another agent turn is running for this conversation")
	errPreempted = errors.New("closer: conversation taken over while the agent was thinking")
)

// Quick-reply payloads the agent offers.
const (
	PayloadConfirmOrder  = "CONFIRM_ORDER"
	PayloadChangeOrder   = "CHANGE_ORDER"
	PayloadConfirmCancel = "CONFIRM_CANCEL"
	PayloadKeepOrder     = "KEEP_ORDER"
	closerCancelReason   = "customer cancelled in chat (owlKEEPER)"
	turnLease            = 90 * time.Second
)

// runAgentJob is the closer.agent_turn job handler.
func (s *service) runAgentJob(ctx context.Context, j jobs.Job) error {
	var p struct {
		ConversationID uuid.UUID `json:"conversation_id"`
		MessageID      uuid.UUID `json:"message_id"`
		Force          bool      `json:"force"`
	}
	if err := j.Decode(&p); err != nil || j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("closer: bad agent_turn payload: %v", err))
	}
	if s.killed(ctx, *j.TenantID) {
		return jobs.RetryAfter(errKilled, 5*time.Minute)
	}
	_, err := s.RunTurn(ctx, *j.TenantID, p.ConversationID, p.MessageID, p.Force)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errBusy):
		return jobs.RetryAfter(err, 2*time.Second)
	case apperr.IsNotFound(err), apperr.HasCode(err, CodePrivateReplyUsed), apperr.HasCode(err, CodePrivateReplyExpired),
		apperr.HasCode(err, "outside_messaging_window"):
		return jobs.Permanent(err) // Meta's messaging policy refuses it: a retry cannot succeed
	}
	return err
}

// turn carries one agent turn's working state.
type turn struct {
	s        *service
	tid      uuid.UUID
	cfg      Settings
	conv     Conversation
	in       Message
	state    AgentState
	text     string
	u        brain.Understanding
	lang     string
	now      time.Time
	captured bool
	// what THIS message supplied (capture): the provide_phone / provide_address replies acknowledge the detail
	// ("we've noted your number"), so they may only be used when it was actually taken.
	gotPhone, gotAddress bool

	// decided reply
	intent     string
	facts      map[string]any
	closerText string
	extra      string
	quick      []contracts.QuickReply
	stageTo    string
	handoff    *HandoffDecision
	orderID    *uuid.UUID
	checkout   string
	inFlags    []string
	outFlags   []string
	meter      convMeter // the customer conversation this turn is charged to and its hold (usage.go)
	events     []pendingEvent
	linkIssued string // cart key of a checkout link issued in this turn (Conversions API InitiateCheckout)
}

type pendingEvent struct {
	typ, subject string
	data         any
}

// RunTurn runs the agent for one inbound message. force re-answers a message
// that already has an AI reply (ops action closer.reprocess_message).
func (s *service) RunTurn(ctx context.Context, tenantID, convID, msgID uuid.UUID, force bool) (TurnResult, error) {
	start := time.Now()
	res := TurnResult{Replies: []Message{}}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return res, err
	}
	now := s.now()
	claimed := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		claimed, err = s.st.claimTurn(ctx, tx, convID, now, now.Add(turnLease))
		return err
	})
	if err != nil {
		return res, err
	}
	if !claimed {
		return res, errBusy
	}
	defer func() {
		if rerr := s.d.DB.InTenantTx(context.WithoutCancel(ctx), tenantID, func(tx pgx.Tx) error {
			return s.st.releaseTurn(context.WithoutCancel(ctx), tx, convID)
		}); rerr != nil {
			s.d.Log.Warn("closer: release turn lease", "conversation_id", convID, "err", rerr)
		}
	}()

	t := &turn{s: s, tid: tenantID, cfg: cfg, now: now, facts: map[string]any{}}
	var prior *Message
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if t.conv, err = s.st.getConversation(ctx, tx, convID, false); err != nil {
			return err
		}
		if t.in, err = s.st.getMessage(ctx, tx, msgID); err != nil {
			return err
		}
		if t.in.ConversationID != convID {
			return apperr.NotFound("message", msgID)
		}
		if t.state, err = s.st.agentState(ctx, tx, false); err != nil {
			return err
		}
		if force {
			return s.st.detachAIReply(ctx, tx, msgID)
		}
		if m, ok, err := s.st.aiReplyFor(ctx, tx, msgID); err != nil {
			return err
		} else if ok {
			prior = &m
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	res.Conversation, res.Inbound = t.conv, t.in
	if t.in.Direction != DirIn {
		res.Skipped = "not_inbound"
		return res, nil
	}
	if prior != nil {
		// a turn that stored its reply but stopped before charging it: charge it now (idempotent)
		t.settleStoredReply(ctx, *prior)
		res.Replies = append(res.Replies, *prior)
		res.Skipped = "already_answered"
		if prior.Status == MsgQueued || prior.Status == MsgFailed { // crashed between queue and send: resend
			m, err := s.transmit(ctx, tenantID, cfg, t.conv, *prior, outbound{Sender: SenderAI}, "")
			res.Replies[0] = m
			return res, err
		}
		return res, nil
	}
	if skip := t.gate(ctx); skip != "" {
		res.Skipped = skip
		err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			if err := s.st.addFlags(ctx, tx, t.in.ID, t.inFlags...); err != nil {
				return err
			}
			return s.st.saveContext(ctx, tx, t.conv.ID, t.conv.Context)
		})
		for _, f := range t.inFlags { // the response shows what was stored
			if !res.Inbound.HasFlag(f) {
				res.Inbound.Flags = append(res.Inbound.Flags, f)
			}
		}
		s.observe(start, "skipped:"+skip, t.u.Intent)
		return res, err
	}

	if t.meterConversation(ctx) { // action tokens (usage.go, ADR-0027): at zero in enforce mode the AI hands over
		t.decide(ctx)
	} else {
		t.tokensHandoff()
	}
	reply, err := t.send(ctx)
	// the conversation is charged once the reply is stored (sent, or queued to be resent) as the type the reply was (an
	// AI model's or templates'); a pre-empted turn stored none and its hold is freed
	t.settleConversation(ctx, reply.ID != uuid.Nil && !errors.Is(err, errPreempted))
	if errors.Is(err, errPreempted) {
		res.Skipped = "preempted"
		s.observe(start, "preempted", t.u.Intent)
		return res, nil
	}
	if reply.ID != uuid.Nil {
		res.Replies = append(res.Replies, reply)
	}
	if t.u.Intent != "" {
		u := t.u
		res.Understanding = &u
	}
	if t.handoff != nil {
		res.HandoffReason = t.handoff.Reason
	}
	res.OrderID, res.CheckoutURL = t.orderID, t.checkout
	if c, gerr := s.GetConversation(ctx, tenantID, convID); gerr == nil {
		res.Conversation = c
	}
	_ = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if m, gerr := s.st.getMessage(ctx, tx, msgID); gerr == nil {
			res.Inbound = m
		}
		return nil
	})
	s.trackBrain(ctx, t)
	outcome := "replied"
	switch {
	case err != nil:
		outcome = "send_failed"
	case t.handoff != nil:
		outcome = "handoff"
	}
	s.observe(start, outcome, t.u.Intent)
	return res, err
}

func (s *service) observe(start time.Time, outcome, intent string) {
	if intent == "" {
		intent = "none"
	}
	inc(s.m.turns, intent, outcome)
	if s.m.turnTime != nil {
		o := outcome
		if i := strings.IndexByte(o, ':'); i > 0 {
			o = o[:i]
		}
		s.m.turnTime.WithLabelValues(o).Observe(time.Since(start).Seconds())
	}
}

// gate decides whether the AI may answer at all ("" = yes).
func (t *turn) gate(ctx context.Context) string {
	c := t.conv
	switch {
	case c.Stage == StageHandoff || !c.Autopilot:
		t.inFlags = append(t.inFlags, FlagAutopilotOff)
		return "autopilot_off"
	case t.state.AutopilotPaused:
		t.inFlags = append(t.inFlags, FlagAutopilotOff)
		return "autopilot_paused"
	case !t.s.d.Flags.Enabled(ctx, t.tid, FlagAutopilot):
		t.inFlags = append(t.inFlags, FlagAutopilotOff)
		return "autopilot_flag_off"
	case t.in.Type == TypeComment && !t.cfg.CommentPrivateReply:
		return "comment_replies_off"
	}
	if !c.Sandbox && !recentInboundWithin(&t.conv.Context, t.now, t.cfg.MaxInboundPerMinute) {
		t.inFlags = append(t.inFlags, FlagRateLimited)
		return "rate_limited"
	}
	return ""
}

// =================================================================================================
// decide: media → understanding → capture → handoff checks → route
// =================================================================================================

func (t *turn) decide(ctx context.Context) {
	t.text = strings.TrimSpace(t.in.Body)
	t.lang = ReplyLanguage(t.conv.Language, t.conv.Language, t.cfg.ReplyLanguages, t.cfg.DefaultLanguage)
	if done := t.media(ctx); done {
		return
	}
	if t.text == "" {
		t.intent, t.closerText = "", imageAskCode(t.lang)
		return
	}
	t.understand(ctx)
	t.lang = ReplyLanguage(t.u.Language, t.conv.Language, t.cfg.ReplyLanguages, t.cfg.DefaultLanguage)
	t.capture(ctx)
	if t.in.Type == TypeComment {
		t.comment(ctx)
		return
	}
	if d := handoffCheck(&t.conv.Context, t.u, t.text, t.cfg); d.Handoff {
		t.doHandoff(d)
		return
	}
	t.route(ctx)
}

// media handles voice notes (speech-to-text), images without a matcher and locations.
func (t *turn) media(ctx context.Context) bool {
	c := &t.conv.Context
	switch t.in.Type {
	case TypeAudio:
		if text, ok := t.transcribe(ctx); ok {
			t.text = text
			t.in.Body = text
			t.inFlags = append(t.inFlags, FlagTranscribed)
			return false
		}
		t.inFlags = append(t.inFlags, FlagSTTUnavailable)
		t.closerText = voiceAskToType(t.lang)
		return true
	case TypeImage, TypeVideo, TypeSticker, TypeFile:
		if t.text != "" { // caption: answer the text, the image is context
			c.ImageStreak = 0
			return false
		}
		// No image matcher is available yet (ai.md §10 open question): ask for the code, then hand off.
		c.ImageStreak++
		t.inFlags = append(t.inFlags, FlagImageUnmatched)
		if c.ImageStreak >= 2 {
			t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "image_unmatched"})
			return true
		}
		t.closerText = imageAskCode(t.lang)
		return true
	case TypeLocation:
		if t.text != "" && (c.Awaiting == "address" || c.Address == nil) {
			c.Address = BuildAddress(t.text, "")
		}
	}
	return false
}

func (t *turn) transcribe(ctx context.Context) (string, bool) {
	if !t.s.d.Flags.Enabled(ctx, t.tid, FlagVoiceNotes) || len(t.in.Attachments) == 0 || t.s.d.Integr == nil {
		return "", false
	}
	tr, ok := t.s.d.Integr.Brain().(brain.Transcriber)
	if !ok {
		return "", false
	}
	prov, _, err := t.s.accountProvider(ctx, t.tid, t.cfg, t.conv.Channel, t.conv.AccountID, t.conv.Sandbox)
	if err != nil {
		return "", false
	}
	mf, ok := prov.(channel.MediaFetcher)
	if !ok {
		return "", false
	}
	a := t.in.Attachments[0]
	mctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	media, err := mf.FetchMedia(mctx, channel.Attachment{Type: a.Type, URL: a.URL, ID: a.ID, MimeType: a.MimeType})
	if err != nil {
		t.s.d.Log.Info("closer: voice note fetch failed", "err", err)
		return "", false
	}
	lang := brain.LangBengali
	if t.conv.Language == brain.LangEnglish {
		lang = brain.LangEnglish
	}
	out, err := tr.Transcribe(mctx, brain.TranscribeRequest{Audio: media.Data, ContentType: media.ContentType, Language: lang})
	if err != nil || strings.TrimSpace(out.Text) == "" {
		if err != nil && !errors.Is(err, brain.ErrSTTUnavailable) {
			t.s.d.Log.Info("closer: speech-to-text failed", "err", err)
		}
		return "", false
	}
	return strings.TrimSpace(out.Text), true
}

func (t *turn) understand(ctx context.Context) {
	c := t.conv.Context
	bctx := map[string]any{"previous_intent": c.LastIntent, "awaiting": c.Awaiting, "stage": t.conv.Stage,
		"language": t.conv.Language, "cart_items": len(c.Cart)}
	hint := t.conv.Language
	if t.s.d.Integr == nil {
		t.u, _ = brain.NewHeuristic().Understand(ctx, brain.UnderstandRequest{Text: t.text, LocaleHint: hint, Context: bctx})
	} else {
		var err error
		t.u, err = t.s.d.Integr.Brain().Understand(ctx, brain.UnderstandRequest{Text: t.text, LocaleHint: hint, Context: bctx})
		if err != nil {
			t.u, _ = brain.NewHeuristic().Understand(ctx, brain.UnderstandRequest{Text: t.text, LocaleHint: hint, Context: bctx})
		}
	}
	if t.u.Provider == brain.ProviderHeuristic {
		t.inFlags = append(t.inFlags, FlagBrainFallback)
		inc(t.s.m.brainFalls, "understand")
	}
	// quick-reply payloads are unambiguous
	payload, _ := t.in.Payload["payload"].(string)
	switch payload {
	case PayloadConfirmOrder, PayloadConfirmCancel:
		t.u.Intent, t.u.Confidence = brain.IntentConfirmOrder, 0.99
	case PayloadChangeOrder:
		t.u.Intent, t.u.Confidence = brain.IntentCancelOrder, 0.99
	case PayloadKeepOrder:
		t.u.Intent, t.u.Confidence = brain.IntentSmalltalk, 0.99
	}
	lang := t.u.Language
	if lang == brain.LangMixed {
		lang = brain.LangBengali
	}
	if lang != "" {
		t.conv.Language = lang
	}
	t.in.Intent, t.in.Language = &t.u.Intent, &t.u.Language
	conf := t.u.Confidence
	t.in.Confidence = &conf
	t.in.Entities = map[string]any{"product_codes": t.u.Entities.ProductCodes, "phone": t.u.Entities.Phone,
		"address": t.u.Entities.Address, "district": t.u.Entities.District, "size": t.u.Entities.Size, "color": t.u.Entities.Color,
		"quantity": t.u.Entities.Quantity, "sentiment": t.u.Sentiment.Label, "provider": t.u.Provider}
}

var strongIntents = map[string]bool{brain.IntentCancelOrder: true, brain.IntentOrderStatus: true, brain.IntentComplaint: true,
	brain.IntentHumanHandoff: true}

// capture merges entities (phone, address, name, size, colour, quantity) into the conversation memory.
func (t *turn) capture(ctx context.Context) {
	c := &t.conv.Context
	e := t.u.Entities
	if e.Phone != "" {
		if p, err := contracts.NormalizePhone(e.Phone); err == nil {
			c.Phone, t.captured, t.gotPhone = p, true, true
		}
	}
	if e.Address != "" && (c.Awaiting == "address" || t.u.Intent == brain.IntentProvideAddress || c.Awaiting == "") {
		addr := strings.TrimSpace(e.Address)
		if c.Phone != "" {
			addr = strings.TrimSpace(strings.ReplaceAll(addr, contracts.LocalPhone(c.Phone), ""))
		}
		if addr != "" {
			c.Address = BuildAddress(addr, e.District)
			t.captured, t.gotAddress = true, true
		}
	}
	if e.District != "" && c.Address != nil && c.Address.District == "" {
		c.Address.District, t.captured = e.District, true
	}
	if e.District != "" && c.Address == nil && c.Awaiting == "address" {
		c.Address = BuildAddress("", e.District)
	}
	if c.Awaiting == "name" && !strongIntents[t.u.Intent] {
		if n := CaptureName(t.text); n != "" {
			c.Name, t.captured = n, true
		}
	}
	if len(c.Cart) > 0 && (e.Size != "" || e.Color != "" || e.Quantity != nil) {
		l := &c.Cart[t.focusLine()]
		if e.Size != "" && len(l.Sizes) > 0 {
			l.Size, t.captured = canonicalOption(l.Sizes, e.Size), true
		}
		if e.Color != "" && len(l.Colors) > 0 {
			l.Color, t.captured = canonicalOption(l.Colors, e.Color), true
		}
		if e.Quantity != nil && *e.Quantity > 0 && *e.Quantity <= 50 {
			l.Qty, l.QtyGiven, t.captured = *e.Quantity, true, true
		}
	}
}

// focusLine is the cart line the customer is talking about: the first one still missing an option, else the last.
func (t *turn) focusLine() int {
	c := t.conv.Context
	for i, l := range c.Cart {
		if l.NeedsSize() || l.NeedsColor() {
			return i
		}
	}
	return len(c.Cart) - 1
}

// canonicalOption returns the option spelled as in the catalog (case-insensitive match), else v itself.
func canonicalOption(options []string, v string) string {
	for _, o := range options {
		if strings.EqualFold(o, v) {
			return o
		}
	}
	return v
}

// route picks the action for the understood intent.
func (t *turn) route(ctx context.Context) {
	c := &t.conv.Context
	intent := t.u.Intent
	// the customer answered the question we asked
	if c.Awaiting != "" && c.Awaiting != "confirmation" && c.Awaiting != "cancel_confirmation" && t.captured && !strongIntents[intent] &&
		intent != brain.IntentGreeting {
		t.orderFlow(ctx, intent)
		return
	}
	switch intent {
	case brain.IntentGreeting, brain.IntentSmalltalk:
		if c.Awaiting == "cancel_confirmation" {
			c.Awaiting, c.PendingCancelOrder = "", nil
			t.closerText = cancelKept(t.lang)
			return
		}
		t.greet(ctx, intent)
	case brain.IntentProductInquiry, brain.IntentPriceInquiry, brain.IntentAvailability:
		t.quote(ctx, intent)
	case brain.IntentOrderIntent, brain.IntentProvidePhone, brain.IntentProvideAddress:
		t.orderFlow(ctx, intent)
	case brain.IntentConfirmOrder:
		t.confirm(ctx)
	case brain.IntentCancelOrder:
		t.cancel(ctx)
	case brain.IntentOrderStatus:
		t.status(ctx)
	default:
		if len(c.Cart) > 0 && c.Awaiting != "" {
			t.orderFlow(ctx, brain.IntentOrderIntent)
			return
		}
		t.intent = brain.IntentUnknown
	}
}

func (t *turn) doHandoff(d HandoffDecision) {
	t.handoff = &d
	t.stageTo = StageHandoff
	switch d.Reason {
	case HandoffComplaint:
		t.intent = brain.IntentComplaint
	default:
		t.intent = brain.IntentHumanHandoff
	}
	if hours := t.cfg.BusinessHours.Describe(); hours != "" {
		t.facts["support_hours"] = hours
	}
	if !t.cfg.BusinessHours.IsOpen(t.now) {
		t.outFlags = append(t.outFlags, FlagOutsideHours)
	}
}

// =================================================================================================
// greeting, quotes and products
// =================================================================================================

func (t *turn) greet(ctx context.Context, intent string) {
	t.intent = intent
	if intent == brain.IntentGreeting && t.cfg.PicksCount > 0 && t.conv.Context.AITurns == 0 && len(t.conv.Context.Cart) == 0 {
		if picks := t.s.picks(ctx, t.tid, t.cfg.PicksCount, t.now, t.lang); len(picks) > 0 {
			t.extra = picksLine(t.lang, picks)
		}
	}
}

// picks returns top / seasonal products, priced by Catalog.QuotePrice (event > season > base).
func (s *service) picks(ctx context.Context, tenantID uuid.UUID, n int, now time.Time, lang string) []Pick {
	cat, err := s.catalog()
	if err != nil {
		return nil
	}
	ps, err := cat.SearchProducts(ctx, tenantID, "", 40)
	if err != nil {
		return nil
	}
	type cand struct {
		p    Pick
		rank int
	}
	var cands []cand
	seen := map[uuid.UUID]bool{}
	for _, p := range ps {
		id, name, code := p.ID, p.Name, p.Code
		if p.ParentID != nil { // browse lists variants: show the template once
			if seen[*p.ParentID] {
				continue
			}
			if tpl, err := cat.GetProduct(ctx, tenantID, *p.ParentID); err == nil {
				id, name, code = tpl.ID, tpl.Name, tpl.Code
				if lang == brain.LangBengali && tpl.NameBN != "" {
					name = tpl.NameBN
				}
			}
		} else if lang == brain.LangBengali && p.NameBN != "" {
			name = p.NameBN
		}
		if seen[id] || (p.Type == contracts.ProductService) {
			continue
		}
		seen[id] = true
		q, err := cat.QuotePrice(ctx, tenantID, id, now)
		if err != nil || !q.Available || q.PreOrder || q.Price.Minor <= 0 {
			continue
		}
		r := 2
		switch {
		case strings.HasPrefix(q.Rule, contracts.RuleEventPfx):
			r = 0
		case q.Rule == contracts.RuleSeason:
			r = 1
		}
		cands = append(cands, cand{Pick{Name: name, Code: code, PriceMinor: q.Price.Minor, Currency: q.Price.Currency, Label: q.EventName}, r})
		if len(cands) >= 3*n {
			break
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].rank < cands[j].rank })
	var out []Pick
	for i := 0; i < len(cands) && i < n; i++ {
		out = append(out, cands[i].p)
	}
	return out
}

var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`dam daam koto price prices cost rate ache ase ki er ta ti eta eita ei oi apnar amar ami apni
		nibo nebo chai lagbe order korbo korte kinbo available stock size color colour please plz pls vai bhai bhaiya apu din den hobe
		kemon the is a an do you have this that what how much and or for with any can i want need show me send pic picture details
		price? koi kothay ar o to na hi hello salam assalamu alaikum ji ok okay taka tk bdt
		দাম কত আছে অর্ডার করব চাই লাগবে এটা এটার এই কি আমার আপনার দেন দিন প্লিজ সাইজ কালার টাকা`) {
		stopWords[w] = true
	}
}

// searchQuery strips chatter, codes and numbers from a message to search the catalog by name.
func searchQuery(text string, codes []string) string {
	codeSet := map[string]bool{}
	for _, c := range codes {
		codeSet[strings.ToLower(c)] = true
	}
	var keep []string
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 0x0980 && r <= 0x09FF || r == '-')
	}) {
		w = strings.Trim(w, "-")
		if len([]rune(w)) < 3 || stopWords[w] || codeSet[w] {
			continue
		}
		keep = append(keep, w)
	}
	if len(keep) > 4 {
		keep = keep[:4]
	}
	return strings.Join(keep, " ")
}

var refersBackRe = regexp.MustCompile(`(?i)\b(eta|eita|oita|this|that|it|same)\b|এটা|এটার|ওটা|এইটা`)

// resolveProducts finds the products a message is about: product codes, else
// the product under discussion ("eta koto?"), else a catalog name search.
// Variants are reported through their template (with the variant remembered).
func (t *turn) resolveProducts(ctx context.Context, allowSearch bool) ([]resolved, error) {
	cat, err := t.s.catalog()
	if err != nil {
		return nil, err
	}
	var out []resolved
	seen := map[uuid.UUID]bool{}
	add := func(p contracts.Product) {
		r := resolved{product: p}
		if p.ParentID != nil {
			if tpl, err := cat.GetProduct(ctx, t.tid, *p.ParentID); err == nil {
				v := p
				r.product, r.variant = tpl, &v
			}
		}
		if seen[r.product.ID] || len(out) >= 3 {
			return
		}
		seen[r.product.ID] = true
		out = append(out, r)
	}
	for _, code := range t.u.Entities.ProductCodes {
		p, err := cat.GetProductByCode(ctx, t.tid, code)
		if err == nil {
			add(p)
		} else if !apperr.IsNotFound(err) {
			return nil, err
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	q := searchQuery(t.text, t.u.Entities.ProductCodes)
	if focus := t.conv.Context.FocusProductID; focus != nil && (q == "" || refersBackRe.MatchString(t.text)) {
		if p, err := cat.GetProduct(ctx, t.tid, *focus); err == nil {
			add(p)
			return out, nil
		}
	}
	if !allowSearch || q == "" {
		return out, nil
	}
	ps, err := cat.SearchProducts(ctx, t.tid, q, 5)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		add(p)
	}
	return out, nil
}

type resolved struct {
	product contracts.Product
	variant *contracts.Product
}

// productView is a priced, stock-checked product for facts.
type productView struct {
	product  contracts.Product
	variants []contracts.Product
	sizes    []string
	colors   []string
	quote    contracts.Quote
	inStock  *bool
	chosen   *contracts.Product // variant matching the requested size/colour
}

// view prices a product (QuotePrice is the only price source) and checks stock (Inventory.Available).
func (t *turn) view(ctx context.Context, r resolved, size, color string) (productView, error) {
	cat, err := t.s.catalog()
	if err != nil {
		return productView{}, err
	}
	v := productView{product: r.product}
	if r.product.VariantCount > 0 {
		if v.variants, err = cat.ListVariants(ctx, t.tid, r.product.ID); err != nil {
			return v, err
		}
		v.sizes, v.colors = variantOptions(v.variants)
	}
	if r.variant != nil {
		size = firstNonEmpty(size, r.variant.Attributes["size"])
		color = firstNonEmpty(color, r.variant.Attributes["color"])
	}
	priceID := r.product.ID
	if size != "" || color != "" {
		if m := matchVariant(v.variants, size, color); len(m) == 1 {
			v.chosen = &m[0]
			priceID = m[0].ID
		} else if len(m) > 1 {
			priceID = m[0].ID
		}
	}
	if v.quote, err = cat.QuotePrice(ctx, t.tid, priceID, t.now); err != nil {
		if priceID == r.product.ID {
			return v, err
		}
		if v.quote, err = cat.QuotePrice(ctx, t.tid, r.product.ID, t.now); err != nil {
			return v, err
		}
	}
	if inv, ok := t.s.inventory(); ok && r.product.Type != contracts.ProductService && r.product.Type != contracts.ProductConsumable {
		check := []contracts.Product{r.product}
		switch {
		case v.chosen != nil:
			check = []contracts.Product{*v.chosen}
		case len(v.variants) > 0:
			check = matchVariant(v.variants, size, color)
		}
		any := false
		var stocked []contracts.Product
		for _, p := range check {
			q, err := inv.Available(ctx, t.tid, p.ID, nil)
			if err == nil && q.Raw() > 0 {
				any = true
				stocked = append(stocked, p)
			}
		}
		in := any && v.quote.Available
		v.inStock = &in
		if len(v.variants) > 0 && len(stocked) > 0 && v.chosen == nil {
			v.sizes, v.colors = variantOptions(stocked) // offer what is actually in stock
		}
	} else {
		in := v.quote.Available
		v.inStock = &in
	}
	return v, nil
}

func (t *turn) displayName(p contracts.Product) string {
	if t.lang == brain.LangBengali && p.NameBN != "" {
		return p.NameBN
	}
	return p.Name
}

func productCode(p contracts.Product) string {
	if p.Code != "" {
		return p.Code
	}
	if len(p.Codes) > 0 {
		return p.Codes[0]
	}
	return p.SKU
}

// productFacts writes the focus product in owletly-brain's flat facts schema.
func (t *turn) productFacts(v productView) {
	f := t.facts
	f["product_name"] = t.displayName(v.product)
	f["product_code"] = productCode(v.product)
	f["price_minor"] = v.quote.Price.Minor
	f["currency"] = v.quote.Price.Currency
	if v.quote.ListPrice.Minor > v.quote.Price.Minor {
		f["list_price_minor"] = v.quote.ListPrice.Minor
	}
	if v.quote.EventName != "" {
		f["event_name"] = v.quote.EventName
	}
	if v.quote.PreOrder {
		f["pre_order"] = true
	}
	if v.inStock != nil {
		f["in_stock"] = *v.inStock
	}
	if len(v.sizes) > 0 {
		f["sizes"] = toAny(v.sizes)
	}
	if len(v.colors) > 0 {
		f["colors"] = toAny(v.colors)
	}
	if v.product.Description != "" {
		f["description"] = truncate(v.product.Description, 280)
	}
	if t.cfg.DeliveryETA != "" {
		f["delivery_eta"] = t.cfg.DeliveryETA
	}
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func (t *turn) quote(ctx context.Context, intent string) {
	t.intent = intent
	rs, err := t.resolveProducts(ctx, true)
	if err != nil {
		t.s.d.Log.Warn("closer: product lookup failed", "err", err)
		return
	}
	if len(rs) == 0 {
		return // brain asks for a code / screenshot (no product facts)
	}
	c := &t.conv.Context
	var productIDs []any
	var others []map[string]any
	var focus *contracts.Quote
	c.Candidates = nil
	for _, r := range rs {
		v, err := t.view(ctx, r, t.u.Entities.Size, t.u.Entities.Color)
		if err != nil {
			continue
		}
		cand := Candidate{ProductID: r.product.ID, SKU: r.product.SKU, Code: productCode(r.product), Name: r.product.Name,
			PriceMinor: v.quote.Price.Minor, Currency: v.quote.Price.Currency}
		c.Candidates = append(c.Candidates, cand)
		productIDs = append(productIDs, r.product.ID)
		if focus == nil {
			t.productFacts(v)
			id := r.product.ID
			c.FocusProductID = &id
			fq := v.quote
			focus = &fq
			continue
		}
		others = append(others, map[string]any{"name": t.displayName(r.product), "code": productCode(r.product),
			"price_minor": v.quote.Price.Minor})
	}
	if focus != nil {
		t.events = append(t.events, pendingEvent{EvQuoteSent, t.conv.ID.String(), map[string]any{
			"conversation_id": t.conv.ID, "product_ids": productIDs, "quoted_minor": focus.Price.Minor,
			"currency": focus.Price.Currency, "rule": focus.Rule, "sandbox": t.conv.Sandbox}})
	}
	if len(others) > 0 {
		t.facts["products"] = others
	}
	if len(c.Candidates) > maxCandidates {
		c.Candidates = c.Candidates[:maxCandidates]
	}
	if len(c.Candidates) > 0 && t.conv.Stage != StageCheckoutSent && t.conv.Stage != StageAwaitingConfirmation {
		t.stageTo = StageQuoting
	}
}

// =================================================================================================
// ordering
// =================================================================================================

// addToCart adds (or updates) a cart line for a resolved product.
func (t *turn) addToCart(ctx context.Context, r resolved) {
	c := &t.conv.Context
	for i := range c.Cart {
		if c.Cart[i].ProductID == r.product.ID {
			return
		}
	}
	if len(c.Cart) >= maxCartLines {
		return
	}
	v, err := t.view(ctx, r, "", "")
	if err != nil {
		return
	}
	l := CartLine{ProductID: r.product.ID, SKU: r.product.SKU, Code: productCode(r.product), Name: r.product.Name, Qty: 1,
		Sizes: v.sizes, Colors: v.colors, UnitPriceMinor: v.quote.Price.Minor, Currency: v.quote.Price.Currency, Rule: v.quote.Rule}
	if len(v.variants) > 0 {
		sizes, colors := variantOptions(v.variants)
		l.Sizes, l.Colors = sizes, colors
		if len(colors) == 1 {
			l.Color = colors[0]
		}
		if len(sizes) == 1 {
			l.Size = sizes[0]
		}
	}
	if r.variant != nil {
		vid := r.variant.ID
		l.VariantID = &vid
		l.Size, l.Color = r.variant.Attributes["size"], r.variant.Attributes["color"]
		l.SKU = r.variant.SKU
	}
	c.Cart = append(c.Cart, l)
	id := r.product.ID
	c.FocusProductID = &id
}

// resolveVariants pins each line to a sellable variant once its options are known.
// It returns the name of a line whose chosen option does not exist (asked again).
func (t *turn) resolveVariants(ctx context.Context) string {
	cat, err := t.s.catalog()
	if err != nil {
		return ""
	}
	bad := ""
	for i := range t.conv.Context.Cart {
		l := &t.conv.Context.Cart[i]
		if len(l.Sizes) == 0 && len(l.Colors) == 0 {
			continue
		}
		if l.NeedsSize() || l.NeedsColor() {
			continue
		}
		vs, err := cat.ListVariants(ctx, t.tid, l.ProductID)
		if err != nil {
			continue
		}
		m := matchVariant(vs, l.Size, ifs(len(l.Colors) > 0, l.Color, ""))
		if len(m) == 1 {
			vid := m[0].ID
			l.VariantID, l.SKU = &vid, m[0].SKU
			if q, err := cat.QuotePrice(ctx, t.tid, vid, t.now); err == nil {
				l.UnitPriceMinor, l.Currency, l.Rule = q.Price.Minor, q.Price.Currency, q.Rule
			}
			continue
		}
		bad = l.Name
		if len(m) == 0 { // e.g. XL does not exist in maroon: ask again
			if !containsFold(l.Sizes, l.Size) {
				l.Size = ""
			} else {
				l.Color = ""
			}
			l.VariantID = nil
		}
	}
	return bad
}

func containsFold(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}

func (t *turn) needContact() bool { return t.cfg.InChatOrder || t.cfg.CollectDetailsBeforeLink }

// prefillContact copies the customer's known name / phone / address from crm (returning customers do not retype).
func (t *turn) prefillContact(ctx context.Context) {
	c := &t.conv.Context
	if c.Name == "" && t.conv.CustomerName != "" && !t.conv.Sandbox {
		c.Name = t.conv.CustomerName
	}
	if t.conv.ContactID == nil || (c.Phone != "" && c.Address != nil && c.Name != "") {
		return
	}
	cp, ok := t.s.contacts()
	if !ok {
		return
	}
	ct, err := cp.GetContact(ctx, t.tid, *t.conv.ContactID)
	if err != nil {
		return
	}
	if c.Name == "" && ct.Name != "" && ct.Name != "Erased contact" {
		c.Name = ct.Name
	}
	if c.Phone == "" && ct.Phone != "" {
		c.Phone = ct.Phone
	}
	if c.Address == nil && ct.DefaultAddress != nil && !ct.DefaultAddress.IsZero() {
		a := *ct.DefaultAddress
		c.Address = &a
	}
}

func (t *turn) itemsFacts() []any {
	var items []any
	for _, l := range t.conv.Context.Cart {
		it := map[string]any{"name": l.Name, "quantity": l.Qty}
		if l.Size != "" {
			it["size"] = l.Size
		}
		if l.Color != "" {
			it["color"] = l.Color
		}
		items = append(items, it)
	}
	return items
}

func (t *turn) contactFacts() {
	c := t.conv.Context
	if c.Name != "" {
		t.facts["customer_name"] = c.Name
	}
	if c.Phone != "" {
		t.facts["phone"] = contracts.LocalPhone(c.Phone)
	}
	if c.Address != nil && c.Address.Line1 != "" {
		t.facts["address"] = c.Address.String()
	}
}

func (t *turn) orderFlow(ctx context.Context, intent string) {
	c := &t.conv.Context
	if len(t.u.Entities.ProductCodes) > 0 || len(c.Cart) == 0 {
		rs, err := t.resolveProducts(ctx, len(c.Cart) == 0)
		if err != nil {
			t.s.d.Log.Warn("closer: product lookup failed", "err", err)
		}
		for _, r := range rs {
			t.addToCart(ctx, r)
		}
		if len(rs) > 0 {
			t.capture(ctx) // apply size / colour / quantity from the same message to the new line
		}
	}
	if len(c.Cart) == 0 {
		t.intent = brain.IntentProductInquiry // asks for a code or screenshot
		return
	}
	badOption := t.resolveVariants(ctx)
	if t.needContact() {
		t.prefillContact(ctx)
	}
	missing := MissingFields(*c, t.cfg.AskQuantity, t.needContact())
	t.contactFacts()
	t.facts["order"] = map[string]any{"items": t.itemsFacts()}
	if len(missing) > 0 {
		c.Awaiting = missing[0]
		t.stageTo = StageCollecting
		t.intent = brain.IntentOrderIntent
		// Acknowledge a phone / address only when this message really supplied one: a number that is not a
		// valid BD mobile (e.g. 10 digits) used to be answered "thanks, we've noted your number — now your
		// address" while the agent kept waiting for the phone (E2E suite). Otherwise ask for what is missing.
		if (intent == brain.IntentProvidePhone && t.gotPhone) || (intent == brain.IntentProvideAddress && t.gotAddress) {
			t.intent = intent
		}
		t.facts["missing"] = toAny(missing)
		if missing[0] == "size" || missing[0] == "color" || badOption != "" {
			l := c.Cart[t.focusLine()]
			if len(l.Sizes) > 0 {
				t.facts["sizes"] = toAny(l.Sizes)
			}
			if len(l.Colors) > 0 {
				t.facts["colors"] = toAny(l.Colors)
			}
			t.facts["product_name"], t.facts["product_code"] = l.Name, l.Code
		}
		return
	}
	t.facts["missing"] = []any{}
	t.upsertContact(ctx)
	if t.cfg.InChatOrder {
		t.summarize(ctx)
		return
	}
	t.sendLink(ctx)
}

// upsertContact saves the collected phone / name / address in crm (prefills checkout, links the identity).
// Sandbox ("Try the agent") conversations never do: a test phone would create or update the real customer
// who owns that number (crm upserts by phone); the details stay in the conversation context.
func (t *turn) upsertContact(ctx context.Context) {
	c := t.conv.Context
	cp, ok := t.s.contacts()
	if !ok || c.Phone == "" || t.conv.Sandbox {
		return
	}
	ct, err := cp.UpsertByPhone(ctx, t.tid, contracts.UpsertContactInput{Phone: c.Phone, Name: c.Name, Address: c.Address,
		Source: contracts.Channel(t.conv.Channel)})
	if err != nil {
		t.s.d.Log.Info("closer: contact upsert by phone failed", "err", err)
		return
	}
	if t.conv.ContactID == nil {
		id := ct.ID
		t.conv.ContactID = &id
	}
}

func (t *turn) orderInput(idem string) contracts.CreateOrderInput {
	c := t.conv.Context
	in := contracts.CreateOrderInput{IdempotencyKey: idem, Channel: contracts.Channel(t.conv.Channel), ContactID: t.conv.ContactID,
		Customer: contracts.Customer{Name: c.Name, Phone: c.Phone}, PaymentMethod: "cod", Submit: true,
		Source: contracts.OrderSource{ConversationID: t.conv.ID.String(), AdID: refString(t.conv.AdReferral, "ad_id"),
			PostID: refString(t.conv.AdReferral, "post_id")}}
	if c.Address != nil {
		in.ShippingAddress = *c.Address
	}
	for _, l := range c.Cart {
		in.Lines = append(in.Lines, contracts.OrderLineInput{ProductID: l.SellableID(), Qty: qty.Int(int64(max(l.Qty, 1)))})
	}
	return in
}

func (t *turn) orderOptions() contracts.CreateOrderOptions {
	return contracts.CreateOrderOptions{CampaignID: refString(t.conv.AdReferral, "campaign_id")}
}

// summarize prices the cart exactly as the order would be (Orders.QuoteOrder) and asks for confirmation.
func (t *turn) summarize(ctx context.Context) {
	c := &t.conv.Context
	t.intent = brain.IntentOrderIntent
	order := map[string]any{"items": t.itemsFacts(), "payment_method": "cod"}
	if o, err := t.s.orders(); err == nil {
		snap, err := o.QuoteOrder(ctx, t.tid, t.orderInput(""), t.orderOptions())
		switch {
		case err == nil:
			order["total_minor"] = snap.Totals.Total.Minor
			order["delivery_charge_minor"] = snap.Totals.Delivery.Minor
			order["currency"] = snap.Currency
		case apperr.HasCode(err, "product_unavailable") || apperr.HasCode(err, "insufficient_stock"):
			t.intent, t.closerText = "", outOfStockNow(t.lang, c.Cart[len(c.Cart)-1].Name)
			t.stageTo = StageQuoting
			return
		default:
			t.s.d.Log.Info("closer: quote order failed", "err", err)
		}
	}
	t.facts["order"] = order
	c.Awaiting = "confirmation"
	t.stageTo = StageAwaitingConfirmation
	t.quick = []contracts.QuickReply{{Title: phrase(t.lang, "কনফার্ম ✓", "Confirm ✓", "Confirm ✓"), Payload: PayloadConfirmOrder},
		{Title: phrase(t.lang, "পরিবর্তন", "Change", "Change"), Payload: PayloadChangeOrder}}
}

func cartKey(cart []CartLine) string {
	var b strings.Builder
	for _, l := range cart {
		fmt.Fprintf(&b, "%s:%d;", l.SellableID(), l.Qty)
	}
	return b.String()
}

// sendLink issues (or reuses) a prefilled checkout link for the cart.
func (t *turn) sendLink(ctx context.Context) {
	c := &t.conv.Context
	t.intent = brain.IntentOrderIntent
	key := cartKey(c.Cart)
	if c.CheckoutURL == "" || c.CheckoutSentAt == nil || c.CheckoutCartKey != key {
		l, err := t.s.links()
		if err != nil {
			t.s.d.Log.Warn("closer: links unavailable", "err", err)
			t.facts["missing"] = []any{}
			return
		}
		var cart []contracts.CartLine
		for _, line := range c.Cart {
			variant := strings.Trim(strings.Join([]string{line.Size, line.Color}, " / "), " /")
			cart = append(cart, contracts.CartLine{ProductID: line.SellableID(), Qty: qty.Int(int64(max(line.Qty, 1))), Variant: variant})
		}
		in := contracts.LinkInput{Purpose: contracts.LinkCheckout, ContactID: t.conv.ContactID, Channel: contracts.Channel(t.conv.Channel),
			ConversationID: t.conv.ID.String(), Cart: cart, Sandbox: t.conv.Sandbox}
		if t.cfg.CheckoutLinkTTLHours > 0 {
			in.TTL = time.Duration(t.cfg.CheckoutLinkTTLHours) * time.Hour
		}
		url, _, err := l.IssueOrderLink(ctx, t.tid, in)
		if err != nil {
			t.s.d.Log.Warn("closer: issue checkout link failed", "err", err)
			t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "checkout_link_failed"})
			t.intent, t.closerText = "", orderFailedRetry(t.lang)
			return
		}
		now := t.now
		c.CheckoutURL, c.CheckoutSentAt, c.CheckoutCartKey = url, &now, key
		inc(t.s.m.orders, "checkout_link")
		t.linkIssued = key
	}
	t.checkout = c.CheckoutURL
	t.facts["checkout_url"] = c.CheckoutURL
	t.facts["order"] = t.linkOrderFacts(ctx)
	c.Awaiting = ""
	t.stageTo = StageCheckoutSent
}

// linkOrderFacts are the cart facts of a checkout-link turn, priced exactly as the order would be
// (Orders.QuoteOrder) so the reply states the total next to the link; without a quote, the items only.
func (t *turn) linkOrderFacts(ctx context.Context) map[string]any {
	order := map[string]any{"items": t.itemsFacts()}
	if o, err := t.s.orders(); err == nil && len(t.conv.Context.Cart) > 0 {
		if snap, err := o.QuoteOrder(ctx, t.tid, t.orderInput(""), t.orderOptions()); err == nil {
			order["total_minor"] = snap.Totals.Total.Minor
			order["delivery_charge_minor"] = snap.Totals.Delivery.Minor
			order["currency"] = snap.Currency
		} else {
			t.s.d.Log.Info("closer: quote for the link turn failed", "err", err)
		}
	}
	return order
}

// confirm handles a "yes": place the in-chat order, confirm a cancellation, or resend the link.
func (t *turn) confirm(ctx context.Context) {
	c := &t.conv.Context
	switch {
	case c.Awaiting == "cancel_confirmation" && c.PendingCancelOrder != nil:
		t.doCancel(ctx, *c.PendingCancelOrder)
	case c.Awaiting == "confirmation" && t.cfg.InChatOrder && len(c.Cart) > 0:
		t.placeOrder(ctx)
	case t.conv.Stage == StageCheckoutSent && c.CheckoutURL != "":
		t.intent = brain.IntentOrderIntent
		t.facts["checkout_url"], t.facts["missing"] = c.CheckoutURL, []any{}
		t.facts["order"] = t.linkOrderFacts(ctx)
		t.checkout = c.CheckoutURL
	case t.conv.Stage == StageOrdered && c.OrderID != nil:
		t.orderFacts(ctx, *c.OrderID)
		t.intent = brain.IntentConfirmOrder
	case len(c.Cart) > 0:
		t.orderFlow(ctx, brain.IntentOrderIntent)
	default:
		t.intent = brain.IntentSmalltalk
	}
}

func (t *turn) placeOrder(ctx context.Context) {
	c := &t.conv.Context
	o, err := t.s.orders()
	if err != nil {
		t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "orders_unavailable"})
		t.intent, t.closerText = "", orderFailedRetry(t.lang)
		return
	}
	snap, err := o.CreateOrderWith(ctx, t.tid, t.orderInput("closer:"+t.in.ID.String()), t.orderOptions())
	switch {
	case err == nil:
	case apperr.HasCode(err, "price_changed"):
		t.summarize(ctx) // re-quote; asks to confirm the new total
		if t.intent != "" {
			t.closerText = priceChanged(t.lang)
		}
		return
	case apperr.HasCode(err, "insufficient_stock") || apperr.HasCode(err, "product_unavailable"):
		t.intent, t.closerText = "", outOfStockNow(t.lang, c.Cart[len(c.Cart)-1].Name)
		c.Awaiting = ""
		t.stageTo = StageQuoting
		return
	default:
		t.s.d.Log.Warn("closer: create order failed", "conversation_id", t.conv.ID, "err", err)
		t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "order_failed"})
		t.intent, t.closerText = "", orderFailedRetry(t.lang)
		return
	}
	inc(t.s.m.orders, "in_chat")
	id := snap.ID
	t.orderID = &id
	c.OrderID, c.OrderNumber, c.Cart, c.Awaiting, c.CheckoutURL, c.CheckoutSentAt = &id, snap.Number, nil, "", "", nil
	t.stageTo = StageOrdered
	t.intent = brain.IntentConfirmOrder
	t.facts["order"] = snapshotFacts(snap)
	t.facts["order_number"], t.facts["status"] = snap.Number, string(snap.Status)
}

func snapshotFacts(o contracts.OrderSnapshot) map[string]any {
	f := map[string]any{"number": o.Number, "status": string(o.Status), "total_minor": o.Totals.Total.Minor, "currency": o.Currency,
		"payment_method": o.PaymentMethod}
	if !o.Totals.Delivery.IsZero() {
		f["delivery_charge_minor"] = o.Totals.Delivery.Minor
	}
	if o.TrackingID != "" {
		f["tracking_id"], f["courier"] = o.TrackingID, o.Courier
	}
	var items []any
	for _, l := range o.Lines {
		n := l.Qty.Whole()
		items = append(items, map[string]any{"name": l.Name, "quantity": n})
	}
	if len(items) > 0 {
		f["items"] = items
	}
	return f
}

func (t *turn) orderFacts(ctx context.Context, id uuid.UUID) (contracts.OrderSnapshot, bool) {
	o, err := t.s.orders()
	if err != nil {
		return contracts.OrderSnapshot{}, false
	}
	snap, err := o.GetOrder(ctx, t.tid, id)
	if err != nil {
		return snap, false
	}
	t.facts["order"] = snapshotFacts(snap)
	if t.cfg.DeliveryETA != "" {
		t.facts["order"].(map[string]any)["delivery_eta"] = t.cfg.DeliveryETA
	}
	return snap, true
}

var orderNumberRe = regexp.MustCompile(`(?i)\b[a-z]{2,4}-(?:[a-z]-)?\d{2,4}-?\d{2,8}\b`)

// findOrder resolves the order the customer means: a number they typed (only
// their own orders), the conversation's order, else their latest order.
func (t *turn) findOrder(ctx context.Context, preDispatchOnly bool) (contracts.OrderSnapshot, bool) {
	o, err := t.s.orders()
	if err != nil {
		return contracts.OrderSnapshot{}, false
	}
	own := func(s contracts.OrderSnapshot) bool {
		return t.conv.ContactID != nil && s.ContactID != nil && *s.ContactID == *t.conv.ContactID ||
			s.Source.ConversationID == t.conv.ID.String()
	}
	if n := orderNumberRe.FindString(t.text); n != "" {
		if s, err := o.GetOrderByNumber(ctx, t.tid, n); err == nil && own(s) {
			return s, true
		}
	}
	if id := t.conv.Context.OrderID; id != nil {
		if s, err := o.GetOrder(ctx, t.tid, *id); err == nil && (!preDispatchOnly || s.Status.PreDispatch()) {
			return s, true
		}
	}
	if t.conv.ContactID == nil {
		return contracts.OrderSnapshot{}, false
	}
	list, err := o.ListOrdersByContact(ctx, t.tid, *t.conv.ContactID, 5)
	if err != nil || len(list) == 0 {
		return contracts.OrderSnapshot{}, false
	}
	for _, s := range list {
		if s.Status.PreDispatch() || (!preDispatchOnly && s.Status == contracts.StatusDispatched) {
			return s, true
		}
	}
	if preDispatchOnly {
		return list[0], true // report its (post-dispatch) status
	}
	return list[0], true
}

func (t *turn) status(ctx context.Context) {
	t.intent = brain.IntentOrderStatus
	s, ok := t.findOrder(ctx, false)
	if !ok {
		return // brain asks for the order number
	}
	t.facts["order"] = snapshotFacts(s)
	if t.cfg.DeliveryETA != "" && s.Status != contracts.StatusDelivered {
		t.facts["order"].(map[string]any)["delivery_eta"] = t.cfg.DeliveryETA
	}
	if t.conv.Stage == StageOrdered {
		t.stageTo = StageSupport
	}
}

func (t *turn) cancel(ctx context.Context) {
	c := &t.conv.Context
	switch c.Awaiting {
	case "confirmation": // "no" to "shall I confirm the order?"
		c.Awaiting = ""
		t.stageTo = StageQuoting
		t.closerText = orderNotPlaced(t.lang)
		return
	case "cancel_confirmation":
		if c.PendingCancelOrder != nil {
			t.doCancel(ctx, *c.PendingCancelOrder)
			return
		}
	}
	s, ok := t.findOrder(ctx, true)
	if !ok {
		if len(c.Cart) > 0 { // nothing ordered yet: drop the cart
			c.Cart, c.Awaiting, c.CheckoutURL, c.CheckoutSentAt = nil, "", "", nil
			t.stageTo = StageBrowsing
			t.closerText = orderNotPlaced(t.lang)
			return
		}
		t.intent = brain.IntentOrderStatus // asks for the order number
		return
	}
	switch {
	case s.Status == contracts.StatusCancelled:
		t.intent = brain.IntentCancelOrder
		t.facts["order"] = snapshotFacts(s)
	case s.Status.PreDispatch():
		id := s.ID
		c.PendingCancelOrder, c.Awaiting = &id, "cancel_confirmation"
		t.closerText = cancelConfirmQuestion(t.lang, s.Number)
		t.quick = []contracts.QuickReply{{Title: phrase(t.lang, "হ্যাঁ, বাতিল", "Ha, cancel", "Yes, cancel"), Payload: PayloadConfirmCancel},
			{Title: phrase(t.lang, "না, রাখুন", "Na, thak", "No, keep it"), Payload: PayloadKeepOrder}}
	default: // already dispatched / delivered: a human handles returns
		t.facts["order"] = snapshotFacts(s)
		t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "cancel_after_dispatch"})
		t.intent = brain.IntentCancelOrder
	}
}

func (t *turn) doCancel(ctx context.Context, id uuid.UUID) {
	c := &t.conv.Context
	c.PendingCancelOrder, c.Awaiting = nil, ""
	o, err := t.s.orders()
	if err != nil {
		t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "orders_unavailable"})
		return
	}
	snap, err := o.Transition(ctx, t.tid, id, contracts.StatusCancelled, closerCancelReason)
	if err != nil {
		cur, gerr := o.GetOrder(ctx, t.tid, id)
		if gerr == nil {
			t.facts["order"] = snapshotFacts(cur)
		}
		t.intent = brain.IntentCancelOrder
		if gerr != nil || !cur.Status.PreDispatch() && cur.Status != contracts.StatusCancelled {
			t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "cancel_failed"})
			t.intent = brain.IntentCancelOrder
		}
		return
	}
	t.intent = brain.IntentCancelOrder
	t.facts["order"] = snapshotFacts(snap)
	if c.OrderID != nil && *c.OrderID == id {
		c.OrderID, c.OrderNumber = nil, ""
	}
	t.stageTo = StageBrowsing
}

// comment answers a public comment privately (Meta Private Replies): price facts when it names a product.
func (t *turn) comment(ctx context.Context) {
	switch t.u.Intent {
	case brain.IntentProductInquiry, brain.IntentPriceInquiry, brain.IntentAvailability, brain.IntentOrderIntent:
		t.quote(ctx, brain.IntentPriceInquiry)
		if t.intent == "" {
			t.intent = brain.IntentProductInquiry
		}
	case brain.IntentComplaint, brain.IntentHumanHandoff:
		t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffComplaint, Detail: "comment"})
	default:
		t.intent = brain.IntentGreeting
	}
}

// =================================================================================================
// reply: brain phrasing → guardrail → deliver (state changes commit with the queued reply)
// =================================================================================================

func (t *turn) persona(ctx context.Context) map[string]any {
	shop := t.s.tenantName(ctx, t.tid)
	p := map[string]any{"name": personaName(t.cfg.PersonaName, shop)}
	if shop != "" {
		p["shop_name"] = shop
	}
	if t.cfg.LLMModel != "" {
		p["model_preference"] = t.cfg.LLMModel
	}
	return p
}

func (t *turn) compose(ctx context.Context) (text, provider string) {
	if t.intent == "" {
		return t.closerText, "closer"
	}
	// WorkspaceID keys owletly-brain's per-workspace daily LLM budget (review 2026-12-11: without it every
	// workspace shared one "unknown workspace" budget, and one busy shop sent every other shop to templates)
	mode := t.cfg.ReplyMode()
	if t.meter.templatesOnly { // the balance cannot pay an AI chat (enforce): auto-replies only, no model is called
		mode = "template"
	}
	req := brain.ReplyRequest{Intent: t.intent, Language: t.lang, Facts: t.facts, Persona: t.persona(ctx), Message: t.text,
		Mode: mode, WorkspaceID: t.tid.String()}
	// Owletly's own model (beta D5 M4, D-1693): an operator's per-workspace A/B; the brain's adapter gate decides
	if mode != "template" && t.s.d.Flags.Enabled(ctx, t.tid, FlagLLMVariant) {
		req.Variant = VariantOwn
	}
	var r brain.Reply
	var err error
	if t.s.d.Integr != nil {
		r, err = t.s.d.Integr.Brain().Reply(ctx, req)
	}
	if t.s.d.Integr == nil || err != nil || strings.TrimSpace(r.Text) == "" {
		r, _ = brain.NewHeuristic().Reply(ctx, req)
	}
	if r.Provider == brain.ProviderHeuristic {
		inc(t.s.m.brainFalls, "reply")
	}
	var outcome variantOutcome
	if req.Variant == VariantOwn {
		outcome = variantOf(r)
	}
	if v := CheckReply(r.Text, t.facts); len(v) > 0 {
		t.s.d.Log.Warn("closer: guardrail replaced a reply", "conversation_id", t.conv.ID, "violations", v)
		for _, x := range v {
			reason := x
			if i := strings.IndexByte(x, ':'); i > 0 {
				reason = x[:i]
			}
			inc(t.s.m.guardrail, reason)
		}
		t.outFlags = append(t.outFlags, FlagGuardrailFallback)
		t.conv.Context.GuardrailRejections++
		r, _ = brain.NewHeuristic().Reply(ctx, req)
		if outcome.variant == VariantOwn { // the own model's text did not reach the customer
			outcome = variantOutcome{VariantBase, "core_guardrail"}
		}
	}
	if req.Variant == VariantOwn {
		t.recordVariant(outcome)
	}
	text = strings.TrimSpace(r.Text)
	if t.closerText != "" {
		text = strings.TrimSpace(t.closerText + " " + text)
	}
	return text, r.Provider
}

// variantOutcome is which variant phrased a reply that asked for Owletly's own model (closer.llm_variant), and why
// not the own model when it did not.
type variantOutcome struct{ variant, reason string }

// variantTemplatePath is the brain's reason for a reply its routing sent to the template before any model was asked
// (template mode, a fast-path intent, a register the model does not phrase): the same text under either variant.
const variantTemplatePath = "template_path"

// variantOf reads owletly-brain's reply. Own only when the brain says the own model wrote the text; otherwise base,
// with the brain's reason (own_model_not_served, own_model_gate_closed, own_model_failed, template_path),
// brain_unavailable when core's local heuristic answered, or unreported for a brain that predates variants. compose
// turns an own outcome into core_guardrail when core's guardrail replaces the text.
func variantOf(r brain.Reply) variantOutcome {
	switch {
	case r.Provider == brain.ProviderHeuristic && r.VariantFallbackReason == "":
		return variantOutcome{VariantBase, "brain_unavailable"}
	case r.VariantFallbackReason != "":
		return variantOutcome{VariantBase, r.VariantFallbackReason}
	case r.Variant != VariantOwn:
		return variantOutcome{VariantBase, "unreported"}
	}
	return variantOutcome{VariantOwn, "none"}
}

// recordVariant puts the outcome on the message, so the A/B reads per message next to its provider, and counts it in
// closer_llm_variant_replies_total{variant,reason}. A template-path reply is left out of both (review 2026-12-25): no
// model was asked, so it says nothing about the own model and counting it as a fallback inflated the adapter's failures.
func (t *turn) recordVariant(o variantOutcome) {
	if o.reason == variantTemplatePath {
		return
	}
	if o.variant == VariantOwn {
		t.outFlags = append(t.outFlags, FlagVariantOwn)
	} else {
		t.outFlags = append(t.outFlags, FlagVariantFallback)
	}
	inc(t.s.m.variants, o.variant, o.reason)
}

func (t *turn) send(ctx context.Context) (Message, error) {
	text, provider := t.compose(ctx)
	t.conversationFlags(provider) // what the customer conversation is charged as (usage.go)
	if t.extra != "" {
		text = strings.TrimSpace(text + "\n" + t.extra)
	}
	c := &t.conv.Context
	c.AITurns++
	if t.u.Intent != "" {
		c.LastIntent = t.u.Intent
	}
	if text == "" {
		text = phrase(t.lang, "ধন্যবাদ!", "Dhonnobad!", "Thank you!")
	}
	typ := TypeText
	switch {
	case len(t.quick) > 0:
		typ = TypeButtons
	case t.checkout != "":
		typ = TypeLink
	}
	commentID := ""
	if t.in.Type == TypeComment {
		commentID, _ = t.in.Payload["comment_id"].(string)
	}
	replyTo := t.in.ID
	ob := outbound{ConvID: t.conv.ID, Sender: SenderAI, Type: typ, Body: text, QuickReplies: t.quick, ReplyTo: &replyTo,
		Intent: t.intent, Language: t.lang, TextProvider: provider, Flags: t.outFlags, CommentID: commentID,
		Mutate: func(tx pgx.Tx, cur *Conversation) error {
			if t.handoff == nil && (!cur.Autopilot || cur.Stage == StageHandoff) {
				return errPreempted
			}
			cur.Context = t.conv.Context
			cur.Language = t.conv.Language
			if cur.ContactID == nil {
				cur.ContactID = t.conv.ContactID
			}
			if t.stageTo != "" && t.stageTo != StageHandoff && CanMoveStage(cur.Stage, t.stageTo) {
				cur.Stage = t.stageTo
			}
			if t.orderID != nil {
				cur.OrderID = t.orderID
			}
			if t.handoff != nil {
				if err := t.s.handoffTx(ctx, tx, cur, t.handoff.Reason, t.handoff.Detail); err != nil {
					return err
				}
			}
			for _, e := range t.events {
				if err := t.s.publish(ctx, tx, t.tid, e.typ, e.subject, e.data); err != nil {
					return err
				}
			}
			if t.linkIssued != "" {
				if err := t.s.checkoutCAPI(ctx, tx, t.tid, t.cfg, *cur, t.linkIssued, t.checkoutValue()); err != nil {
					return err
				}
			}
			t.in.Flags = append(t.in.Flags, t.inFlags...)
			return t.s.st.setUnderstanding(ctx, tx, t.in)
		}}
	m, err := t.s.deliver(ctx, t.tid, t.cfg, ob)
	if errors.Is(err, errPreempted) {
		// still record what we understood
		_ = t.s.d.DB.InTenantTx(ctx, t.tid, func(tx pgx.Tx) error {
			t.in.Flags = append(t.in.Flags, t.inFlags...)
			return t.s.st.setUnderstanding(ctx, tx, t.in)
		})
	}
	return m, err
}

// trackBrain publishes closer.brain.degraded / recovered when owletly-brain (configured) stops / starts answering.
func (s *service) trackBrain(ctx context.Context, t *turn) {
	if s.d.Config.BrainURL == "" || t.u.Provider == "" {
		return
	}
	degraded := t.u.Provider == brain.ProviderHeuristic
	if degraded == t.state.BrainDegraded {
		return
	}
	err := s.d.DB.InTenantTx(ctx, t.tid, func(tx pgx.Tx) error {
		st, err := s.st.agentState(ctx, tx, true)
		if err != nil || st.BrainDegraded == degraded {
			return err
		}
		now := s.now()
		st.BrainDegraded = degraded
		typ := EvBrainRecovered
		if degraded {
			st.BrainDegradedAt, typ = &now, EvBrainDegraded
		} else {
			st.BrainDegradedAt = nil
		}
		if err := s.st.saveAgentState(ctx, tx, t.tid, ids.New(), st); err != nil {
			return err
		}
		return s.publish(ctx, tx, t.tid, typ, t.tid.String(), map[string]any{"reason": "brain_down", "fallback": "deterministic"})
	})
	if err != nil {
		s.d.Log.Warn("closer: brain state", "err", err)
	}
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
