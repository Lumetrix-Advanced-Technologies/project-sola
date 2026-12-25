package httpx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// An agent principal (public beta, track C2) is an API-key row acting for the autopilot: its audit actor is the
// "agent" type with the principal's id (rendered "agent:<id>"), its idempotency and rate-limit subject is the agent
// (the same after a revoke and re-sync gives it a new id), it holds exactly its permissions and is never an owner.
func TestAgentPrincipalActorAndSubject(t *testing.T) {
	id := uuid.New()
	p := Principal{TenantID: uuid.New(), APIKeyID: &id, Agent: "pilot", Name: "pilot@shop",
		Permissions: rbac.Build([]string{"sales.order.manage", "sales.read"}).Role(rbac.Admin)}
	if !p.IsAgent() || !p.IsAPIKey() {
		t.Fatalf("IsAgent %v IsAPIKey %v, want both", p.IsAgent(), p.IsAPIKey())
	}
	a := p.Actor()
	if a.Type != audit.ActorAgent || a.ID != id.String() || a.Name != "pilot@shop" {
		t.Fatalf("actor %+v", a)
	}
	if got := a.String(); got != "agent:"+id.String()+" (pilot@shop)" {
		t.Fatalf("actor string %q", got)
	}
	if got := p.Subject(); got != "agent:pilot" {
		t.Fatalf("subject %q", got)
	}
	other := uuid.New() // a re-synced principal (a new row) keeps the subject, so a proposal's key still replays
	if q := (Principal{TenantID: p.TenantID, APIKeyID: &other, Agent: "pilot"}); q.Subject() != p.Subject() {
		t.Fatalf("re-synced subject %q, want %q", q.Subject(), p.Subject())
	}
	if !p.Can("sales.order.manage") || p.Can("identity.owner.manage") || p.Can("books.payment.manage") {
		t.Fatal("an agent holds exactly its permissions")
	}
	ctx := WithPrincipal(context.Background(), p)
	if got := audit.ActorFrom(ctx); got.Type != audit.ActorAgent {
		t.Fatalf("ctx actor %+v", got)
	}

	// an API key without Agent stays an API key; Agent without a key row is no agent
	key := Principal{APIKeyID: &id, Name: "api key: zap"}
	if key.IsAgent() || key.Actor().Type != audit.ActorAPIKey || key.Subject() != "key:"+id.String() {
		t.Fatalf("plain key %+v", key.Actor())
	}
	if (Principal{Agent: "pilot", UserID: uuid.New()}).IsAgent() {
		t.Fatal("an Agent name without a key row is not an agent principal")
	}
}

func TestActorTypesListTheAgent(t *testing.T) {
	seen := map[string]bool{}
	for _, a := range audit.ActorTypes {
		seen[a] = true
	}
	for _, want := range []string{audit.ActorUser, audit.ActorAPIKey, audit.ActorAgent, audit.ActorSystem, audit.ActorPlatformAdmin} {
		if !seen[want] {
			t.Errorf("audit.ActorTypes lacks %q", want)
		}
	}
}

// The request id "pilot:<proposal id>" links audit rows and events to a proposal, so only the autopilot's own
// in-process call (its agent principal already on the context) may carry it: a person's, an API key's or an
// anonymous request naming it gets a fresh id; every other well-formed id is honoured as before.
func TestReservedAgentRequestID(t *testing.T) {
	var seen string
	h := RequestIDMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen = RequestID(r.Context()) }))
	keyID := uuid.New()
	forged := "pilot:" + uuid.NewString()
	for name, tc := range map[string]struct {
		p    *Principal
		id   string
		kept bool
	}{
		"anonymous forging":     {nil, forged, false},
		"person forging":        {&Principal{UserID: uuid.New(), TenantID: uuid.New()}, forged, false},
		"api key forging":       {&Principal{APIKeyID: &keyID, Name: "api key: zap"}, forged, false},
		"another agent forging": {&Principal{APIKeyID: &keyID, Agent: "other"}, forged, false},
		"the autopilot":         {&Principal{APIKeyID: &keyID, Agent: "pilot"}, forged, true},
		"a person's own id":     {&Principal{UserID: uuid.New()}, "checkout:retry-7", true},
		"anonymous own id":      {nil, "abc-123", true},
	} {
		req := httptest.NewRequest("POST", "/v1/x", nil)
		if tc.p != nil {
			req = req.WithContext(WithPrincipal(req.Context(), *tc.p))
		}
		req.Header.Set(HeaderRequestID, tc.id)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if kept := seen == tc.id; kept != tc.kept || rec.Header().Get(HeaderRequestID) != seen {
			t.Errorf("%s: request id %q (sent %q), kept %v want %v", name, seen, tc.id, kept, tc.kept)
		}
	}
}
