package identity

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Test exports of the privacy requests (export.go, close.go).

// SetPurgeDB makes d the owner connection workspace purges run on (tests open one with db.Options{Admin: true}).
func SetPurgeDB(m module.Module, d *db.DB) { m.(*Module).svc.purge = &purgeConn{db: d} }

// SetPurgeUnavailable makes every purge wait for the owner connection (the worker without OWLETLY_MIGRATE_DATABASE_URL).
func SetPurgeUnavailable(m module.Module) {
	m.(*Module).svc.purge = &purgeConn{open: func(context.Context) (*db.DB, error) {
		return nil, errors.New("no owner url (test)")
	}}
}

// RunPurgeDue runs the hourly purge job once.
func RunPurgeDue(ctx context.Context, m module.Module) error {
	return m.(*Module).svc.runPurgeDue(ctx, jobs.Job{})
}

// RunExpireExports runs the hourly export-expiry job once.
func RunExpireExports(ctx context.Context, m module.Module) error {
	return m.(*Module).svc.runExpireExports(ctx, jobs.Job{})
}

// ClosureKeep is the list of tables a closed workspace leaves behind.
func ClosureKeep() []string { return append([]string(nil), closureKeep...) }

// BuildExportArchive builds a workspace's archive (the large object) without an export row, for the test of a build
// whose row cannot be recorded afterwards.
func BuildExportArchive(ctx context.Context, m module.Module, tenantID uuid.UUID) (uint32, error) {
	res, err := m.(*Module).svc.buildExport(ctx, tenantID)
	return res.oid, err
}

// RecordExport records a built archive on the export row exportID (which may not exist: the archive is then unlinked).
func RecordExport(ctx context.Context, m module.Module, tenantID, exportID uuid.UUID, oid uint32) error {
	_, err := m.(*Module).svc.recordExport(ctx, jobs.Job{}, exportPayload{ExportID: exportID, TenantID: tenantID}, exportResult{oid: oid, size: 1, rows: 1}, nil)
	return err
}
