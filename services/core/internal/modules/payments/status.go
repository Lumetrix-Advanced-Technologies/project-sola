package payments

// Live rails (beta plan A5; ADR-0021 §9: a recorded sandbox run per adapter before any live traffic). The flag
// payments.live_mode lets live credentials take real money, but money goes live one RAIL at a time: an operator opens a
// rail by naming the sandbox run that qualifies it — the run's heading in kb/logbook/sandbox-runs.md, pasted into the
// payload of the global ops action payments.open_live_rail — and `owletly alpha status` reports one gate per rail
// (gates.go): payments.live_mode on with a rail that has no recorded run blocks graduation. payments.close_live_rail
// withdraws a rail's record (the flag stays as it is; the gate blocks again). The record lives in
// platform.module_settings under its own id (like the alpha graduation marker, platform/alpha), global scope, so the
// ops settings screens never show or reset it. Nothing here moves money: the flag and the credentials' mode still do
// (providers.go liveAllowed / modeOf); the record is what the gates and the operators read.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Ops actions of the live rails (manifest: module.go, liveRailActionSpecs).
const (
	ActionOpenLiveRail  = "payments.open_live_rail"
	ActionCloseLiveRail = "payments.close_live_rail"
)

// liveRailsMarker is the platform.module_settings row (global scope) the live-rail records live in. No module has
// this id, so the ops settings screens never show or reset it.
const liveRailsMarker = "payments.live_rails"

// Sandbox-run reference bounds and reason bounds (the reason is optional on open, required on close).
const (
	sandboxRunMaxLen   = 300
	liveRailReasonMin  = 3
	liveRailReasonMax  = 500
	liveRailActorMax   = 200
	sandboxRunDateForm = "2006-01-02"
)

// sandboxRunRe is the heading format of kb/logbook/sandbox-runs.md without its `## `: `YYYY-MM-DD <provider> — <what>`
// (an em dash, an en dash or a hyphen between the provider and the description; the provider is the rail's adapter
// name). The log's own template asks for exactly this heading so the entries can be listed.
var sandboxRunRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}) ([a-z][a-z0-9_]*) [—–-] (.+)$`)

// LiveRail is one rail an operator opened for live money by naming its recorded sandbox run.
type LiveRail struct {
	Provider   string    `json:"provider"`
	SandboxRun string    `json:"sandbox_run"` // the run's heading in kb/logbook/sandbox-runs.md
	Reason     string    `json:"reason,omitempty"`
	OpenedBy   string    `json:"opened_by"`
	OpenedAt   time.Time `json:"opened_at"`
}

// sandboxRunDateSlack is how far past the UTC date a run's heading may be dated. The heading carries the operator's
// local date (the logbook is written by hand), and an operator east of UTC — Dhaka at UTC+6, Sydney at UTC+11 — records
// and opens today's run before the UTC date has caught up; without the slack a heading dated today in Dhaka is "in the
// future" until 06:00 there. One day covers every time zone; a heading dated further ahead is still refused.
const sandboxRunDateSlack = 24 * time.Hour

// ParseSandboxRun validates a sandbox-run reference for provider: the heading `YYYY-MM-DD <provider> — <what>` of
// kb/logbook/sandbox-runs.md (a leading `## ` is accepted and dropped), dated no later than now's UTC date plus
// sandboxRunDateSlack, naming this provider. It returns the normalised reference.
func ParseSandboxRun(provider, ref string, now time.Time) (string, error) {
	ref = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ref), "## "))
	if ref == "" {
		return "", apperr.Invalid("sandbox run required", apperr.Field("sandbox_run", "required",
			"the run's heading in kb/logbook/sandbox-runs.md: YYYY-MM-DD "+provider+" — <what was exercised>"))
	}
	if utf8.RuneCountInString(ref) > sandboxRunMaxLen {
		return "", apperr.Invalid("sandbox run too long", apperr.Field("sandbox_run", "too_long", fmt.Sprintf("at most %d characters", sandboxRunMaxLen)))
	}
	m := sandboxRunRe.FindStringSubmatch(ref)
	if m == nil {
		return "", apperr.Invalid("sandbox run is not a logbook heading", apperr.Field("sandbox_run", "invalid",
			"paste the run's heading from kb/logbook/sandbox-runs.md: YYYY-MM-DD "+provider+" — <what was exercised>"))
	}
	day, err := time.Parse(sandboxRunDateForm, m[1])
	if err != nil {
		return "", apperr.Invalid("sandbox run date", apperr.Field("sandbox_run", "invalid", "the heading starts with the run's date, YYYY-MM-DD"))
	}
	if day.After(now.UTC().Truncate(24 * time.Hour).Add(sandboxRunDateSlack)) {
		return "", apperr.Invalid("sandbox run date", apperr.Field("sandbox_run", "invalid", "the run's date is in the future"))
	}
	if m[2] != provider {
		return "", apperr.Invalid("sandbox run of another provider", apperr.Field("sandbox_run", "invalid",
			fmt.Sprintf("the heading names the run of %s; a run of %s is needed to open its rail", m[2], provider)))
	}
	if strings.TrimSpace(m[3]) == "" {
		return "", apperr.Invalid("sandbox run is not a logbook heading", apperr.Field("sandbox_run", "invalid", "the heading says what the run exercised"))
	}
	return ref, nil
}

func checkLiveRailReason(reason string, required bool) (string, error) {
	reason = strings.TrimSpace(reason)
	n := utf8.RuneCountInString(reason)
	switch {
	case n == 0 && !required:
		return "", nil
	case n < liveRailReasonMin:
		return "", apperr.Invalid("reason required", apperr.Field("reason", "required", fmt.Sprintf("at least %d characters", liveRailReasonMin)))
	case n > liveRailReasonMax:
		return "", apperr.Invalid("reason too long", apperr.Field("reason", "too_long", fmt.Sprintf("at most %d characters", liveRailReasonMax)))
	}
	return reason, nil
}

// liveRailProvider checks that name is a rail Flow B can use (a provider some country pack offers; never Nagad, which
// collects Owletly's own subscriptions only, D-1120).
func liveRailProvider(name string) (string, error) {
	n := strings.ToLower(strings.TrimSpace(name))
	if !slices.Contains(knownProviders(), n) {
		return "", apperr.Invalid("unknown payment provider", apperr.Field("provider", "unknown_provider",
			"one of "+strings.Join(knownProviders(), ", ")+" (Nagad collects Owletly's own subscriptions only: billing's rail, D-1120)"))
	}
	return n, nil
}

// --- the record ---------------------------------------------------------------------------------------------------------

// liveRailsTx reads the record inside a platform transaction (forUpdate locks the row for a write).
func liveRailsTx(ctx context.Context, tx pgx.Tx, forUpdate bool) (map[string]LiveRail, error) {
	q := `SELECT data FROM platform.module_settings WHERE module_id = $1 AND tenant_id IS NULL`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	var raw []byte
	err := tx.QueryRow(ctx, q, liveRailsMarker).Scan(&raw)
	out := map[string]LiveRail{}
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("payments: read the live rails: %w", err)
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("payments: the live rails record is unreadable: %w", err)
		}
	}
	for p, r := range out {
		r.Provider = p
		out[p] = r
	}
	return out, nil
}

func putLiveRailsTx(ctx context.Context, tx pgx.Tx, rails map[string]LiveRail, actor string, now time.Time) error {
	data, err := json.Marshal(rails)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by, updated_at)
		VALUES ($1, NULL, $2::jsonb, $3, $4)
		ON CONFLICT ON CONSTRAINT module_settings_scope_uq
		DO UPDATE SET data = EXCLUDED.data, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
		liveRailsMarker, data, actor, now)
	if err != nil {
		return fmt.Errorf("payments: write the live rails: %w", err)
	}
	return nil
}

// LiveRails lists the rails open for live money (by provider name): the gates, ops and the CLI read it.
func (m *Module) LiveRails(ctx context.Context) ([]LiveRail, error) { return m.svc.LiveRails(ctx) }

func (s *service) LiveRails(ctx context.Context) ([]LiveRail, error) {
	rails, err := db.PlatformRead(ctx, s.d.DB, func(tx pgx.Tx) (map[string]LiveRail, error) { return liveRailsTx(ctx, tx, false) })
	if err != nil {
		return nil, err
	}
	out := make([]LiveRail, 0, len(rails))
	for _, r := range rails {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Provider < out[j].Provider })
	return out, nil
}

// OpenLiveRail records provider as open for live money, qualified by the sandbox run named (ParseSandboxRun). Opening
// an open rail again replaces its record (a later run). Audited (payments.live_rail.opened, global).
func (s *service) OpenLiveRail(ctx context.Context, provider, sandboxRun, reason, actor string) (LiveRail, error) {
	p, err := liveRailProvider(provider)
	if err != nil {
		return LiveRail{}, err
	}
	ref, err := ParseSandboxRun(p, sandboxRun, s.now())
	if err != nil {
		return LiveRail{}, err
	}
	if reason, err = checkLiveRailReason(reason, false); err != nil {
		return LiveRail{}, err
	}
	next := LiveRail{Provider: p, SandboxRun: ref, Reason: reason, OpenedBy: truncate(orDefault(actor, "operator"), liveRailActorMax), OpenedAt: s.now()}
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rails, err := liveRailsTx(ctx, tx, true)
		if err != nil {
			return err
		}
		var before any
		if prev, found := rails[p]; found {
			before = prev
		}
		rails[p] = next
		if err := putLiveRailsTx(ctx, tx, rails, next.OpenedBy, next.OpenedAt); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "payments.live_rail.opened", Resource: "payments.live_rail", ResourceID: p,
			Before: before, After: next})
	})
	if err != nil {
		return LiveRail{}, err
	}
	return next, nil
}

// CloseLiveRail withdraws provider's record: its gate blocks again while payments.live_mode is on. The flag and the
// credentials are not touched (an operator closing a rail for real also switches the flag off, or changes the
// credentials' mode). Closing a rail that is not open changes nothing. Audited (payments.live_rail.closed).
func (s *service) CloseLiveRail(ctx context.Context, provider, reason, actor string) (bool, error) {
	p, err := liveRailProvider(provider)
	if err != nil {
		return false, err
	}
	if reason, err = checkLiveRailReason(reason, true); err != nil {
		return false, err
	}
	closed := false
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rails, err := liveRailsTx(ctx, tx, true)
		if err != nil {
			return err
		}
		prev, found := rails[p]
		if !found {
			return nil
		}
		delete(rails, p)
		now := s.now()
		if err := putLiveRailsTx(ctx, tx, rails, truncate(orDefault(actor, "operator"), liveRailActorMax), now); err != nil {
			return err
		}
		closed = true
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "payments.live_rail.closed", Resource: "payments.live_rail", ResourceID: p,
			Before: prev, After: map[string]any{"reason": reason, "closed_at": now}})
	})
	return closed, err
}

// --- ops actions ---------------------------------------------------------------------------------------------------------

// liveRailActionSpecs are the manifest entries of the live-rail actions (global scope: the rails are platform-wide).
func liveRailActionSpecs() []module.ActionSpec {
	return []module.ActionSpec{
		{Key: ActionOpenLiveRail, Title: "Open a payment rail for live money", Scope: module.ScopeGlobal, Dangerous: true,
			Description: "Records that a rail (bkash, stripe, sslcommerz) may take real money, qualified by its recorded sandbox run: paste the run's heading from kb/logbook/sandbox-runs.md (`YYYY-MM-DD <provider> — <what>`; ADR-0021 §9, beta plan A5). `owletly alpha status` reports one gate per rail: payments.live_mode on with a rail that has no recorded run blocks graduation. This action moves no money: live credentials still need the payments.live_mode flag (and the counsel items). Opening an open rail again replaces its record. Audited.",
			InputSchema: objectSchema([]any{"provider", "sandbox_run"}, map[string]any{
				"provider":    map[string]any{"type": "string", "enum": anyList(knownProviders())},
				"sandbox_run": map[string]any{"type": "string", "minLength": 14, "maxLength": sandboxRunMaxLen, "description": "The run's heading in kb/logbook/sandbox-runs.md, e.g. `2026-01-20 stripe — Connect Standard, Billing, 3-DS renewal, disputes, payouts`."},
				"reason":      map[string]any{"type": "string", "maxLength": liveRailReasonMax, "description": "Optional note (audited)."},
			})},
		{Key: ActionCloseLiveRail, Title: "Close a payment rail for live money", Scope: module.ScopeGlobal, Dangerous: true,
			Description: "Withdraws a rail's live record (its gate blocks again while payments.live_mode is on). The flag and the merchants' credentials are not changed: to stop live money now, switch payments.live_mode off too. The reason is required and audited.",
			InputSchema: objectSchema([]any{"provider", "reason"}, map[string]any{
				"provider": map[string]any{"type": "string", "enum": anyList(knownProviders())},
				"reason":   map[string]any{"type": "string", "minLength": liveRailReasonMin, "maxLength": liveRailReasonMax, "description": "Why (required; audited)."},
			})},
	}
}

// runLiveRailAction runs the live-rail actions (global scope; called first by RunAction). handled is false for any
// other key.
func (m *Module) runLiveRailAction(ctx context.Context, call module.ActionCall) (out any, handled bool, err error) {
	if call.Key != ActionOpenLiveRail && call.Key != ActionCloseLiveRail {
		return nil, false, nil
	}
	if call.Actor.Type != "" {
		ctx = audit.WithActor(ctx, call.Actor)
	}
	var in struct {
		Provider   string `json:"provider"`
		SandboxRun string `json:"sandbox_run"`
		Reason     string `json:"reason"`
	}
	if err := call.DecodeInput(&in); err != nil {
		return nil, true, apperr.BadRequest("invalid_input", err.Error())
	}
	actor := actorOf(ctx)
	if call.Key == ActionOpenLiveRail {
		r, err := m.svc.OpenLiveRail(ctx, in.Provider, in.SandboxRun, in.Reason, actor)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"rail": r, "live_mode_flag": m.svc.d.Flags.Enabled(ctx, globalScope, FlagLiveMode)}, true, nil
	}
	closed, err := m.svc.CloseLiveRail(ctx, in.Provider, in.Reason, actor)
	if err != nil {
		return nil, true, err
	}
	return map[string]any{"provider": strings.ToLower(strings.TrimSpace(in.Provider)), "closed": closed,
		"live_mode_flag": m.svc.d.Flags.Enabled(ctx, globalScope, FlagLiveMode)}, true, nil
}
