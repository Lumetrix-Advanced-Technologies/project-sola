// Package shield is the "owletly shield" module: COD fraud scoring (Shield Risk Score v2,
// kb/architecture/fraud-scoring.md), courier telemetry, Bengali voice confirmation, the
// advance fee (collected through the payments integration since 2026-12-02, ADR-0021 step 4) and courier
// booking & tracking (Steadfast, Pathao, RedX). It provides contracts.Risk and owns the courier, wallet
// (deprecated: in-flight advances only) and telephony integration kinds.
//
// Files: scoring.go (pure SRS-2), settings.go, address.go (bd-v1 parser), service.go (assessment),
// verification.go + voice.go + advance.go + advance_payments.go (verification state machine, §10–11;
// advance fees on payments), compliance.go (country-locked advance-fee rules), migrate.go (the one-off
// move of wallet-kind advances), dispatch.go,
// events.go (consumers), blacklist.go, stats.go, http.go + hooks.go (API, public page, webhooks),
// store.go + network_store.go (SQL; network tables only via SECURITY DEFINER functions, D-049),
// seed.go (demo data), device.go (srs-2.1 DEVICE_REUSE), calibration.go (the calibration snapshots). Module doc:
// kb/architecture/modules/shield.md.
package shield

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the shield module.
type Module struct {
	deps *module.Deps
	svc  *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

func obj(props map[string]any, required ...string) map[string]any {
	o := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		r := make([]any, len(required))
		for i, k := range required {
			r[i] = k
		}
		o["required"] = r
	}
	return o
}

var (
	uuidProp   = map[string]any{"type": "string", "format": "uuid"}
	phoneProp  = map[string]any{"type": "string", "minLength": 6, "maxLength": 20}
	reasonProp = map[string]any{"type": "string", "minLength": 3, "maxLength": 500}
)

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "erp",
		Name:      "owlERP · Shield",
		Tagline:   "Delivery and COD safety: fraud scoring, voice confirmation, advance fees and dispatch",
		Color:     "#228041",
		Version:   "0.4.0",
		Tier:      module.TierSuite,
		DependsOn: []string{"sales", "crm"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "See risk assessments, verifications, calls, advance payments, parcels, blacklist reports and stats"},
			{Key: PermOverride, Description: "Override shield decisions (approve, cancel, change treatment) and refund advance fees"},
			{Key: PermVerification, Description: "Operate verifications: retry confirmation calls, mark a call made by hand (confirmed, declined, no answer), re-assess orders"},
			{Key: PermDispatch, Description: "Book, cancel and refresh courier parcels; record courier payouts"},
			{Key: PermBlacklist, Description: "Report customers to the Owletly network blacklist and withdraw reports"},
			{Key: PermSettings, Description: "Change this workspace's shield settings and provider credentials"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults()},
		Flags: []module.FlagSpec{
			// off until a licensed SIP trunk exists (D-1683, gate G2): the manual call queue is the path
			{Key: FlagVoice, Description: "Place automated voice confirmation calls (off, the default until a SIP trunk is contracted: voice_confirm orders go to manual review, where staff call the customer and mark the result)", Default: false},
			{Key: FlagAdvanceFee, Description: "Collect advance fees through online payments (bKash in Bangladesh; off: advance_fee orders go to manual review)", Default: true},
			{Key: FlagNetworkSharing, Description: "Share delivery outcomes with and read signals from the Owletly network (off = network_participation false)", Default: true},
			{Key: FlagAutoDispatch, Description: "Book the default courier automatically when an order is ready for dispatch", Default: false},
			// srs-2.1 (beta D6, ADR-0031): measure calibration first (shield.calibration_snapshot), then switch it on
			{Key: FlagDeviceReuse, Description: "Score DEVICE_REUSE (srs-2.1): a device that placed orders with several other phone numbers on Owletly's checkout pages adds bounded points (device_reuse_* settings). Off: srs-2, the workspace's checkout pages collect no device code, and no device pseudonym is recorded or read", Default: false},
		},
		Actions: []module.ActionSpec{
			{Key: ActReassess, Title: "Re-assess order", Description: "Score an order again with the current inputs and settings (escalates a pending voice confirmation to advance fee when needed).",
				Scope: module.ScopeTenant, InputSchema: obj(map[string]any{"order_id": uuidProp}, "order_id")},
			{Key: ActOverride, Title: "Override decision", Description: "Approve, cancel or change the verification treatment of an order (audited, mandatory reason).",
				Dangerous: true, Scope: module.ScopeTenant, InputSchema: obj(map[string]any{"order_id": uuidProp,
					"decision": map[string]any{"type": "string", "enum": []any{"auto_approve", "voice_confirm", "advance_fee", "cancel"}},
					"reason":   reasonProp, "amount_minor": map[string]any{"type": "integer", "minimum": 1}}, "order_id", "decision", "reason")},
			{Key: ActSimulate, Title: "Simulate score", Description: "What-if SRS-2 assessment for a phone / amount / address, optionally with evidence and settings overrides. Nothing is stored.",
				Scope: module.ScopeTenant, InputSchema: map[string]any{"type": "object", "properties": map[string]any{
					"phone": phoneProp, "amount_minor": map[string]any{"type": "integer", "minimum": 0}, "district": map[string]any{"type": "string"},
					"prepaid": map[string]any{"type": "boolean"}, "evidence": map[string]any{"type": "object"}, "settings": map[string]any{"type": "object"}}}},
			{Key: ActFlushCache, Title: "Flush courier history cache", Description: "Forget cached courier CustomerHistory (one phone or everything) so the next assessment asks the couriers again.",
				Scope: module.ScopeTenant, InputSchema: obj(map[string]any{"phone": phoneProp})},
			{Key: ActBackfill, Title: "Backfill network from orders", Description: "Contribute this workspace's finished orders taken on Owletly's own surfaces (merchant-local ledger, within network_max_age_days) to the Owletly network ledger; orders imported from a platform channel stay merchant-local (D-746). Idempotent.",
				Dangerous: true, Scope: module.ScopeTenant, InputSchema: obj(map[string]any{"dry_run": map[string]any{"type": "boolean"}})},
			{Key: ActVerifyReport, Title: "Verify blacklist report", Description: "Trust & safety: mark a report verified after manual review (it starts counting).",
				Scope: module.ScopeTenant, InputSchema: obj(map[string]any{"report_id": uuidProp}, "report_id")},
			{Key: ActRejectReport, Title: "Reject blacklist report", Description: "Trust & safety: reject a disputed or abusive report (it stops counting).",
				Scope: module.ScopeTenant, InputSchema: obj(map[string]any{"report_id": uuidProp}, "report_id")},
			{Key: ActPurgeNetwork, Title: "Apply network retention now", Description: "Delete network rows older than network_max_age_days (global default) and expired reports, and forget device pseudonyms older than 30 days (network sightings and assessments). Runs daily anyway.",
				Dangerous: true, Scope: module.ScopeGlobal, InputSchema: obj(map[string]any{})},
			networkEraseSpec, // shield.network_erase_phone (erase.go; the older shield.erase_network_phone key is its alias)
			{Key: ActWithdrawPlatform, Title: "Withdraw platform orders from the network",
				Description: "P2v (D-746): classify the orders shield learned from before provenance was recorded and withdraw the network rows (outcomes and placements) of every order imported from a platform channel (Shopify, Daraz, Amazon, the Meta catalog, Whop, Google, …) — what the hourly job shield.network_provenance does. dry_run (default false) only counts the unclassified orders. All workspaces, or one with tenant_id.",
				Dangerous:   true, Scope: module.ScopeGlobal, InputSchema: obj(map[string]any{"dry_run": map[string]any{"type": "boolean"}, "tenant_id": uuidProp})},
			{Key: ActMigrateAdvances, Title: "Move advance fees onto online payments",
				Description: "One-off (ADR-0021 step 4): report the advance fees still on the deprecated wallet kind (dry_run, the default) or move them — open ones are verified with the wallet one last time and, still unpaid, re-requested through online payments on the same link; paid ones stay refundable through the wallet. All workspaces, or one with tenant_id.",
				Dangerous:   true, Scope: module.ScopeGlobal, InputSchema: obj(map[string]any{"dry_run": map[string]any{"type": "boolean"}, "tenant_id": uuidProp})},
			{Key: ActCalibrate, Title: "Compute calibration snapshots now",
				Description: "What the daily job shield.calibration_snapshot does (fraud-scoring §9): label the cash-on-delivery orders that finished in the trailing calibration_window_days with their last assessment and store today's Brier score, Brier skill, log loss, reliability bins, ECE and ROC-AUC per workspace (aggregates only). All workspaces with a recorded outcome, or one with tenant_id.",
				Scope:       module.ScopeGlobal, InputSchema: obj(map[string]any{"tenant_id": uuidProp})},
			{Key: ActExpireAdvances, Title: "Expire unpaid advance fees now",
				Description: "Applies advance_fee_expired_action (manual review by default) to the workspace's advance fees whose payment deadline has passed — what the job shield.advance_expire does at each deadline; a payment found by the last look still wins. order_id restricts it to one order. as_of expires the advances that would be past their deadline at that time; it is for development and tests: refused in production except on a disposable copy of the production stack (a rehearsal on a reserved test domain, never the alpha, never live).",
				Scope:       module.ScopeTenant, InputSchema: obj(map[string]any{"order_id": uuidProp,
					"as_of": map[string]any{"type": "string", "format": "date-time", "description": "Dev/test only."}})},
		},
		Publishes: []string{EvAssessmentCompleted, EvVoiceCallScheduled, EvVoiceCallCompleted, EvReviewRequested, EvVerificationOverriden,
			EvAdvanceRequested, EvAdvancePaid, EvAdvanceExpired, EvAdvanceRefunded, EvAdvanceAllocated, EvAdvanceRefundDue, EvAdvanceRefundOverdue, EvDispatchSLABreached, EvParcelBooked,
			EvParcelStatusChanged, EvParcelDelivered, EvParcelReturned, EvParcelSettled, EvBlacklistReported, EvBlacklistVerified,
			EvBlacklistRejected, EvBlacklistWithdrawn, EvCalibrationComputed},
		Consumes: append([]string{EvOrderPendingVerification, EvOrderAmended, EvOrderReadyForDispatch, EvOrderDelivered, EvOrderRefused,
			EvOrderReturned, EvOrderCancelled, EvContactMerged, EvContactArchived, EvOpsSettingUpdated}, paymentEvents...),
		Integrations: []string{"courier.steadfast", "courier.pathao", "courier.redx", "wallet.bkash", "wallet.nagad", "telephony.gateway"},
		Metrics: []string{"shield_assessments_total", "shield_score", "shield_assess_duration_seconds", "shield_courier_history_errors_total",
			"shield_voice_calls_total", "shield_advance_fee_total", "shield_parcels_total", "shield_webhooks_total"},
	}
}

// Migrations implements module.Module (files: migrations/NNNN_name.sql).
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d)
	ports.ProvideAs[contracts.Risk](d.Ports, ModuleID, m.svc)
	ports.ProvideAs[contracts.RiskCalibration](d.Ports, ModuleID, m.svc)
	d.Jobs.Register(JobVoiceCall, m.svc.runVoiceCall, jobs.WithMaxAttempts(5), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobVoicePoll, m.svc.runVoicePoll, jobs.WithMaxAttempts(5), jobs.WithTimeout(30*time.Second))
	d.Jobs.Register(JobAdvanceRequest, m.svc.runAdvanceRequest, jobs.WithMaxAttempts(6), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobAdvanceRemind, m.svc.runAdvanceRemind, jobs.WithMaxAttempts(3), jobs.WithTimeout(30*time.Second))
	d.Jobs.Register(JobAdvanceExpire, m.svc.runAdvanceExpire, jobs.WithMaxAttempts(6), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobDispatchSLA, m.svc.runDispatchSLA, jobs.WithMaxAttempts(3), jobs.WithTimeout(30*time.Second))
	d.Jobs.Register(JobBookParcel, m.svc.runBookParcel, jobs.WithMaxAttempts(6), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobTrackParcel, m.svc.runTrackParcel, jobs.WithMaxAttempts(3), jobs.WithTimeout(30*time.Second))
	d.Jobs.Register(JobPurgeNetwork, m.svc.runPurgeNetwork, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Register(JobAdvanceRefund, m.svc.runAdvanceRefund, jobs.WithMaxAttempts(8), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobAdvanceRefundOverdue, m.svc.runRefundOverdue, jobs.WithMaxAttempts(3), jobs.WithTimeout(30*time.Second))
	d.Jobs.Register(JobAdvanceCloseAttempts, m.svc.runCloseAttempts, jobs.WithMaxAttempts(8), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobAdvanceRefundCheck, m.svc.runRefundCheck, jobs.WithMaxAttempts(6), jobs.WithTimeout(30*time.Second))
	d.Jobs.Register(JobAdvanceRecheck, m.svc.runAdvanceRecheck, jobs.WithMaxAttempts(6), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Every(JobPurgeNetwork, 24*time.Hour)
	d.Jobs.Register(JobNetworkProvenance, m.svc.runNetworkProvenance, jobs.WithMaxAttempts(5), jobs.WithTimeout(10*time.Minute))
	d.Jobs.Every(JobNetworkProvenance, time.Hour) // also once at start-up: withdraws platform orders contributed before P2v
	d.Jobs.Register(JobLabelBranches, m.svc.runLabelBranches, jobs.WithMaxAttempts(5), jobs.WithTimeout(10*time.Minute))
	d.Jobs.Register(JobCalibration, m.svc.runCalibration, jobs.WithMaxAttempts(3), jobs.WithTimeout(15*time.Minute))
	d.Jobs.Every(JobCalibration, 24*time.Hour) // fraud-scoring §9 (beta D6)
	return nil
}

// Routes implements module.Router (/v1/shield).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription {
	return []events.Subscription{
		{Name: "assess_order", Types: []string{EvOrderPendingVerification}, Handler: m.svc.onPendingVerification},
		{Name: "reassess_amended", Types: []string{EvOrderAmended}, Handler: m.svc.onAmended},
		{Name: "book_parcel", Types: []string{EvOrderReadyForDispatch}, Handler: m.svc.onReadyForDispatch},
		{Name: "record_outcome", Types: []string{EvOrderDelivered, EvOrderRefused, EvOrderReturned}, Handler: m.svc.onOutcome},
		{Name: "close_verification", Types: []string{EvOrderCancelled}, Handler: m.svc.onCancelled},
		{Name: "repoint_contact", Types: []string{EvContactMerged}, Handler: m.svc.onContactMerged},
		{Name: "erase_contact", Types: []string{EvContactArchived}, Handler: m.svc.onContactArchived},
		{Name: "advance_payment_result", Types: paymentEvents, Handler: m.svc.onPaymentEvent},
		{Name: "advance_recheck_settings", Types: []string{EvOpsSettingUpdated}, Handler: m.svc.onSettingUpdated},
	}
}

// RunAction implements module.ActionRunner (input already validated against the schema).
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.Actor.Type != "" {
		ctx = audit.WithActor(ctx, call.Actor)
	}
	tenant := func() (uuid.UUID, error) {
		if call.TenantID == nil {
			return uuid.Nil, apperr.Invalid("tenant_id is required for " + call.Key)
		}
		return *call.TenantID, nil
	}
	var in struct {
		OrderID  uuid.UUID  `json:"order_id"`
		ReportID uuid.UUID  `json:"report_id"`
		Phone    string     `json:"phone"`
		DryRun   *bool      `json:"dry_run"`
		TenantID *uuid.UUID `json:"tenant_id"`
		AsOf     *time.Time `json:"as_of"`
		OverrideInput
	}
	if err := call.DecodeInput(&in); err != nil {
		return nil, apperr.Invalid("invalid input: " + err.Error())
	}
	switch call.Key {
	case ActReassess:
		tid, err := tenant()
		if err != nil {
			return nil, err
		}
		return m.svc.reassess(ctx, tid, in.OrderID, "reassess")
	case ActOverride:
		tid, err := tenant()
		if err != nil {
			return nil, err
		}
		return m.svc.override(ctx, tid, in.OrderID, in.OverrideInput)
	case ActSimulate:
		tid, err := tenant()
		if err != nil {
			return nil, err
		}
		var req simulateRequest
		if err := json.Unmarshal(orEmptyJSON(call.Input), &req); err != nil {
			return nil, apperr.Invalid("invalid input: " + err.Error())
		}
		return m.svc.simulate(ctx, tid, req)
	case ActFlushCache:
		tid, err := tenant()
		if err != nil {
			return nil, err
		}
		return m.svc.flushCourierCache(ctx, tid, in.Phone)
	case ActBackfill:
		tid, err := tenant()
		if err != nil {
			return nil, err
		}
		return m.svc.backfillNetwork(ctx, tid, in.DryRun != nil && *in.DryRun)
	case ActVerifyReport, ActRejectReport:
		tid, err := tenant()
		if err != nil {
			return nil, err
		}
		action := "verify"
		if call.Key == ActRejectReport {
			action = "reject"
		}
		return m.svc.setReportStatus(ctx, tid, in.ReportID, action)
	case ActPurgeNetwork:
		return m.svc.purgeNow(ctx)
	case ActNetworkErasePhone, ActEraseNetworkPhn:
		return m.runNetworkErase(ctx, call)
	case ActWithdrawPlatform:
		return m.svc.provenancePass(ctx, in.TenantID, in.DryRun != nil && *in.DryRun)
	case ActCalibrate:
		return m.svc.calibrateAll(ctx, in.TenantID)
	case ActMigrateAdvances:
		return m.svc.migrateAdvances(ctx, in.TenantID, in.DryRun == nil || *in.DryRun)
	case ActExpireAdvances:
		tid, err := tenant()
		if err != nil {
			return nil, err
		}
		return m.svc.expireAdvancesNow(ctx, tid, in.OrderID, in.AsOf)
	}
	return nil, apperr.NotFound("action", call.Key)
}

func orEmptyJSON(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("{}")
	}
	return b
}

// Health implements module.HealthChecker.
func (m *Module) Health(ctx context.Context) module.Health {
	details := map[string]any{"model_version": ModelVersion, "model_version_device_reuse": ModelVersionDevice, "address_parser": AddressParserVersion}
	st, err := netStats(ctx, m.deps.DB)
	if err != nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"error": err.Error()}}
	}
	details["network"] = st
	status := module.HealthOK
	ports := map[string]bool{
		"orders":    portOK[contracts.Orders](m.deps),
		"contacts":  portOK[contracts.Contacts](m.deps),
		"messenger": portOK[contracts.Messenger](m.deps),
		"links":     portOK[contracts.Links](m.deps),
	}
	details["ports"] = ports
	if !ports["orders"] {
		status = module.HealthDegraded // nothing can be verified or dispatched without owletly sales
		details["warning"] = "contracts.Orders is not provided: orders cannot be assessed or dispatched"
	}
	if m.deps.Integr != nil {
		details["integrations_mode"] = m.deps.Integr.Mode()
	}
	ports["payments"] = portOK[contracts.Payments](m.deps)
	if !ports["payments"] {
		// optional like links: advance fees then go to manual review (the merchant collects them another way)
		details["warning_payments"] = "contracts.Payments is not provided: advance fees cannot be collected online (they go to manual review)"
	}
	if legacy, err := legacyWalletCounts(ctx, m.deps.DB); err == nil {
		details["legacy_wallet_advances"] = legacy // stragglers for shield.migrate_advance_payments
	}
	if due, err := m.svc.provenanceDue(ctx); err == nil { // P2v: orders not classified yet (the hourly job drains it)
		pending := int64(0)
		for _, n := range due {
			pending += n
		}
		details["network_provenance_pending"] = pending
	}
	if rm, err := legacyWalletRemoval(ctx, m.deps.DB, m.deps.Clock.Now()); err == nil {
		details["legacy_wallet_removal"] = rm // P3-13: when the old wallet code may be deleted (legacy_removal.go)
	}
	return module.Health{Status: status, Details: details}
}

func portOK[T any](d *module.Deps) bool { return ports.Has[T](d.Ports) }

// --- action helpers --------------------------------------------------------------------------

func (s *service) flushCourierCache(ctx context.Context, tenantID uuid.UUID, phone string) (map[string]any, error) {
	key := ""
	if phone != "" {
		e164, err := contracts.NormalizePhone(phone)
		if err != nil {
			return nil, err
		}
		key = s.phoneKey(e164)
	}
	var n int64
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		n, err = s.st.flushHistory(ctx, tx, key)
		return err
	})
	return map[string]any{"deleted": n}, err
}

// backfillNetwork contributes the tenant's local outcomes to the network ledger (idempotent per order).
func (s *service) backfillNetwork(ctx context.Context, tenantID uuid.UUID, dryRun bool) (map[string]any, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if !s.participation(ctx, tenantID, cfg) {
		return nil, apperr.Unprocessable("network_participation_off", "this workspace does not participate in the Owletly network (network_participation / shield.network_sharing)")
	}
	since := s.now().AddDate(0, 0, -cfg.NetworkMaxAgeDays)
	// P2v: classify the outcomes recorded before provenance existed first (they are then shared only when eligible)
	if !dryRun {
		for {
			c, _, _, err := s.classifyTenant(sysCtx(ctx), tenantID)
			if err != nil {
				return nil, err
			}
			if c < provenanceBatch {
				break
			}
		}
	}
	added, seen, kept := 0, 0, 0
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		outs, err := s.st.allLocalOutcomes(ctx, tx, since)
		if err != nil {
			return err
		}
		seen = len(outs)
		orderIDs := make([]uuid.UUID, len(outs))
		for i, o := range outs {
			orderIDs[i] = o.OrderID
		}
		origins, err := s.st.origins(ctx, tx, orderIDs)
		if err != nil {
			return err
		}
		contributor := contributorKey(s.d.Config.PIIPepper, tenantID)
		for _, o := range outs {
			og, known := origins[o.OrderID]
			// platform orders stay merchant-local (D-746), and so does an order taken without the current notice (D-1686)
			if !known || !og.Network || !networkEligible(og.Origin, og.Notice, cfg) {
				kept++
				continue
			}
			if dryRun {
				continue
			}
			ok, err := s.st.netRecordOutcome(ctx, tx, newAdvanceID(), orderKey(s.d.Config.PIIPepper, o.OrderID), o.PhoneHMAC, contributor, o.Outcome, o.OccurredAt)
			if err != nil {
				return err
			}
			if ok {
				added++
			}
		}
		return nil
	})
	return map[string]any{"local_outcomes": seen, "contributed": added, "kept_local": kept, "dry_run": dryRun}, err
}

func (s *service) runPurgeNetwork(ctx context.Context, _ jobs.Job) error {
	_, err := s.purgeNow(ctx)
	return err
}

// purgeNow applies retention with the global network_max_age_days.
func (s *service) purgeNow(ctx context.Context) (purgeResult, error) {
	var cfg struct {
		MaxAge int `json:"network_max_age_days"`
	}
	cfg.MaxAge = 730
	if eff, err := s.d.Settings.Get(ctx, nil, ModuleID); err == nil {
		if v, ok := eff["network_max_age_days"].(float64); ok && v >= 30 {
			cfg.MaxAge = int(v)
		}
	}
	now := s.now()
	devicesBefore := now.Add(-contracts.DeviceKeyRetention) // the device pseudonym's 30 days (beta D6)
	r, err := purgeNetwork(ctx, s.d.DB, now.AddDate(0, 0, -cfg.MaxAge), devicesBefore, now)
	if err != nil {
		return r, err
	}
	if r.DeviceKeys, err = s.forgetDeviceKeys(ctx, devicesBefore); err != nil {
		return r, err
	}
	s.d.Log.Info("shield: network retention applied", "outcomes", r.Outcomes, "orders", r.Orders, "reports", r.Reports, "routes", r.Routes,
		"devices", r.Devices, "device_keys", r.DeviceKeys)
	return r, nil
}
