package closer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/deid"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// The training-data programme, part 1 (beta D5; D-746, D-1685, D-1693; ai.md §6.5 CF-05).
//
// A workspace is opted in when the flag closer.training_opt_in is on for it (off by default: the programme opens per
// workspace) AND its owner consented (terms of service §9.6; off by default). The consent is a row of
// closer.training_consents that only PUT /v1/closer/training-consent writes (a signed-in owner, audited in the same
// transaction), not a module setting: ops' generic settings writes and the platform-wide layer cannot opt anyone in
// (review of D5a). Every
// record the programme can ever use carries two columns, written when the record is: provenance (contracts.*Provenance:
// 'owletly' for Owletly's own surfaces, the platform's id otherwise) and training_consent ('never' for anything not
// first-party, 'withheld', 'granted' when the workspace was opted in as it was written). closer writes them on
// conversations and messages (only the sandbox, "Try the agent", a signed-in person drives is first-party: every
// Messenger, Instagram and WhatsApp conversation is Meta's data whoever answered it, and a sandbox an API key, an OAuth
// or MCP client or an agent drives is "model:api"), sales on orders and connect on listing drafts, asking
// this module through contracts.TrainingPolicy. The ops-only export (ops/training_export.go) reads each module's
// contracts.TrainingSource for the workspaces opted in when it runs, de-identified.

// trainingOptIn reports whether the workspace is opted in now (trainingPort.TrainingOptIn).
func (s *service) trainingOptIn(ctx context.Context, tenantID uuid.UUID) bool {
	return trainingPort{s}.TrainingOptIn(ctx, tenantID)
}

// signedInPerson reports whether a person signed in as themselves made the request: not an API key, an OAuth or MCP
// client or an agent (all identity.api_keys rows), and not a request without a principal.
func signedInPerson(ctx context.Context) bool {
	p, ok := httpx.PrincipalFrom(ctx)
	return ok && !p.IsAPIKey() && p.UserID != uuid.Nil
}

// sandboxAccountFor is the sandbox account of the caller: a person's sandbox chats are first-party, those of any other
// caller live apart (sandboxAPIAccount) and are "model:api", never consented (contracts.ConversationProvenance, CF-06).
// Keeping them apart means a first-party sandbox chat never holds a customer line no person typed.
func sandboxAccountFor(ctx context.Context) string {
	if signedInPerson(ctx) {
		return sandboxAccount
	}
	return sandboxAPIAccount
}

// optedIn reads the owner's consent (no row = not opted in). It joins a transaction of the tenant already open in ctx.
func (s *service) optedIn(ctx context.Context, tenantID uuid.UUID) (bool, error) {
	var on bool
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT opted_in FROM closer.training_consents WHERE tenant_id = $1`, tenantID).Scan(&on)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return on, err
}

// trainingPort implements contracts.TrainingPolicy and contracts.ConversationTrainingSource.
type trainingPort struct{ s *service }

var (
	_ contracts.TrainingPolicy             = trainingPort{}
	_ contracts.ConversationTrainingSource = trainingPort{}
)

// TrainingOptIn implements contracts.TrainingPolicy: the flag first (cached; off for nearly every workspace), then the
// owner's consent row. A read error is false: consent is never assumed.
func (p trainingPort) TrainingOptIn(ctx context.Context, tenantID uuid.UUID) bool {
	if !p.s.d.Flags.Enabled(ctx, tenantID, FlagTrainingOptIn) {
		return false
	}
	on, err := p.s.optedIn(ctx, tenantID)
	if err != nil {
		p.s.d.Log.Warn("closer: training opt-in unreadable, treated as off", "tenant", tenantID, "err", err)
		return false
	}
	return on
}

// maxTrainingPage bounds one TrainingRecords call.
const maxTrainingPage = 1000

// TrainingRecords implements contracts.TrainingSource: the workspace's consented first-party chat messages (the
// sandbox's), text only, with the customer's name, phone and address as the conversation holds them removed.
func (p trainingPort) TrainingRecords(ctx context.Context, tenantID uuid.UUID, q contracts.TrainingQuery) ([]contracts.TrainingRecord, error) {
	if q.Limit <= 0 || q.Limit > maxTrainingPage {
		q.Limit = maxTrainingPage
	}
	if !p.TrainingOptIn(ctx, tenantID) {
		return nil, nil
	}
	var out []contracts.TrainingRecord
	err := p.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT m.id, m.conversation_id, m.created_at, m.sender, m.direction, m.type, m.body,
				coalesce(m.language, ''), coalesce(m.intent, ''), m.provenance, m.training_consent, c.customer_name, c.context
			  FROM closer.messages m
			  JOIN closer.conversations c ON c.tenant_id = m.tenant_id AND c.id = m.conversation_id
			 WHERE m.training_consent = 'granted' AND m.provenance = 'owletly' AND c.provenance = 'owletly' AND c.sandbox
			   AND m.type IN ('text', 'buttons') AND m.body <> ''
			   AND m.created_at >= $1 AND m.created_at < $2 AND (m.created_at, m.id) > ($3, $4)
			 ORDER BY m.created_at, m.id LIMIT $5`, q.Since, q.Until, q.AfterAt, q.AfterID, q.Limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				r                                    contracts.TrainingRecord
				sender, dir, typ, body, lang, intent string
				name                                 string
				rawCtx                               []byte
			)
			if err := rows.Scan(&r.ID, &r.GroupID, &r.CreatedAt, &sender, &dir, &typ, &body, &lang, &intent, &r.Provenance, &r.Consent,
				&name, &rawCtx); err != nil {
				return err
			}
			var cc ConvContext
			_ = json.Unmarshal(rawCtx, &cc)
			known := []string{name, cc.Name, cc.Phone}
			if cc.Address != nil {
				known = append(known, cc.Address.Line1, cc.Address.Line2)
			}
			r.Kind = contracts.TrainingKindMessage
			r.Fields = map[string]any{"sender": sender, "direction": dir, "type": typ, "language": lang, "intent": intent,
				"text": deid.Text(body, known...)}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// TrainingConsentView is GET/PUT /v1/closer/training-consent.
type TrainingConsentView struct {
	// Available: the programme is open for this workspace (flag closer.training_opt_in). Without it nothing is
	// consented, whatever OptedIn says, and the owner cannot opt in.
	Available bool `json:"available"`
	OptedIn   bool `json:"opted_in"`
	// Effective = Available && OptedIn: new first-party records are consented.
	Effective bool `json:"effective"`
}

func (s *service) trainingConsentView(ctx context.Context, tenantID uuid.UUID) (TrainingConsentView, error) {
	on, err := s.optedIn(ctx, tenantID)
	if err != nil {
		return TrainingConsentView{}, err
	}
	v := TrainingConsentView{Available: s.d.Flags.Enabled(ctx, tenantID, FlagTrainingOptIn), OptedIn: on}
	v.Effective = v.Available && v.OptedIn
	return v, nil
}

func (m *Module) getTrainingConsent(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.trainingConsentView(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// putTrainingConsent is the owner's opt-in or opt-out (a person with the owner role; never an API key or an agent).
// Opting in needs the programme open for the workspace (409 training_unavailable); opting out always works. Audited
// closer.training_consent.updated with the value before and after.
func (m *Module) putTrainingConsent(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return err
	}
	p, ok := httpx.PrincipalFrom(ctx)
	if !ok || p.IsAPIKey() || !p.HasRole(rbac.Owner) {
		return apperr.Forbidden("owner_required", "only a workspace owner can change whether the workspace's content may improve Owletly's models")
	}
	var in struct {
		OptedIn *bool `json:"opted_in"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.OptedIn == nil {
		return apperr.Invalid("opted_in required", apperr.Field("opted_in", "required", "true or false"))
	}
	available := m.svc.d.Flags.Enabled(ctx, tid, FlagTrainingOptIn)
	if *in.OptedIn && !available {
		return apperr.Conflict("training_unavailable", "the training-data programme is not open for this workspace yet")
	}
	actor := audit.ActorFrom(ctx)
	// the consent row and its audit row commit together, and the row is locked while it is read: a consent change is
	// never recorded without its audit, and two owners' changes cannot both audit the same "before"
	err = m.svc.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO closer.training_consents (tenant_id) VALUES ($1) ON CONFLICT (tenant_id) DO NOTHING`, tid); err != nil {
			return err
		}
		var was bool
		if err := tx.QueryRow(ctx, `SELECT opted_in FROM closer.training_consents WHERE tenant_id = $1 FOR UPDATE`, tid).Scan(&was); err != nil {
			return err
		}
		if was == *in.OptedIn {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE closer.training_consents SET opted_in = $2, updated_by = $3 WHERE tenant_id = $1`,
			tid, *in.OptedIn, actor.String()); err != nil {
			return err
		}
		return m.svc.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tid, Action: "closer.training_consent.updated",
			Resource: "closer.training_consent", ResourceID: tid.String(),
			Before: map[string]any{"opted_in": was, "available": available},
			After:  map[string]any{"opted_in": *in.OptedIn, "available": available, "at": m.svc.now().UTC().Format(time.RFC3339)}})
	})
	if err != nil {
		return err
	}
	v, err := m.svc.trainingConsentView(ctx, tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}
