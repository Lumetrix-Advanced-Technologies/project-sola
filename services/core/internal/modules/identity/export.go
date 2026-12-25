package identity

// Privacy requests (E7, 2026-12-23; security.md §6.7, kb/runbooks/privacy.md). This file is "Export my workspace":
// an owner asks for an archive of the workspace's data; a job writes one ZIP of per-module CSV files (one per table
// with a tenant_id column, every column except secrets) plus a JSON manifest per module, and the owners get a signed
// link that works for 24 hours. At most one export a day per workspace; everything is audited. The archive is built
// without loading the workspace into memory: each table is COPYed straight from Postgres into the ZIP stream, which
// is written to a Postgres large object (core-api streams what core-worker wrote; no shared disk). close.go holds
// "Close workspace" and wires both into the module (initPrivacy, privacyRoutes).

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// Job kinds of the privacy requests.
const (
	JobWorkspaceExport = "identity.workspace_export"       // one export (payload exportPayload)
	JobExpireExports   = "identity.privacy_expire_exports" // hourly: unlink archives past their 24 hours
)

const (
	exportLinkTTL  = 24 * time.Hour // how long the signed link works after the archive is ready
	exportInterval = 24 * time.Hour // at most one export per workspace in this window
	exportFormat   = "csv"
)

// WorkspaceExport is an export as the console sees it (GET /v1/identity/privacy, POST /v1/identity/privacy/exports).
type WorkspaceExport struct {
	ID          uuid.UUID  `json:"id"`
	Status      string     `json:"status"` // pending | running | ready | failed | expired
	RequestedAt time.Time  `json:"requested_at"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	SizeBytes   int64      `json:"size_bytes"`
	RowCount    int64      `json:"row_count"`
	Modules     []string   `json:"modules"`
	// DownloadURL is the signed link, present while the archive is ready and its 24 hours have not passed.
	DownloadURL string `json:"download_url,omitempty"`
	Error       string `json:"error,omitempty"`
}

type exportPayload struct {
	ExportID uuid.UUID `json:"export_id"`
	TenantID uuid.UUID `json:"tenant_id"`
}

// exportRow is identity.workspace_exports.
type exportRow struct {
	ID          uuid.UUID
	TenantID    uuid.UUID
	RequestedBy uuid.UUID
	Status      string
	RequestedAt time.Time
	StartedAt   *time.Time
	FinishedAt  *time.Time
	ExpiresAt   *time.Time
	ArchiveOID  *uint32
	SizeBytes   int64
	RowCount    int64
	Modules     []string
	Error       string
	UpdatedAt   time.Time
}

const exportCols = `id, tenant_id, requested_by, status, requested_at, started_at, finished_at, expires_at, archive_oid,
	size_bytes, row_count, modules, error, updated_at`

func scanExport(row pgx.Row) (exportRow, error) {
	var x exportRow
	var mods []byte
	err := row.Scan(&x.ID, &x.TenantID, &x.RequestedBy, &x.Status, &x.RequestedAt, &x.StartedAt, &x.FinishedAt, &x.ExpiresAt,
		&x.ArchiveOID, &x.SizeBytes, &x.RowCount, &mods, &x.Error, &x.UpdatedAt)
	if err != nil {
		return x, err
	}
	x.Modules = []string{}
	_ = json.Unmarshal(mods, &x.Modules)
	return x, nil
}

func (store) insertExport(ctx context.Context, tx pgx.Tx, x exportRow) error {
	_, err := tx.Exec(ctx, `INSERT INTO identity.workspace_exports (id, tenant_id, requested_by, status, requested_at, modules, updated_at)
		VALUES ($1, $2, $3, $4, $5, '[]', $5)`, x.ID, x.TenantID, x.RequestedBy, x.Status, x.RequestedAt)
	return err
}

// exportByID loads one export of the current tenant (tenant transaction) or of any tenant (platform transaction).
func (store) exportByID(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (exportRow, error) {
	q := `SELECT ` + exportCols + ` FROM identity.workspace_exports WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	x, err := scanExport(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return x, apperr.NotFound("export", id)
	}
	return x, err
}

// latestExport is the current tenant's most recent export (tenant transaction); ok=false when none.
func (store) latestExport(ctx context.Context, tx pgx.Tx) (exportRow, bool, error) {
	x, err := scanExport(tx.QueryRow(ctx, `SELECT `+exportCols+` FROM identity.workspace_exports ORDER BY requested_at DESC, id LIMIT 1`))
	if errors.Is(err, pgx.ErrNoRows) {
		return x, false, nil
	}
	return x, err == nil, err
}

func (store) updateExport(ctx context.Context, tx pgx.Tx, x exportRow) error {
	mods, _ := json.Marshal(x.Modules)
	_, err := tx.Exec(ctx, `UPDATE identity.workspace_exports SET status=$2, started_at=$3, finished_at=$4, expires_at=$5, archive_oid=$6,
		size_bytes=$7, row_count=$8, modules=$9, error=$10, updated_at=$11 WHERE id = $1`,
		x.ID, x.Status, x.StartedAt, x.FinishedAt, x.ExpiresAt, x.ArchiveOID, x.SizeBytes, x.RowCount, mods, x.Error, x.UpdatedAt)
	return err
}

// listExports is every workspace's recent exports, newest first (platform transaction; ops).
func (store) listExports(ctx context.Context, tx pgx.Tx, limit int) ([]exportRow, error) {
	rows, err := tx.Query(ctx, `SELECT `+exportCols+` FROM identity.workspace_exports ORDER BY requested_at DESC, id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []exportRow
	for rows.Next() {
		x, err := scanExport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// expiredExports lists the ready exports whose link has passed (platform transaction).
func (store) expiredExports(ctx context.Context, tx pgx.Tx, now time.Time) ([]exportRow, error) {
	rows, err := tx.Query(ctx, `SELECT `+exportCols+` FROM identity.workspace_exports WHERE status = $1 AND expires_at < $2 LIMIT 500`,
		contracts.ExportReady, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []exportRow
	for rows.Next() {
		x, err := scanExport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// unlinkArchive frees the large object of an export (best effort: an archive already gone is fine).
func unlinkArchive(ctx context.Context, tx pgx.Tx, oid *uint32) {
	if oid == nil {
		return
	}
	los := db.Unwrap(tx).LargeObjects()
	_ = los.Unlink(ctx, *oid)
}

// requireOwnerUser admits a signed-in owner (a person, never an API key or a connected assistant) to the privacy
// requests: exporting or closing a workspace is the owner's own decision.
func requireOwnerUser(p httpx.Principal) error {
	if p.IsAPIKey() || p.UserID == uuid.Nil {
		return apperr.Forbidden("user_required", "sign in as a person: API keys and connected assistants cannot make privacy requests")
	}
	if p.TenantID == uuid.Nil {
		return apperr.Forbidden("tenant_required", "choose a workspace first")
	}
	if !p.HasRole(rbac.Owner) {
		return apperr.Forbidden("owner_required", "only a workspace owner can make privacy requests")
	}
	return nil
}

// RequestExport is POST /v1/identity/privacy/exports: queues one export of the owner's workspace (409 export_too_soon
// within 24 hours of the previous request, with next_allowed_at).
func (s *service) RequestExport(ctx context.Context, p httpx.Principal) (WorkspaceExport, error) {
	if err := requireOwnerUser(p); err != nil {
		return WorkspaceExport{}, err
	}
	now := s.d.Clock.Now()
	var x exportRow
	err := s.d.DB.InTenantTx(ctx, p.TenantID, func(tx pgx.Tx) error {
		last, ok, err := s.st.latestExport(ctx, tx)
		if err != nil {
			return err
		}
		if ok && last.Status != contracts.ExportFailed && now.Sub(last.RequestedAt) < exportInterval {
			next := last.RequestedAt.Add(exportInterval)
			return apperr.Conflict("export_too_soon", fmt.Sprintf("one export a day: the next one can be requested at %s", next.UTC().Format(time.RFC3339))).
				WithMeta("next_allowed_at", next.UTC().Format(time.RFC3339)).WithMeta("export_id", last.ID.String())
		}
		x = exportRow{ID: ids.New(), TenantID: p.TenantID, RequestedBy: p.UserID, Status: contracts.ExportPending, RequestedAt: now, Modules: []string{}}
		if err := s.st.insertExport(ctx, tx, x); err != nil {
			return err
		}
		if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobWorkspaceExport, TenantID: &p.TenantID, RunAt: now,
			UniqueKey: JobWorkspaceExport + ":" + x.ID.String(), Payload: jobs.MustJSON(exportPayload{ExportID: x.ID, TenantID: p.TenantID})}); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.workspace.export_requested", Resource: "identity.workspace_export",
			ResourceID: x.ID.String(), After: map[string]any{"status": x.Status}})
	})
	if err != nil {
		return WorkspaceExport{}, err
	}
	return s.exportView(x, now), nil
}

// latestExportView is the workspace's most recent export for GET /v1/identity/privacy (nil when none).
func (s *service) latestExportView(ctx context.Context, tenantID uuid.UUID) (*WorkspaceExport, error) {
	var out *WorkspaceExport
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		x, ok, err := s.st.latestExport(ctx, tx)
		if err != nil || !ok {
			return err
		}
		v := s.exportView(x, s.d.Clock.Now())
		out = &v
		return nil
	})
	return out, err
}

func (s *service) exportView(x exportRow, now time.Time) WorkspaceExport {
	v := WorkspaceExport{ID: x.ID, Status: x.Status, RequestedAt: x.RequestedAt, FinishedAt: x.FinishedAt, ExpiresAt: x.ExpiresAt,
		SizeBytes: x.SizeBytes, RowCount: x.RowCount, Modules: x.Modules, Error: x.Error}
	if v.Modules == nil {
		v.Modules = []string{}
	}
	if x.Status == contracts.ExportReady && x.ExpiresAt != nil && now.Before(*x.ExpiresAt) {
		v.DownloadURL = s.exportDownloadURL(x.ID, *x.ExpiresAt)
	} else if x.Status == contracts.ExportReady {
		v.Status = contracts.ExportExpired // the hourly job has not unlinked it yet; the link is dead already
	}
	return v
}

// --- the signed link -----------------------------------------------------------------------------------------------

// exportSig signs (export id, expiry) with a link secret: the link is a capability that core can re-derive at any
// time (the console shows it again, the email names it) without storing a token; verification tries the previous
// secrets too (OWLETLY_LINK_SECRET_PREVIOUS, a rotation).
func exportSig(secret string, id uuid.UUID, exp int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("identity.workspace_export:" + id.String() + ":" + strconv.FormatInt(exp, 10)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *service) exportDownloadURL(id uuid.UUID, expiresAt time.Time) string {
	exp := expiresAt.Unix()
	return fmt.Sprintf("%s/public/v1/identity/privacy/exports/%s/download?exp=%d&sig=%s", strings.TrimRight(s.d.Config.APIBaseURL(), "/"),
		id, exp, exportSig(s.d.Config.LinkSecret, id, exp))
}

func (s *service) verifyExportSig(id uuid.UUID, exp int64, sig string) bool {
	ok := false
	for _, secret := range append([]string{s.d.Config.LinkSecret}, s.d.Config.LinkSecretPrevious...) {
		if hmac.Equal([]byte(exportSig(secret, id, exp)), []byte(sig)) {
			ok = true // keep going: constant work whatever matches
		}
	}
	return ok
}

// downloadExport is GET /public/v1/identity/privacy/exports/{id}/download?exp=&sig= (no session: the link is the
// capability). Every refusal is the same 404, whatever the reason (no export, bad signature, expired, not ready), so
// the public route never says whether an export id exists; the per-IP public rate limit applies.
func (m *Module) downloadExport(w http.ResponseWriter, r *http.Request) error {
	s, rctx := m.svc, r.Context()
	notFound := apperr.NotFound("export", "link")
	id, err := uuid.Parse(strings.TrimSpace(chi.URLParam(r, "id")))
	if err != nil {
		return notFound
	}
	exp, err := strconv.ParseInt(r.URL.Query().Get("exp"), 10, 64)
	if err != nil || !s.verifyExportSig(id, exp, r.URL.Query().Get("sig")) {
		return notFound
	}
	now := s.d.Clock.Now()
	if now.Unix() >= exp {
		return notFound
	}
	return s.d.DB.InPlatformReadTx(rctx, func(tx pgx.Tx) error {
		x, err := s.st.exportByID(rctx, tx, id, false)
		if err != nil || x.Status != contracts.ExportReady || x.ArchiveOID == nil || x.ExpiresAt == nil || x.ExpiresAt.Unix() != exp {
			return notFound
		}
		los := db.Unwrap(tx).LargeObjects()
		obj, err := los.Open(rctx, *x.ArchiveOID, pgx.LargeObjectModeRead)
		if err != nil {
			return notFound
		}
		defer func() { _ = obj.Close() }()
		slug := "workspace"
		if t, err := s.d.Platform.Tenancy.GetTenant(rctx, x.TenantID); err == nil && t.Slug != "" {
			slug = t.Slug
		}
		if err := s.d.Audit.RecordStandalone(rctx, audit.Entry{TenantID: &x.TenantID, Action: "identity.workspace.export_downloaded",
			Resource: "identity.workspace_export", ResourceID: x.ID.String(), Actor: audit.System("public-link"), IP: httpx.ClientIP(rctx), At: now}); err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Length", strconv.FormatInt(x.SizeBytes, 10))
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="owletly-export-%s-%s.zip"`, safeFilename(slug), x.RequestedAt.UTC().Format("2006-01-02")))
		w.Header().Set("Cache-Control", "private, no-store")
		w.WriteHeader(http.StatusOK)
		_, err = io.Copy(w, bufio.NewReaderSize(obj, 1<<20))
		return err // the headers left already: a broken download is the client's to retry
	})
}

var unsafeFilename = regexp.MustCompile(`[^a-z0-9-]+`)

func safeFilename(s string) string {
	s = unsafeFilename.ReplaceAllString(strings.ToLower(s), "-")
	if s == "" {
		return "workspace"
	}
	return s
}

// --- the job --------------------------------------------------------------------------------------------------------

// runWorkspaceExport builds one archive. At-least-once: a retry rebuilds the archive (the previous object is
// unlinked); a failure after the last attempt is recorded on the export so the owner sees it.
func (s *service) runWorkspaceExport(ctx context.Context, j jobs.Job) error {
	var p exportPayload
	if err := j.Decode(&p); err != nil || p.ExportID == uuid.Nil || p.TenantID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("identity: export payload: %v", err))
	}
	now := s.d.Clock.Now()
	var x exportRow
	err := s.d.DB.InTenantTx(ctx, p.TenantID, func(tx pgx.Tx) error {
		var err error
		if x, err = s.st.exportByID(ctx, tx, p.ExportID, true); err != nil {
			return err
		}
		if x.Status == contracts.ExportReady || x.Status == contracts.ExportExpired {
			return nil
		}
		unlinkArchive(ctx, tx, x.ArchiveOID) // a retry: the half-written archive of the previous attempt
		x.ArchiveOID, x.Status, x.StartedAt, x.UpdatedAt = nil, contracts.ExportRunning, &now, now
		return s.st.updateExport(ctx, tx, x)
	})
	if err != nil {
		if apperr.IsNotFound(err) {
			return jobs.Permanent(err) // the workspace closed meanwhile
		}
		return err
	}
	if x.Status != contracts.ExportRunning {
		return nil
	}
	res, buildErr := s.buildExport(ctx, p.TenantID)
	expires, err := s.recordExport(ctx, j, p, res, buildErr)
	if err != nil {
		return err
	}
	if buildErr != nil {
		return fmt.Errorf("identity: workspace export %s: %w", p.ExportID, buildErr)
	}
	s.noticeExportReady(ctx, p.TenantID, expires)
	return nil
}

// recordExport writes the outcome of a build on the export row and returns when the link expires. An archive that
// was built but cannot be recorded (the row gone, the database away) is unlinked again: no row would hold its oid, so
// nothing would ever free it. The job's retry rebuilds it.
func (s *service) recordExport(ctx context.Context, j jobs.Job, p exportPayload, res exportResult, buildErr error) (time.Time, error) {
	finished := s.d.Clock.Now()
	exp := finished.Add(exportLinkTTL)
	err := s.d.DB.InTenantTx(ctx, p.TenantID, func(tx pgx.Tx) error {
		x, err := s.st.exportByID(ctx, tx, p.ExportID, true)
		if err != nil {
			return err
		}
		x.UpdatedAt = finished
		if buildErr != nil {
			if j.IsLastAttempt() {
				x.Status, x.Error = contracts.ExportFailed, "the export could not be built; ask for it again or write to privacy@"
			}
			return s.st.updateExport(ctx, tx, x)
		}
		x.Status, x.FinishedAt, x.ExpiresAt, x.ArchiveOID, x.SizeBytes, x.RowCount, x.Modules, x.Error = contracts.ExportReady, &finished, &exp, &res.oid, res.size, res.rows, res.modules, ""
		if err := s.st.updateExport(ctx, tx, x); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &p.TenantID, Action: "identity.workspace.export_ready", Resource: "identity.workspace_export",
			ResourceID: x.ID.String(), Actor: audit.System("identity"), At: finished,
			After: map[string]any{"size_bytes": res.size, "rows": res.rows, "modules": res.modules, "expires_at": exp.UTC().Format(time.RFC3339)}})
	})
	if err != nil && buildErr == nil {
		oid := res.oid
		_ = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error { unlinkArchive(ctx, tx, &oid); return nil })
	}
	return exp, err
}

// noticeExportReady tells the owners the archive is ready (best effort; the link itself stays in the console, never
// in the email).
func (s *service) noticeExportReady(ctx context.Context, tenantID uuid.UUID, expires time.Time) {
	n, ok := s.notifier()
	if !ok {
		return
	}
	when := expires.UTC().Format("2006-01-02 15:04") + " UTC"
	if _, err := n.Notify(ctx, tenantID, contracts.Notice{Template: "generic_alert", Audience: contracts.NoticeOwners,
		DedupeKey: "identity.export_ready:" + tenantID.String() + ":" + expires.UTC().Format(time.RFC3339),
		Data: map[string]string{
			"title":        "Your workspace export is ready",
			"title_bn":     "আপনার ওয়ার্কস্পেস এক্সপোর্ট প্রস্তুত",
			"body":         "The archive you asked for is ready. Download it from Settings → Privacy in the console; the link works until " + when + ".",
			"body_bn":      "আপনার চাওয়া আর্কাইভটি প্রস্তুত। কনসোলের Settings → Privacy থেকে ডাউনলোড করুন; লিংকটি " + when + " পর্যন্ত কাজ করবে।",
			"action_path":  "/settings/privacy",
			"action_label": "Open Privacy settings",
		}}); err != nil {
		s.d.Log.Warn("identity: owners not told the export is ready", "tenant", tenantID, "code", apperr.From(err).Code)
	}
}

// runExpireExports unlinks the archives whose 24 hours passed (hourly).
func (s *service) runExpireExports(ctx context.Context, _ jobs.Job) error {
	now := s.d.Clock.Now()
	return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		expired, err := s.st.expiredExports(ctx, tx, now)
		if err != nil {
			return err
		}
		for _, x := range expired {
			unlinkArchive(ctx, tx, x.ArchiveOID)
			x.ArchiveOID, x.Status, x.UpdatedAt = nil, contracts.ExportExpired, now
			if err := s.st.updateExport(ctx, tx, x); err != nil {
				return err
			}
		}
		return nil
	})
}

// --- building the archive --------------------------------------------------------------------------------------------

type exportResult struct {
	oid     uint32
	size    int64
	rows    int64
	modules []string
}

// buildExport writes the workspace's archive into a new large object and returns it. The object is written inside a
// tenant transaction on one connection; each table is COPYed, on a second connection (a tenant read transaction, so
// RLS applies on top of the WHERE tenant_id), straight into the ZIP stream: no table is ever held in memory.
func (s *service) buildExport(ctx context.Context, tenantID uuid.UUID) (exportResult, error) {
	var res exportResult
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		los := db.Unwrap(tx).LargeObjects()
		oid, err := los.Create(ctx, 0)
		if err != nil {
			return fmt.Errorf("create archive: %w", err)
		}
		obj, err := los.Open(ctx, oid, pgx.LargeObjectModeWrite)
		if err != nil {
			return fmt.Errorf("open archive: %w", err)
		}
		bw := bufio.NewWriterSize(obj, 1<<20)
		cw := &countingWriter{w: bw}
		rows, modules, err := s.writeArchive(ctx, tenantID, cw)
		if err != nil {
			_ = obj.Close()
			return err
		}
		if err := bw.Flush(); err != nil {
			return err
		}
		if err := obj.Close(); err != nil {
			return err
		}
		res = exportResult{oid: oid, size: cw.n, rows: rows, modules: modules}
		return nil
	})
	return res, err
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// exportTable is one table of the archive.
type exportTable struct {
	Name     string   `json:"table"`
	Rows     int64    `json:"rows"`
	Columns  []string `json:"columns"`
	Excluded []string `json:"excluded_columns,omitempty"` // secrets and binary blobs, never exported
}

type exportModule struct {
	Module string        `json:"module"`
	Tables []exportTable `json:"tables"`
}

// writeArchive writes the ZIP: <module>/<table>.csv for every table with a tenant_id column, <module>/manifest.json,
// and manifest.json at the root.
func (s *service) writeArchive(ctx context.Context, tenantID uuid.UUID, w io.Writer) (int64, []string, error) {
	zw := zip.NewWriter(w)
	var total int64
	var manifest []exportModule
	for _, m := range s.d.Platform.Registry.Manifests() {
		tables, err := s.exportTablesOf(ctx, tenantID, m.ID)
		if err != nil {
			return 0, nil, err
		}
		if len(tables) == 0 {
			continue
		}
		em := exportModule{Module: m.ID}
		for _, t := range tables {
			f, err := zw.CreateHeader(&zip.FileHeader{Name: m.ID + "/" + t.Name + ".csv", Method: zip.Deflate, Modified: s.d.Clock.Now()})
			if err != nil {
				return 0, nil, err
			}
			n, err := s.copyTable(ctx, tenantID, m.ID, t, f)
			if err != nil {
				return 0, nil, fmt.Errorf("%s.%s: %w", m.ID, t.Name, err)
			}
			t.Rows = n
			total += n
			em.Tables = append(em.Tables, t)
		}
		if err := writeJSONEntry(zw, m.ID+"/manifest.json", em, s.d.Clock.Now()); err != nil {
			return 0, nil, err
		}
		manifest = append(manifest, em)
	}
	modules := make([]string, 0, len(manifest))
	for _, em := range manifest {
		modules = append(modules, em.Module)
	}
	root := map[string]any{"workspace_id": tenantID, "exported_at": s.d.Clock.Now().UTC(), "format": exportFormat, "modules": manifest,
		"notes": "One CSV per table (UTF-8, header row, Postgres CSV quoting). Secrets, credentials and binary blobs are left out; " +
			"operational tables (jobs, outbox, settings), sessions and the stored copies of the emails and SMS Owletly sent you " +
			"(they carry sign-in and confirmation links) are not part of an export. Owletly's own invoices to you are in billing/."}
	if err := writeJSONEntry(zw, "manifest.json", root, s.d.Clock.Now()); err != nil {
		return 0, nil, err
	}
	return total, modules, zw.Close()
}

func writeJSONEntry(zw *zip.Writer, name string, v any, at time.Time) error {
	f, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: at})
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// excludedTables never go into an export: operational rows, session material, and the stored copies of the emails
// and SMS Owletly sent (notify.messages: the capability links of a queued message wait in its links column until it is
// sent, and older rows kept them in the body: closure confirmations, password resets, verification links of staff
// accounts; identity.md §3).
var excludedTables = map[string]bool{
	"identity.workspace_exports": true, "identity.oauth_codes": true, "identity.oauth_tokens": true,
	"notify.messages": true,
}

// excludedColumn reports a column that never goes into an export: secrets, their digests, sealed material and binary
// blobs (by name; bytea columns are excluded by type as well).
func excludedColumn(name, dataType string) bool {
	if dataType == "bytea" {
		return true
	}
	n := strings.ToLower(name)
	switch n {
	case "password", "password_hash", "secret", "token", "pin", "otp", "hash", "digest", "pepper", "credentials", "private_key", "sealed":
		return true
	}
	for _, suffix := range []string{"_hash", "_digest", "_secret", "_token", "_hmac", "_pin", "_otp", "_pepper", "_sealed", "_credential", "_credentials", "_private_key"} {
		if strings.HasSuffix(n, suffix) {
			return true
		}
	}
	for _, prefix := range []string{"sealed_", "secret_", "encrypted_", "password_"} {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

var plainIdent = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// exportTablesOf lists the module's tables with a tenant_id column and their exportable columns (schema = module id).
func (s *service) exportTablesOf(ctx context.Context, tenantID uuid.UUID, moduleID string) ([]exportTable, error) {
	if !plainIdent.MatchString(moduleID) || moduleID == "platform" {
		return nil, nil
	}
	var out []exportTable
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.table_name, c.column_name, c.data_type FROM information_schema.columns c
			JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name AND t.table_type = 'BASE TABLE'
			WHERE c.table_schema = $1 AND EXISTS (SELECT 1 FROM information_schema.columns k
				WHERE k.table_schema = c.table_schema AND k.table_name = c.table_name AND k.column_name = 'tenant_id')
			ORDER BY c.table_name, c.ordinal_position`, moduleID)
		if err != nil {
			return err
		}
		defer rows.Close()
		var cur *exportTable
		for rows.Next() {
			var table, col, typ string
			if err := rows.Scan(&table, &col, &typ); err != nil {
				return err
			}
			if excludedTables[moduleID+"."+table] || !plainIdent.MatchString(table) || !plainIdent.MatchString(col) {
				continue
			}
			if cur == nil || cur.Name != table {
				out = append(out, exportTable{Name: table})
				cur = &out[len(out)-1]
			}
			if excludedColumn(col, typ) {
				cur.Excluded = append(cur.Excluded, col)
			} else {
				cur.Columns = append(cur.Columns, col)
			}
		}
		return rows.Err()
	})
	return out, err
}

// copyTable streams one table's rows of the workspace as CSV into w (COPY ... TO STDOUT on a tenant read transaction:
// the WHERE and RLS both scope it) and returns the row count.
func (s *service) copyTable(ctx context.Context, tenantID uuid.UUID, moduleID string, t exportTable, w io.Writer) (int64, error) {
	if len(t.Columns) == 0 {
		return 0, nil
	}
	cols := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		cols[i] = pgx.Identifier{c}.Sanitize()
	}
	q := fmt.Sprintf(`COPY (SELECT %s FROM %s WHERE tenant_id = '%s') TO STDOUT WITH (FORMAT csv, HEADER true)`,
		strings.Join(cols, ", "), pgx.Identifier{moduleID, t.Name}.Sanitize(), tenantID.String())
	var n int64
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := db.Unwrap(tx).Conn().PgConn().CopyTo(ctx, w, q)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		return nil
	})
	return n, err
}

// listExportsForOps is contracts.PrivacyOps.ListWorkspaceExports.
func (s *service) listExportsForOps(ctx context.Context, limit int) ([]contracts.WorkspaceExportView, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	out := []contracts.WorkspaceExportView{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := s.st.listExports(ctx, tx, limit)
		if err != nil {
			return err
		}
		for _, x := range rows {
			out = append(out, contracts.WorkspaceExportView{ID: x.ID, WorkspaceID: x.TenantID, Status: x.Status, RequestedBy: x.RequestedBy,
				RequestedAt: x.RequestedAt, FinishedAt: x.FinishedAt, ExpiresAt: x.ExpiresAt, SizeBytes: x.SizeBytes, RowCount: x.RowCount,
				Modules: x.Modules, Error: x.Error})
		}
		return nil
	})
	return out, err
}
