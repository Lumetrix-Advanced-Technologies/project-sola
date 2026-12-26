package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/deid"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// The training-data export (beta D5, part 1; D-746, D-1685, D-1693; ai.md §6.5 CF-05; runbooks/ai-models.md §8.6).
//
// POST /ops/v1/training/exports (ops.training_export.run, platform operators, never read-only ones) collects, for every active workspace
// that is opted in when it runs (contracts.TrainingPolicy, closer's: the flag closer.training_opt_in and the owner's
// consent row in closer.training_consents), the records each module offers through its contracts.TrainingSource: closer's sandbox chat messages,
// sales' first-party orders, connect's first-party listing drafts. Every record is checked again here
// (contracts.TrainingEligible: provenance owletly and consent granted) and dropped otherwise, counted as rejected and
// logged as a defect: an unconsented or platform-sourced record never reaches the data (D-746). The modules have
// already removed the shopper's identifiers from the text (platform/deid.Text); here every id is replaced by a keyed
// pseudonym under OWLETLY_TRAINING_EXPORT_PEPPER (its own secret, deid.Pseudonym) and every time by its day.
//
// The response is the data once (JSON Lines, one record per line) and its manifest: counts per kind, the number of
// workspaces, the versions (export format, de-identification rules, the modules'), the pepper's fingerprint, the
// byte size and the SHA-256 of the data. Owletly keeps only the manifest (ops.training_exports, with the workspaces
// it held so an opt-out or erasure can be honoured later) and the audit row ops.training.exported. At most
// trainingExportsPerDay exports run in any 24 hours, platform-wide (429 rate_limited); a period that holds more than
// trainingExportMaxRecords records is refused (422 export_too_large: export it in shorter periods). The limit counts
// attempts, not successes: the ledger row is written (outcome running) under a lock before any record is read, and
// ends exported, too_large or failed (audited ops.training.export_failed), so the full scan cannot be repeated
// without bound.

// PermTrainingExport lets an operator run the training-data export. Named before rbac stopped counting the verb
// "export" as a read (BUG-1479); either way no read-only operator holds it.
const PermTrainingExport = "ops.training_export.run"

const (
	trainingFormat           = "owletly-training-export"
	trainingFormatVersion    = 1
	trainingExportsPerDay    = 3
	trainingExportMaxRecords = 50000
	trainingExportMaxSpan    = 366 * 24 * time.Hour
	trainingPage             = 1000
)

// trainingOutcome is one of the constants below.
type trainingOutcome = string

// Outcomes of an export attempt (ops.training_exports.outcome).
const (
	trainingRunning  trainingOutcome = "running"
	trainingExported trainingOutcome = "exported"
	trainingTooLarge trainingOutcome = "too_large"
	trainingFailed   trainingOutcome = "failed"
)

// TrainingExportInput is POST /ops/v1/training/exports.
type TrainingExportInput struct {
	Since  *time.Time `json:"since"`  // default: 30 days before until
	Until  *time.Time `json:"until"`  // default: now
	Reason string     `json:"reason"` // required: why the export is made (audited)
}

// TrainingManifest describes one export (kept in ops.training_exports; the data is not).
type TrainingManifest struct {
	ID                uuid.UUID       `json:"id"`
	Outcome           trainingOutcome `json:"outcome"` // running | exported | too_large | failed (only exported ones hold data)
	Format            string          `json:"format"`
	FormatVersion     int             `json:"format_version"`
	CreatedAt         time.Time       `json:"created_at"`
	CreatedBy         string          `json:"created_by"`
	Reason            string          `json:"reason"`
	Since             time.Time       `json:"since"`
	Until             time.Time       `json:"until"`
	Rule              string          `json:"rule"`
	PepperFingerprint string          `json:"pepper_fingerprint"`
	Versions          map[string]any  `json:"versions"`
	Sources           []string        `json:"sources"` // the modules that offered records
	Workspaces        int             `json:"workspaces"`
	WorkspacesSkipped int             `json:"workspaces_not_opted_in"`
	Counts            map[string]int  `json:"counts"`
	Records           int             `json:"records"`
	Rejected          int             `json:"rejected"` // records a module offered that were not eligible (a defect; never written)
	Bytes             int             `json:"bytes"`
	SHA256            string          `json:"sha256"`
}

// TrainingExport is the response: the manifest and the data (JSON Lines).
type TrainingExport struct {
	Manifest TrainingManifest `json:"manifest"`
	Data     string           `json:"data_jsonl"`
}

// trainingLine is one line of the data.
type trainingLine struct {
	Kind       string         `json:"kind"`
	Workspace  string         `json:"workspace"`
	ID         string         `json:"id"`
	Group      string         `json:"group,omitempty"` // a message's conversation
	Day        string         `json:"day"`
	Provenance string         `json:"provenance"`
	Consent    string         `json:"consent"`
	Fields     map[string]any `json:"fields"`
}

// trainingSourceOf is one module's source, in the fixed order of the data.
type trainingSourceOf struct {
	module, kind string
	get          func() (contracts.TrainingSource, error)
}

func (s *service) trainingSources() []trainingSourceOf {
	return []trainingSourceOf{
		{"closer", contracts.TrainingKindMessage, func() (contracts.TrainingSource, error) {
			return ports.Get[contracts.ConversationTrainingSource](s.d.Ports)
		}},
		{"sales", contracts.TrainingKindOrder, func() (contracts.TrainingSource, error) {
			return ports.Get[contracts.OrderTrainingSource](s.d.Ports)
		}},
		{"connect", contracts.TrainingKindListingDraft, func() (contracts.TrainingSource, error) {
			return ports.Get[contracts.ListingTrainingSource](s.d.Ports)
		}},
	}
}

// exportsInLastDay counts the export attempts of the last 24 hours, whatever their outcome (inside tx).
func (store) exportsInLastDay(ctx context.Context, tx pgx.Tx, now time.Time) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM ops.training_exports WHERE created_at > $1`, now.Add(-24*time.Hour)).Scan(&n)
	return n, err
}

func rateLimitedExport() error {
	return apperr.RateLimited("at most 3 training exports run in any 24 hours (refused and failed attempts count too); try again later")
}

// reserveExport records the attempt (outcome running) under the lock, refusing it when three ran in the last 24 hours:
// the slot is taken before any record is read.
func (s *service) reserveExport(ctx context.Context, m TrainingManifest) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if err := s.st.lock(ctx, tx, "training_export"); err != nil {
			return err
		}
		n, err := s.st.exportsInLastDay(ctx, tx, m.CreatedAt)
		if err != nil {
			return err
		}
		if n >= trainingExportsPerDay {
			return rateLimitedExport()
		}
		_, err = tx.Exec(ctx, `INSERT INTO ops.training_exports (id, actor, reason, since, until, records, outcome, manifest, created_at)
			VALUES ($1,$2,$3,$4,$5,0,$6,$7,$8)`, m.ID, m.CreatedBy, m.Reason, m.Since, m.Until, trainingRunning, raw, m.CreatedAt)
		return err
	})
}

// failExport ends a reserved attempt that produced no export (too_large or failed), audited ops.training.export_failed.
// It runs even when the request was cancelled; its own error is only logged (the caller returns the export's).
func (s *service) failExport(ctx context.Context, m TrainingManifest, cause error) {
	ctx = context.WithoutCancel(ctx)
	m.Outcome = trainingFailed
	if apperr.From(cause).Code == "export_too_large" {
		m.Outcome = trainingTooLarge
	}
	raw, err := json.Marshal(m)
	if err == nil {
		err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE ops.training_exports SET outcome = $2, records = $3, manifest = $4 WHERE id = $1`,
				m.ID, m.Outcome, m.Records, raw); err != nil {
				return err
			}
			return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "ops.training.export_failed", Resource: "ops.training_export",
				ResourceID: m.ID.String(), After: map[string]any{"reason": m.Reason, "since": m.Since, "until": m.Until,
					"outcome": m.Outcome, "code": apperr.From(cause).Code, "records_read": m.Records, "rejected": m.Rejected}})
		})
	}
	if err != nil {
		s.d.Log.Error("ops: a failed training export could not be recorded as such (it still counts toward the limit)",
			"export", m.ID, "err", err)
	}
}

// exportTraining runs one export (see the file comment).
func (s *service) exportTraining(ctx context.Context, in TrainingExportInput) (TrainingExport, error) {
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" {
		return TrainingExport{}, apperr.Invalid("reason required", apperr.Field("reason", "required", "say why the export is made"))
	}
	if err := validReason("reason", in.Reason); err != nil {
		return TrainingExport{}, err
	}
	now := s.now().UTC()
	until := now
	if in.Until != nil {
		until = in.Until.UTC()
	}
	since := until.Add(-30 * 24 * time.Hour)
	if in.Since != nil {
		since = in.Since.UTC()
	}
	switch {
	case !since.Before(until):
		return TrainingExport{}, apperr.Invalid("invalid period", apperr.Field("since", "invalid", "since must be before until"))
	case until.Sub(since) > trainingExportMaxSpan:
		return TrainingExport{}, apperr.Invalid("period too long", apperr.Field("since", "too_long", "at most 366 days per export"))
	case until.After(now.Add(time.Minute)):
		return TrainingExport{}, apperr.Invalid("invalid period", apperr.Field("until", "future", "until cannot be in the future"))
	}
	pepper := s.d.Config.TrainingExportPepper
	if pepper == "" {
		return TrainingExport{}, apperr.Unavailable("training_export_unconfigured",
			"OWLETLY_TRAINING_EXPORT_PEPPER is not set on this server: no training export can be made (kb/runbooks/ai-models.md §8.6)")
	}
	m := TrainingManifest{ID: ids.New(), Outcome: trainingRunning, Format: trainingFormat, FormatVersion: trainingFormatVersion, CreatedAt: now,
		CreatedBy: actorString(ctx), Reason: in.Reason, Since: since, Until: until,
		Rule:              "provenance owletly, training_consent granted, workspace opted in (closer.training_opt_in) when exported; platform data never (D-746)",
		PepperFingerprint: deid.Fingerprint(pepper), Counts: map[string]int{}, Sources: []string{}}
	m.Versions = map[string]any{"format": trainingFormatVersion, "deid": deid.Version, "core": s.d.Config.Version}
	modules := map[string]string{}
	var sources []trainingSource
	for _, so := range s.trainingSources() {
		src, err := so.get()
		if err != nil {
			continue // the module is not installed: it offers nothing
		}
		sources = append(sources, trainingSource{so, src})
		m.Sources = append(m.Sources, so.module)
		m.Counts[so.kind] = 0
		if man, ok := s.d.Platform.Registry.Manifest(so.module); ok {
			modules[so.module] = man.Version
		}
	}
	m.Versions["modules"] = modules

	// the rate limit: the attempt takes its slot before any record is read
	if err := s.reserveExport(ctx, m); err != nil {
		return TrainingExport{}, err
	}
	data, held, err := s.collectTraining(ctx, &m, pepper, sources, since, until)
	if err != nil {
		s.failExport(ctx, m, err)
		return TrainingExport{}, err
	}
	m.Outcome = trainingExported
	m.Workspaces = len(held)
	sort.Strings(m.Sources)
	sum := sha256.Sum256(data)
	m.Bytes, m.SHA256 = len(data), hex.EncodeToString(sum[:])

	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		raw, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE ops.training_exports SET outcome = $2, records = $3, sha256 = $4, manifest = $5, tenant_ids = $6
			WHERE id = $1`, m.ID, m.Outcome, m.Records, m.SHA256, raw, held); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "ops.training.exported", Resource: "ops.training_export",
			ResourceID: m.ID.String(), After: map[string]any{"reason": m.Reason, "since": m.Since, "until": m.Until,
				"workspaces": m.Workspaces, "counts": m.Counts, "records": m.Records, "rejected": m.Rejected, "sha256": m.SHA256,
				"bytes": m.Bytes, "pepper_fingerprint": m.PepperFingerprint, "versions": m.Versions}})
	})
	if err != nil {
		s.failExport(ctx, m, err)
		return TrainingExport{}, err
	}
	return TrainingExport{Manifest: m, Data: string(data)}, nil
}

// trainingSource is one installed module's source.
type trainingSource struct {
	trainingSourceOf
	src contracts.TrainingSource
}

// collectTraining reads the opted-in workspaces' records into JSON Lines, filling m's counts; it returns the data and
// the workspaces it holds records of.
func (s *service) collectTraining(ctx context.Context, m *TrainingManifest, pepper string, sources []trainingSource,
	since, until time.Time) ([]byte, []uuid.UUID, error) {
	var tenants []uuid.UUID
	if policy, err := ports.Get[contracts.TrainingPolicy](s.d.Ports); err == nil && len(sources) > 0 {
		var active []uuid.UUID
		if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT id FROM platform.tenants WHERE status = 'active' ORDER BY id`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id uuid.UUID
				if err := rows.Scan(&id); err != nil {
					return err
				}
				active = append(active, id)
			}
			return rows.Err()
		}); err != nil {
			return nil, nil, err
		}
		for _, tid := range active {
			if policy.TrainingOptIn(ctx, tid) {
				tenants = append(tenants, tid)
			} else {
				m.WorkspacesSkipped++
			}
		}
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	var held []uuid.UUID
	for _, tid := range tenants {
		ws := deid.Pseudonym(pepper, "ws", tid.String())
		wrote := false
		for _, so := range sources {
			q := contracts.TrainingQuery{Since: since, Until: until, AfterAt: since.Add(-time.Microsecond), Limit: trainingPage}
			for {
				recs, err := so.src.TrainingRecords(ctx, tid, q)
				if err != nil {
					return nil, nil, err
				}
				for _, r := range recs {
					if r.Kind != so.kind || !contracts.TrainingEligible(r.Provenance, r.Consent) || r.CreatedAt.Before(since) || !r.CreatedAt.Before(until) {
						m.Rejected++
						s.d.Log.Error("ops: a training source offered an ineligible record; left out (D-746)", "module", so.module,
							"tenant", tid, "kind", r.Kind, "provenance", r.Provenance, "consent", r.Consent)
						continue
					}
					if m.Records >= trainingExportMaxRecords {
						return nil, nil, apperr.Unprocessable("export_too_large",
							"the period holds more than 50000 records: export it in shorter periods")
					}
					line := trainingLine{Kind: r.Kind, Workspace: ws, ID: deid.Pseudonym(pepper, r.Kind, r.ID.String()),
						Day: r.CreatedAt.UTC().Format("2006-01-02"), Provenance: r.Provenance, Consent: r.Consent, Fields: r.Fields}
					if r.GroupID != uuid.Nil {
						line.Group = deid.Pseudonym(pepper, "group", r.GroupID.String())
					}
					if line.Fields == nil {
						line.Fields = map[string]any{}
					}
					if err := enc.Encode(line); err != nil {
						return nil, nil, err
					}
					m.Records++
					m.Counts[r.Kind]++
					wrote = true
				}
				if len(recs) < q.Limit {
					break
				}
				last := recs[len(recs)-1]
				q.AfterAt, q.AfterID = last.CreatedAt, last.ID
			}
		}
		if wrote {
			held = append(held, tid)
		}
	}
	if held == nil {
		held = []uuid.UUID{}
	}
	return buf.Bytes(), held, nil
}

// trainingExports lists the recorded export attempts, newest first (manifests only; the data was never kept): the
// outcome is the row's, so an attempt whose end could not be recorded shows as running.
func (s *service) trainingExports(ctx context.Context, limit int) ([]TrainingManifest, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	out := []TrainingManifest{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT manifest, outcome FROM ops.training_exports ORDER BY created_at DESC, id DESC LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			var outcome string
			if err := rows.Scan(&raw, &outcome); err != nil {
				return err
			}
			var m TrainingManifest
			if err := json.Unmarshal(raw, &m); err != nil {
				return err
			}
			m.Outcome = outcome
			out = append(out, m)
		}
		return rows.Err()
	})
	return out, err
}

func (m *Module) postTrainingExport(w http.ResponseWriter, r *http.Request) error {
	var in TrainingExportInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.exportTraining(r.Context(), in)
	if err != nil {
		return err
	}
	httpx.NoReplay(w, r) // the data is handed over once: never stored for an Idempotency-Key replay
	return httpx.Created(w, out)
}

func (m *Module) listTrainingExports(w http.ResponseWriter, r *http.Request) error {
	limit, _, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	out, err := m.svc.trainingExports(r.Context(), limit)
	return httpx.Reply(w, httpx.ListOf(out), err)
}
