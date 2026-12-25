package closer_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// rowTraining reads a conversation's provenance and consent and its messages' (sender → "provenance/consent").
func rowTraining(t *testing.T, h *harness, convID uuid.UUID) (string, []string) {
	t.Helper()
	var conv string
	var msgs []string
	if err := h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		if err := tx.QueryRow(h.ctx, `SELECT provenance || '/' || training_consent FROM closer.conversations WHERE id = $1`, convID).Scan(&conv); err != nil {
			return err
		}
		rows, err := tx.Query(h.ctx, `SELECT sender || ':' || provenance || '/' || training_consent FROM closer.messages
			WHERE conversation_id = $1 ORDER BY created_at, id`, convID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			msgs = append(msgs, s)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return conv, msgs
}

func allConsent(msgs []string, want string) bool {
	for _, m := range msgs {
		if !strings.HasSuffix(m, "/"+want) {
			return false
		}
	}
	return len(msgs) > 0
}

// Beta D5 (D-746, D-1685): only the sandbox is first-party; it is consented only while the flag closer.training_opt_in
// is on AND the owner opted in, and a Meta conversation never carries consent, whatever the workspace says (the
// database refuses it too). The training source offers consented sandbox messages only, with the phone removed.
func TestTrainingConsentOnConversationsAndMessages(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	owner := h.env.Token(t, "owner")

	// before: nothing is open, nobody can opt in, the admin never can
	rec := h.env.Do(t, "GET", "/v1/closer/training-consent", h.env.Token(t, "viewer"), nil)
	testkit.Status(t, rec, 200)
	if v := testkit.JSON[closer.TrainingConsentView](t, rec); v.Available || v.OptedIn || v.Effective {
		t.Fatalf("default view %+v", v)
	}
	if rec := h.env.Do(t, "PUT", "/v1/closer/training-consent", owner, map[string]any{"opted_in": true}); rec.Code != 409 ||
		testkit.ProblemCode(rec) != "training_unavailable" {
		t.Fatalf("opt-in with the programme closed: %d %s", rec.Code, rec.Body.String())
	}
	before := h.sandbox(t, "messenger", "SB-BEFORE", "A2 er dam koto?")
	if conv, msgs := rowTraining(t, h, before.Conversation.ID); conv != "owletly/withheld" || !allConsent(msgs, "withheld") {
		t.Fatalf("sandbox before the opt-in: %s %v", conv, msgs)
	}

	if err := h.env.Deps.Flags.Set(h.ctx, &tid, closer.FlagTrainingOptIn, true, "test"); err != nil {
		t.Fatal(err)
	}
	if rec := h.env.Do(t, "PUT", "/v1/closer/training-consent", h.env.Token(t, "admin"), map[string]any{"opted_in": true}); rec.Code != 403 {
		t.Fatalf("an admin opted the workspace in: %d", rec.Code)
	}
	rec = h.env.Do(t, "PUT", "/v1/closer/training-consent", owner, map[string]any{"opted_in": true})
	testkit.Status(t, rec, 200)
	if v := testkit.JSON[closer.TrainingConsentView](t, rec); !v.Effective {
		t.Fatalf("after the owner's opt-in %+v", v)
	}
	var audits int
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'closer.training_consent.updated'
			AND (before->>'opted_in')::boolean = false AND (after->>'opted_in')::boolean = true`, tid).Scan(&audits)
	}); err != nil || audits != 1 {
		t.Fatalf("audit rows %d %v", audits, err)
	}

	// opted in: a new sandbox chat is consented, every message of it; an earlier one keeps what it had, its new messages
	// are consented as they are written
	after := h.sandbox(t, "messenger", "SB-AFTER", "amar number 01712-345678, A2 lagbe")
	if conv, msgs := rowTraining(t, h, after.Conversation.ID); conv != "owletly/granted" || !allConsent(msgs, "granted") {
		t.Fatalf("sandbox after the opt-in: %s %v", conv, msgs)
	}
	h.sandbox(t, "messenger", "SB-BEFORE", "ar A6?")
	if conv, msgs := rowTraining(t, h, before.Conversation.ID); conv != "owletly/withheld" || allConsent(msgs, "granted") ||
		!strings.HasSuffix(msgs[len(msgs)-1], "/granted") {
		t.Fatalf("earlier sandbox chat after the opt-in: %s %v", conv, msgs)
	}

	// a Messenger conversation is Meta's: never consented, with the workspace opted in
	h.connect(t, "messenger", "PAGE-T")
	if res := h.inbound(t, channel.Inbound{Channel: "messenger", AccountID: "PAGE-T", SenderID: "PSID-T", SenderName: "Nadia", Text: "A2 dam?"}); res.Stored != 1 {
		t.Fatalf("stored %+v", res)
	}
	var metaConv uuid.UUID
	if err := h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT id FROM closer.conversations WHERE external_thread_id = 'PSID-T'`).Scan(&metaConv)
	}); err != nil {
		t.Fatal(err)
	}
	if conv, msgs := rowTraining(t, h, metaConv); conv != "meta/never" || !allConsent(msgs, "never") {
		t.Fatalf("Messenger conversation: %s %v", conv, msgs)
	}
	// and the database refuses consent on it, or calling it first-party
	for _, q := range []string{
		`UPDATE closer.conversations SET training_consent = 'granted' WHERE id = $1`,
		`UPDATE closer.conversations SET provenance = 'owletly', training_consent = 'granted' WHERE id = $1`,
		`UPDATE closer.messages SET training_consent = 'granted' WHERE conversation_id = $1`,
	} {
		err := h.env.DB.InTenantTx(h.ctx, tid, func(tx pgx.Tx) error { _, err := tx.Exec(h.ctx, q, metaConv); return err })
		if err == nil || !strings.Contains(err.Error(), "check constraint") {
			t.Errorf("%s: %v", q, err)
		}
	}

	// the training source: the consented sandbox messages only, de-identified
	src, err := ports.Get[contracts.ConversationTrainingSource](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	q := contracts.TrainingQuery{Since: h.env.Clock.Now().Add(-time.Hour), Until: h.env.Clock.Now().Add(time.Hour), Limit: 1000}
	recs, err := src.TrainingRecords(h.ctx, tid, q)
	if err != nil || len(recs) == 0 {
		t.Fatalf("records %d %v", len(recs), err)
	}
	sawPhone := false
	for _, r := range recs {
		if r.Kind != contracts.TrainingKindMessage || !contracts.TrainingEligible(r.Provenance, r.Consent) || r.GroupID == metaConv {
			t.Fatalf("ineligible record %+v", r)
		}
		text, _ := r.Fields["text"].(string)
		if strings.Contains(text, "345678") {
			t.Fatalf("a phone number reached the training text: %q", text)
		}
		sawPhone = sawPhone || strings.Contains(text, "<phone>")
	}
	if !sawPhone {
		t.Fatalf("the phone was not replaced in %+v", recs)
	}
	// paging: after the last record there is nothing more
	last := recs[len(recs)-1]
	q.AfterAt, q.AfterID = last.CreatedAt, last.ID
	if more, err := src.TrainingRecords(h.ctx, tid, q); err != nil || len(more) != 0 {
		t.Fatalf("after the last record: %d %v", len(more), err)
	}

	// opting out stops the source at once (the rows keep the consent they were written with)
	rec = h.env.Do(t, "PUT", "/v1/closer/training-consent", owner, map[string]any{"opted_in": false})
	testkit.Status(t, rec, 200)
	q.AfterAt, q.AfterID = time.Time{}, uuid.Nil
	if recs, err := src.TrainingRecords(h.ctx, tid, q); err != nil || len(recs) != 0 {
		t.Fatalf("after the opt-out: %d %v", len(recs), err)
	}
	// and the flag alone closes the programme too
	h.env.Do(t, "PUT", "/v1/closer/training-consent", owner, map[string]any{"opted_in": true})
	if err := h.env.Deps.Flags.Set(h.ctx, &tid, closer.FlagTrainingOptIn, false, "test"); err != nil {
		t.Fatal(err)
	}
	if p, _ := ports.Get[contracts.TrainingPolicy](h.env.Deps.Ports); p.TrainingOptIn(h.ctx, tid) {
		t.Fatal("opted in with the flag off")
	}
	if recs, err := src.TrainingRecords(h.ctx, tid, q); err != nil || len(recs) != 0 {
		t.Fatalf("with the flag off: %d %v", len(recs), err)
	}
}

// Beta D5 (CF-06; review of D5a): who wrote a sandbox message decides whether it may train a model. closer's own fixed
// replies (an image ask: provider "closer") and a person typing in the sandbox are Owletly's and consented; a "human"
// message an API key (an automation, an AI assistant over MCP) sent is not a person's and never consented. An API key
// with the owner role cannot opt the workspace in either.
func TestTrainingProvenanceFollowsTheWriter(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	owner := h.env.Token(t, "owner")
	if err := h.env.Deps.Flags.Set(h.ctx, &tid, closer.FlagTrainingOptIn, true, "test"); err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, h.env.Do(t, "PUT", "/v1/closer/training-consent", owner, map[string]any{"opted_in": true}), 200)

	// an image without a caption: closer asks for the product code itself (no intent, provider "closer")
	img := map[string]any{"attachments": []any{map[string]any{"type": "image", "url": "https://cdn.test/p.jpg"}}}
	r := h.sandbox(t, "messenger", "SB-WRITERS", "", img)
	if m := reply(t, r); m.Provider == nil || *m.Provider != "closer" {
		t.Fatalf("image ask provider %v", m.Provider)
	}
	conv := r.Conversation.ID
	if c, msgs := rowTraining(t, h, conv); c != "owletly/granted" || !allConsent(msgs, "granted") ||
		msgs[len(msgs)-1] != "ai:owletly/granted" {
		t.Fatalf("closer's own reply: %s %v", c, msgs)
	}

	// a person in the inbox, then an API key with the owner role
	testkit.Status(t, h.env.Do(t, "POST", "/v1/closer/conversations/"+conv.String()+"/messages", owner, map[string]any{"text": "Code ta din please"}), 201)
	h.env.Handler = app.NewHandler(h.env.Deps, nil)
	ports.Replace[httpx.Authenticator](h.env.Deps.Ports, apiKeyAuthn{inner: app.Authenticator(h.env.Deps), tid: tid, keyID: ids.New(),
		roles: []string{"owner"}, perms: rbac.Build(h.env.Deps.Platform.Registry.PermissionKeys()).ForRoles([]string{"owner"})})
	h.env.Handler = app.NewHandler(h.env.Deps, nil)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/closer/conversations/"+conv.String()+"/messages", testAPIKey, map[string]any{"text": "Written by an assistant"}), 201)
	_, msgs := rowTraining(t, h, conv)
	if got := msgs[len(msgs)-2:]; got[0] != "human:owletly/granted" || got[1] != "human:model:api/never" {
		t.Fatalf("a person's and an API key's messages: %v", got)
	}

	// the sandbox an API key drives (an outside assistant typing the customer's side) is its own conversation,
	// "model:api" throughout and never consented, even under the same external user id as a person's
	before := len(msgs)
	rec := h.env.Do(t, "POST", "/v1/closer/sandbox/messages", testAPIKey, map[string]any{"channel": "messenger",
		"external_user_id": "SB-WRITERS", "text": "Typed by an outside model, A2 er dam?"})
	testkit.Status(t, rec, 200)
	apiTurn := testkit.JSON[closer.TurnResult](t, rec)
	if apiTurn.Conversation.ID == conv || apiTurn.Conversation.AccountID != "sandbox-api" || !apiTurn.Conversation.Sandbox {
		t.Fatalf("the API key's sandbox chat %+v", apiTurn.Conversation)
	}
	if c, ms := rowTraining(t, h, apiTurn.Conversation.ID); c != "model:api/never" || !allConsent(ms, "never") || len(ms) < 2 {
		t.Fatalf("an API key's sandbox chat: %s %v", c, ms)
	}
	if _, ms := rowTraining(t, h, conv); len(ms) != before {
		t.Fatalf("the API key's turn reached the person's sandbox chat: %v", ms)
	}
	// its reset finds its own chat, not the person's
	rec = h.env.Do(t, "POST", "/v1/closer/sandbox/reset", testAPIKey, map[string]any{"channel": "messenger", "external_user_id": "SB-WRITERS"})
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[closer.Conversation](t, rec); got.ID != apiTurn.Conversation.ID {
		t.Fatalf("the API key reset %s, its chat is %s", got.ID, apiTurn.Conversation.ID)
	}

	// the opt-in is a person's: an API key holding the owner role is refused, in both directions
	for _, on := range []bool{false, true} {
		if rec := h.env.Do(t, "PUT", "/v1/closer/training-consent", testAPIKey, map[string]any{"opted_in": on}); rec.Code != 403 ||
			testkit.ProblemCode(rec) != "owner_required" {
			t.Fatalf("an API key set opted_in=%v: %d %s", on, rec.Code, rec.Body.String())
		}
	}
	if v := testkit.JSON[closer.TrainingConsentView](t, h.env.Do(t, "GET", "/v1/closer/training-consent", owner, nil)); !v.Effective {
		t.Fatalf("the API key changed the opt-in: %+v", v)
	}

	// the training source offers the person's sandbox chat, and nothing an API key wrote or drove
	src := ports.MustGet[contracts.ConversationTrainingSource](h.env.Deps.Ports)
	recs, err := src.TrainingRecords(h.ctx, tid, contracts.TrainingQuery{Since: h.env.Clock.Now().Add(-time.Hour), Until: h.env.Clock.Now().Add(time.Hour)})
	if err != nil || len(recs) == 0 {
		t.Fatalf("records %d %v", len(recs), err)
	}
	for _, rr := range recs {
		if text, _ := rr.Fields["text"].(string); strings.Contains(text, "assistant") || strings.Contains(text, "outside model") ||
			rr.GroupID == apiTurn.Conversation.ID {
			t.Fatalf("an API key's text reached the training source: %+v", rr)
		}
	}
}

// Review of D5a: the owner's consent is not a module setting. Neither layer of closer's settings can hold it (ops'
// generic settings writes are refused), and a value stored there anyway (written past validation) opts nobody in:
// only PUT /training-consent does.
func TestTrainingConsentIsNotASetting(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	if err := h.env.Deps.Flags.Set(h.ctx, &tid, closer.FlagTrainingOptIn, true, "test"); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []*uuid.UUID{&tid, nil} {
		if _, err := h.env.Deps.Settings.Set(h.ctx, scope, closer.ModuleID, map[string]any{"training_opt_in": true}, "ops:test"); err == nil {
			t.Fatalf("a settings write (tenant %v) took training_opt_in", scope != nil)
		}
	}
	if err := h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		for _, scope := range []*uuid.UUID{&tid, nil} {
			if _, err := tx.Exec(h.ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by, updated_at)
				VALUES ('closer', $1, '{"training_opt_in": true}', 'raw', now())
				ON CONFLICT ON CONSTRAINT module_settings_scope_uq DO UPDATE SET data = platform.module_settings.data || EXCLUDED.data`, scope); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.env.Deps.Settings.Invalidate(closer.ModuleID)
	if v := testkit.JSON[closer.TrainingConsentView](t, h.env.Do(t, "GET", "/v1/closer/training-consent", h.env.Token(t, "owner"), nil)); v.OptedIn || v.Effective {
		t.Fatalf("a stored setting opted the workspace in: %+v", v)
	}
	if p := ports.MustGet[contracts.TrainingPolicy](h.env.Deps.Ports); p.TrainingOptIn(h.ctx, tid) {
		t.Fatal("TrainingOptIn true from a stored setting")
	}
	r := h.sandbox(t, "messenger", "SB-SETTING", "A2 er dam koto?")
	if conv, msgs := rowTraining(t, h, r.Conversation.ID); conv != "owletly/withheld" || !allConsent(msgs, "withheld") {
		t.Fatalf("sandbox with the setting stored: %s %v", conv, msgs)
	}
	// the owner's consent is what counts, recorded with who gave it
	testkit.Status(t, h.env.Do(t, "PUT", "/v1/closer/training-consent", h.env.Token(t, "owner"), map[string]any{"opted_in": true}), 200)
	var by string
	if err := h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT updated_by FROM closer.training_consents WHERE tenant_id = $1 AND opted_in`, tid).Scan(&by)
	}); err != nil || !strings.HasPrefix(by, "user:") {
		t.Fatalf("consent row by %q %v", by, err)
	}
	if p := ports.MustGet[contracts.TrainingPolicy](h.env.Deps.Ports); !p.TrainingOptIn(h.ctx, tid) {
		t.Fatal("not opted in after the owner's consent")
	}
}

// BUG-1483: a send records the channel it went out on in delivery_provider and leaves provider naming who wrote the
// text, so a delivered AI reply still says its writer (closer's own fixed reply, a template) and a person's reply
// still says "human".
func TestADeliveredMessageKeepsItsWriter(t *testing.T) {
	h := newHarness(t)
	img := map[string]any{"attachments": []any{map[string]any{"type": "image", "url": "https://cdn.test/p.jpg"}}}
	r := h.sandbox(t, "messenger", "SB-DELIVERED", "", img)
	m := reply(t, r)
	var provider, delivered, status string
	if err := h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT coalesce(provider, ''), coalesce(delivery_provider, ''), status FROM closer.messages WHERE id = $1`,
			m.ID).Scan(&provider, &delivered, &status)
	}); err != nil {
		t.Fatal(err)
	}
	if status == "queued" || delivered == "" || provider != "closer" {
		t.Fatalf("a sent AI reply: status %s, provider %q (want its writer, closer), delivery_provider %q", status, provider, delivered)
	}
}
