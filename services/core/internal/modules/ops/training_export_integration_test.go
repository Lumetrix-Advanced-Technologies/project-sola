package ops_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

const exportPepper = "training-export-pepper-for-tests-0123456789abcdef"

// fakeTraining is closer's policy and the three modules' sources in one: per workspace, opted in or not, and the
// records each kind offers (a misbehaving source may offer ineligible ones: the export must drop them).
type fakeTraining struct {
	mu      sync.Mutex
	optedIn map[uuid.UUID]bool
	records map[string]map[uuid.UUID][]contracts.TrainingRecord // kind → tenant → records
	asked   map[uuid.UUID]int                                   // TrainingRecords calls per tenant
}

func (f *fakeTraining) TrainingOptIn(_ context.Context, tid uuid.UUID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.optedIn[tid]
}

type kindSource struct {
	f    *fakeTraining
	kind string
}

func (s kindSource) TrainingRecords(_ context.Context, tid uuid.UUID, q contracts.TrainingQuery) ([]contracts.TrainingRecord, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.asked[tid]++
	var out []contracts.TrainingRecord
	for _, r := range s.f.records[s.kind][tid] {
		if r.CreatedAt.Before(q.AfterAt) || r.CreatedAt.Equal(q.AfterAt) && r.ID.String() <= q.AfterID.String() {
			continue
		}
		out = append(out, r)
		if len(out) == q.Limit {
			break
		}
	}
	return out, nil
}

func trainingHarness(t *testing.T, pepper string) (*harness, *fakeTraining) {
	t.Helper()
	h := newHarnessWith(t, func(c *config.Config) { c.TrainingExportPepper = pepper })
	f := &fakeTraining{optedIn: map[uuid.UUID]bool{}, records: map[string]map[uuid.UUID][]contracts.TrainingRecord{}, asked: map[uuid.UUID]int{}}
	ports.Replace[contracts.TrainingPolicy](h.Deps.Ports, f)
	ports.Replace[contracts.ConversationTrainingSource](h.Deps.Ports, kindSource{f, contracts.TrainingKindMessage})
	ports.Replace[contracts.OrderTrainingSource](h.Deps.Ports, kindSource{f, contracts.TrainingKindOrder})
	ports.Replace[contracts.ListingTrainingSource](h.Deps.Ports, kindSource{f, contracts.TrainingKindListingDraft})
	return h, f
}

func (f *fakeTraining) add(kind string, tid uuid.UUID, at time.Time, prov, consent string, fields map[string]any) uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.records[kind] == nil {
		f.records[kind] = map[uuid.UUID][]contracts.TrainingRecord{}
	}
	id := ids.New()
	f.records[kind][tid] = append(f.records[kind][tid], contracts.TrainingRecord{Kind: kind, ID: id, GroupID: ids.New(), CreatedAt: at,
		Provenance: prov, Consent: consent, Fields: fields})
	return id
}

// Beta D5 (D-746, D-1685): the export holds the consented first-party records of opted-in workspaces only, under
// pseudonyms; an ineligible record a source offers is dropped and counted; the manifest's SHA-256 is the data's; the
// export is audited, kept as a manifest only (never the data, not even for an Idempotency-Key replay) and limited
// to three a day.
func TestTrainingExport(t *testing.T) {
	h, f := trainingHarness(t, exportPepper)
	in, out := testkit.NewTenant(t, h.DB), testkit.NewTenant(t, h.DB)
	f.optedIn[in] = true
	now := h.Clock.Now()
	day := now.Add(-2 * time.Hour)
	msg := f.add(contracts.TrainingKindMessage, in, day, contracts.ProvenanceOwletly, contracts.TrainingGranted,
		map[string]any{"text": "A2 er dam koto?", "sender": "customer"})
	f.add(contracts.TrainingKindOrder, in, day, contracts.ProvenanceOwletly, contracts.TrainingGranted, map[string]any{"channel": "web"})
	// a misbehaving source: a Shopify order and an unconsented one must never be written
	f.add(contracts.TrainingKindOrder, in, day, "shopify", contracts.TrainingGranted, map[string]any{"channel": "marketplace", "leak": "SHOPIFY-1"})
	f.add(contracts.TrainingKindOrder, in, day, contracts.ProvenanceOwletly, contracts.TrainingWithheld, map[string]any{"leak": "WITHHELD-1"})
	f.add(contracts.TrainingKindListingDraft, in, now.Add(-90*24*time.Hour), contracts.ProvenanceOwletly, contracts.TrainingGranted,
		map[string]any{"leak": "OUTSIDE-THE-PERIOD"})
	// a workspace that is not opted in is never asked, whatever it holds
	f.add(contracts.TrainingKindMessage, out, day, contracts.ProvenanceOwletly, contracts.TrainingGranted, map[string]any{"leak": "NOT-OPTED-IN"})

	// a reason is required; a read-only operator cannot export
	h.do(t, "POST", "/ops/v1/training/exports", h.admin, map[string]any{}, http.StatusBadRequest)
	support := ids.New()
	supportTok := h.adminToken(t, support, "support")
	h.do(t, "PATCH", "/ops/v1/modules/ops/settings", h.admin,
		map[string]any{"values": map[string]any{"read_only_operators": []string{support.String()}}}, http.StatusOK)
	h.do(t, "POST", "/ops/v1/training/exports", supportTok, map[string]any{"reason": "nope"}, http.StatusForbidden)

	rec := h.Do(t, "POST", "/ops/v1/training/exports", h.admin, map[string]any{"reason": "LoRA data set v1 (D-1693)"}, "Idempotency-Key", "export-1")
	if rec.Code != http.StatusCreated {
		t.Fatalf("export: %d %s", rec.Code, rec.Body.String())
	}
	exp := decode[ops.TrainingExport](t, rec)
	m := exp.Manifest
	for _, leak := range []string{"SHOPIFY-1", "WITHHELD-1", "OUTSIDE-THE-PERIOD", "NOT-OPTED-IN", in.String(), msg.String()} {
		if strings.Contains(exp.Data, leak) {
			t.Fatalf("the data holds %q:\n%s", leak, exp.Data)
		}
	}
	if f.asked[out] != 0 {
		t.Fatal("a workspace that is not opted in was asked for records")
	}
	if m.Records != 2 || m.Counts[contracts.TrainingKindMessage] != 1 || m.Counts[contracts.TrainingKindOrder] != 1 || m.Rejected != 2 ||
		m.Workspaces != 1 || m.WorkspacesSkipped < 1 || m.Format != "owletly-training-export" || m.PepperFingerprint == "" {
		t.Fatalf("manifest %+v", m)
	}
	sum := sha256.Sum256([]byte(exp.Data))
	if m.SHA256 != hex.EncodeToString(sum[:]) || m.Bytes != len(exp.Data) {
		t.Fatalf("manifest sha256 %s / %d bytes do not describe the data", m.SHA256, m.Bytes)
	}
	lines := strings.Split(strings.TrimSpace(exp.Data), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines", len(lines))
	}
	var first struct {
		Kind, Workspace, ID, Group, Day, Provenance, Consent string
		Fields                                               map[string]any
	}
	must.NoErr(t, json.Unmarshal([]byte(lines[0]), &first))
	if first.Kind != contracts.TrainingKindMessage || len(first.Workspace) != 32 || len(first.ID) != 32 || len(first.Group) != 32 ||
		first.Day != day.UTC().Format("2006-01-02") || first.Provenance != "owletly" || first.Consent != "granted" || first.Fields["text"] != "A2 er dam koto?" {
		t.Fatalf("first line %s", lines[0])
	}

	// the ledger keeps the manifest and the workspaces, never the data; the audit row has the counts
	var stored, tenants int
	var hasData bool
	must.NoErr(t, h.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*), coalesce(max(cardinality(tenant_ids)), 0), bool_or(manifest::text LIKE '%A2 er dam%')
			FROM ops.training_exports`).Scan(&stored, &tenants, &hasData)
	}))
	if stored != 1 || tenants != 1 || hasData {
		t.Fatalf("ledger rows %d, tenants %d, data kept %v", stored, tenants, hasData)
	}
	if a := h.auditRows(t, "ops.training.exported"); len(a) != 1 || !strings.Contains(string(a[0].After), m.SHA256) {
		t.Fatalf("audit %+v", a)
	}
	list := decode[struct {
		Data []ops.TrainingManifest `json:"data"`
	}](t, h.do(t, "GET", "/ops/v1/training/exports", supportTok, nil, http.StatusOK))
	if len(list.Data) != 1 || list.Data[0].SHA256 != m.SHA256 || list.Data[0].Outcome != "exported" || m.Outcome != "exported" {
		t.Fatalf("ledger list %+v", list)
	}
	// an Idempotency-Key replay never returns the data again (it was not stored)
	if rec := h.Do(t, "POST", "/ops/v1/training/exports", h.admin, map[string]any{"reason": "LoRA data set v1 (D-1693)"}, "Idempotency-Key", "export-1"); rec.Code != http.StatusConflict ||
		strings.Contains(rec.Body.String(), "A2 er dam") {
		t.Fatalf("replay: %d %s", rec.Code, rec.Body.String())
	}
	var idem int
	if err := h.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.idempotency_keys WHERE response_body::text LIKE '%dam koto%'`).Scan(&idem)
	}); err != nil || idem != 0 {
		t.Fatalf("the data was stored for a replay: %d %v", idem, err)
	}

	// same pepper, same pseudonyms; three exports in any 24 hours
	again := decode[ops.TrainingExport](t, h.do(t, "POST", "/ops/v1/training/exports", h.admin, map[string]any{"reason": "second"}, http.StatusCreated))
	if again.Manifest.SHA256 != m.SHA256 || again.Manifest.ID == m.ID {
		t.Fatal("the same records under the same pepper must give the same data")
	}
	h.do(t, "POST", "/ops/v1/training/exports", h.admin, map[string]any{"reason": "third"}, http.StatusCreated)
	if p := asProblem(t, h.do(t, "POST", "/ops/v1/training/exports", h.admin, map[string]any{"reason": "fourth"}, http.StatusTooManyRequests)); p.Code != "rate_limited" {
		t.Fatalf("fourth export: %+v", p)
	}
	h.Clock.Advance(25 * time.Hour)
	h.admin = h.adminToken(t, h.adminID, "ops@owletly.local") // the session expired meanwhile
	h.do(t, "POST", "/ops/v1/training/exports", h.admin, map[string]any{"reason": "next day", "since": now.Add(-48 * time.Hour)}, http.StatusCreated)
	// periods: never in the future, never inverted, at most a year
	h.do(t, "POST", "/ops/v1/training/exports", h.admin, map[string]any{"reason": "x", "since": now, "until": now.Add(-time.Hour)}, http.StatusBadRequest)
	h.do(t, "POST", "/ops/v1/training/exports", h.admin, map[string]any{"reason": "x", "since": now.Add(-400 * 24 * time.Hour), "until": now}, http.StatusBadRequest)
}

// Without OWLETLY_TRAINING_EXPORT_PEPPER there is no export (fail closed: no pseudonyms without the export's own key).
func TestTrainingExportNeedsItsPepper(t *testing.T) {
	h, _ := trainingHarness(t, "")
	if p := asProblem(t, h.do(t, "POST", "/ops/v1/training/exports", h.admin, map[string]any{"reason": "x"}, http.StatusServiceUnavailable)); p.Code != "training_export_unconfigured" {
		t.Fatalf("%+v", p)
	}
}

// The limit counts attempts, not successes (review of D5a): an export refused as too large has already read the
// records, so it takes one of the three daily slots, is kept in the ledger as too_large (no data, no SHA-256) and is
// audited ops.training.export_failed; the full scan cannot be repeated without bound.
func TestTrainingExportRefusedAttemptsCount(t *testing.T) {
	h, f := trainingHarness(t, exportPepper)
	in := testkit.NewTenant(t, h.DB)
	f.optedIn[in] = true
	at := h.Clock.Now().Add(-2 * time.Hour)
	for range 50001 {
		f.add(contracts.TrainingKindOrder, in, at, contracts.ProvenanceOwletly, contracts.TrainingGranted, map[string]any{"channel": "web"})
	}
	for i := range 3 {
		if p := asProblem(t, h.do(t, "POST", "/ops/v1/training/exports", h.admin, map[string]any{"reason": "too much"}, http.StatusUnprocessableEntity)); p.Code != "export_too_large" {
			t.Fatalf("attempt %d: %+v", i+1, p)
		}
	}
	if p := asProblem(t, h.do(t, "POST", "/ops/v1/training/exports", h.admin, map[string]any{"reason": "again"}, http.StatusTooManyRequests)); p.Code != "rate_limited" {
		t.Fatalf("fourth attempt: %+v", p)
	}
	list := decode[struct {
		Data []ops.TrainingManifest `json:"data"`
	}](t, h.do(t, "GET", "/ops/v1/training/exports", h.admin, nil, http.StatusOK))
	if len(list.Data) != 3 {
		t.Fatalf("ledger %+v", list.Data)
	}
	for _, m := range list.Data {
		if m.Outcome != "too_large" || m.SHA256 != "" || m.Records != 50000 {
			t.Fatalf("refused attempt %+v", m)
		}
	}
	var held int
	if err := h.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT coalesce(sum(cardinality(tenant_ids)), 0) FROM ops.training_exports`).Scan(&held)
	}); err != nil || held != 0 {
		t.Fatalf("a refused attempt names workspaces it never exported: %d %v", held, err)
	}
	if a := h.auditRows(t, "ops.training.export_failed"); len(a) != 3 || !strings.Contains(string(a[0].After), "too_large") {
		t.Fatalf("audit %+v", a)
	}
	if a := h.auditRows(t, "ops.training.exported"); len(a) != 0 {
		t.Fatalf("a refused attempt audited as exported: %+v", a)
	}
}
