// Package edu is owlEDU, the Owletly merchant academy (ADR-0023, D-663): short guided lessons in Bangla and
// English for business owners and their teams, product-specific contextual tips and per-user progress.
//
// Content (courses → lessons, optional short quizzes with server-side answer checking) is GLOBAL and authored by
// the Owletly team: edu provides contracts.Academy, which the ops control plane exposes on /ops/v1/edu to platform
// administrators. The content tables have no tenant_id; forced RLS lets any transaction read published rows and
// only InPlatformTx (app.bypass_rls) read drafts or write (migrations/0002_academy.sql). Progress, quiz attempts,
// course completions, learning days and dismissed tips are per user per workspace under tenant RLS.
//
// A built-in starter academy (starter_content.go, StarterVersion) is installed by the action
// edu.reseed_starter_content, by `owletly seed`, and by workers at start when auto_install_starter is on and the
// installed version is older.
package edu

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the edu module.
type Module struct {
	deps *module.Deps
	svc  *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

const uuidPattern = "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "edu",
		Name:      "owlEDU · Academy",
		Tagline:   "Short lessons in Bangla and English, tips where you work and progress for your whole team",
		Color:     "#1D85C4",
		Version:   "0.1.0",
		Tier:      module.TierSuite,
		DependsOn: []string{"identity"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "Open the academy, take lessons and quizzes and keep your own progress (every role)"},
			{Key: PermManage, Description: "Author academy courses and lessons (Owletly team only: platform administrators on /ops/v1/edu with ops.edu.manage; grants nothing inside a workspace)"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults()},
		Flags: []module.FlagSpec{
			{Key: FlagTips, Description: "Contextual owlEDU tips on product screens (GET /v1/edu/tips); off = no tips, the academy stays", Default: true},
			{Key: FlagQuizzes, Description: "Lesson quizzes (shown without answers, graded on the server); off = lessons without quizzes", Default: true},
		},
		Actions: []module.ActionSpec{
			{Key: ActionReseed, Title: "Install or refresh the starter academy",
				Description: "Installs the built-in starter courses and lessons that are missing (published). When the installed starter is older " +
					"than this version, it also gives the new text to starter courses and lessons nobody has edited since the starter wrote them " +
					"(their status and order are kept). With overwrite, it restores the starter text of every existing starter course and lesson, " +
					"operator edits included (their status and order are kept). Authored content is never touched.",
				Scope: module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
					"overwrite": map[string]any{"type": "boolean", "default": false, "description": "Also restore the starter text of starter content an operator edited (their edits are lost)"},
				}}},
			{Key: ActionResetProgress, Title: "Reset a member's learning progress",
				Description: "Deletes one member's owlEDU progress in this workspace: lessons, quiz attempts, course completions, streak days and dismissed tips. Cannot be undone.",
				Dangerous:   true, Scope: module.ScopeTenant,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"user_id"}, "properties": map[string]any{
					"user_id": map[string]any{"type": "string", "pattern": uuidPattern, "description": "The member's user id"},
				}}},
		},
		Publishes: publishedEvents(),
		Metrics:   []string{"edu_lessons_completed_total", "edu_courses_completed_total", "edu_quiz_attempts_total", "edu_tips_served_total"},
	}
}

// Migrations implements module.Module.
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service and provides contracts.Academy (authoring, for ops).
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d)
	ports.ProvideAs[contracts.Academy](d.Ports, ModuleID, academyPort{s: m.svc})
	return nil
}

// Routes implements module.Router (/v1/edu).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// Start implements module.Starter (worker role): installs a newer starter academy once, then waits.
func (m *Module) Start(ctx context.Context) error {
	sctx, cancel := context.WithTimeout(ctx, time.Minute)
	if _, err := m.svc.ensureStarter(sctx); err != nil && ctx.Err() == nil {
		m.deps.Log.Error("edu: starter academy install failed (retry with the action edu.reseed_starter_content)", "err", err)
	}
	cancel()
	<-ctx.Done()
	return nil
}

// RunAction implements module.ActionRunner (input validated, confirmation enforced and the call audited by the
// platform).
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	switch call.Key {
	case ActionReseed:
		var in struct {
			Overwrite bool `json:"overwrite"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.installStarter(ctx, in.Overwrite)
	case ActionResetProgress:
		if call.TenantID == nil || *call.TenantID == uuid.Nil {
			return nil, apperr.BadRequest("tenant_required", "edu.reset_user_progress is tenant-scoped")
		}
		var in struct {
			UserID uuid.UUID `json:"user_id"`
		}
		if err := call.DecodeInput(&in); err != nil || in.UserID == uuid.Nil {
			return nil, apperr.BadRequest("invalid_input", "user_id must be a user id")
		}
		return m.svc.ResetUser(ctx, *call.TenantID, in.UserID)
	}
	return nil, apperr.NotFound("action", call.Key)
}

// Health implements module.HealthChecker: database reachability and the size of the published academy.
func (m *Module) Health(ctx context.Context) module.Health {
	if m.deps == nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"error": "not initialised"}}
	}
	hctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var courses, lessons, installed int
	err := m.deps.DB.InPlatformReadTx(hctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(hctx, `SELECT (SELECT count(*) FROM edu.courses WHERE status = 'published'),
			(SELECT count(*) FROM edu.lessons WHERE status = 'published')`).Scan(&courses, &lessons); err != nil {
			return err
		}
		var err error
		installed, _, err = m.svc.st.starterState(hctx, tx)
		return err
	})
	if err != nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"db": err.Error()}}
	}
	details := map[string]any{"db": "ok", "published_courses": courses, "published_lessons": lessons,
		"starter_version": StarterVersion, "installed_starter": installed}
	if lessons == 0 {
		details["note"] = "the academy is empty: run the action edu.reseed_starter_content"
		return module.Health{Status: module.HealthDegraded, Details: details}
	}
	return module.Health{Status: module.HealthOK, Details: details}
}

// Seed implements module.Seeder (`owletly seed`): installs the starter academy and gives the demo workspace's
// owner some progress (two lessons done, a passed quiz, a two-day streak).
func (m *Module) Seed(ctx context.Context, _ *module.Deps, tenantID uuid.UUID) error {
	return m.svc.seed(ctx, tenantID)
}
