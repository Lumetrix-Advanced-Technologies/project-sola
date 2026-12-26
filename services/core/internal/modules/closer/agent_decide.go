package closer

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/channel"
)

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
