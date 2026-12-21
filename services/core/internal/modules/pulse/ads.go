package pulse

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// Sync triggers (sync_runs.trigger).
const (
	TriggerSchedule = "schedule"
	TriggerManual   = "manual"
	TriggerAction   = "action"
	TriggerSeed     = "seed"
)

// spendChunkDays bounds one Marketing API call (the adapter allows 93).
const spendChunkDays = 31

// SyncResult reports the sync of one ad account.
type SyncResult struct {
	AdAccountID    uuid.UUID `json:"ad_account_id"`
	ExternalID     string    `json:"external_id"`
	From           string    `json:"from"`
	To             string    `json:"to"`
	Status         string    `json:"status"` // ok | failed
	Rows           int       `json:"rows"`
	Campaigns      int       `json:"campaigns"`
	Ads            int       `json:"ads"`
	Currency       string    `json:"currency"`
	SpendMinor     int64     `json:"spend_minor"`      // in the account's billing currency
	SpendBaseMinor int64     `json:"spend_base_minor"` // in the reporting currency
	Error          string    `json:"error,omitempty"`
}

// syncWindow chooses the days a sync reads (today's zone: the workspace's, BUG-1043): from the day after the last fully synced day, but never later
// than `lookback` days back (Meta restates recent spend) and never earlier than `backfill` days back; to is today.
// forceDays > 0 overrides the start (an operator asked for the last N days).
func syncWindow(syncedThrough *time.Time, today time.Time, cfg Settings, forceDays int) (from, to time.Time) {
	to = today
	earliest := today.AddDate(0, 0, -(cfg.AdsBackfillDays - 1))
	latest := today.AddDate(0, 0, -(cfg.AdsLookbackDays - 1))
	switch {
	case forceDays > 0:
		from = today.AddDate(0, 0, -(forceDays - 1))
	case syncedThrough == nil:
		from = earliest
	default:
		// synced_through reads back from a date column (UTC midnight): the same calendar day at midnight of today's zone
		st := time.Date(syncedThrough.Year(), syncedThrough.Month(), syncedThrough.Day(), 0, 0, 0, 0, today.Location())
		from = st.AddDate(0, 0, 1)
		if from.After(latest) {
			from = latest
		}
	}
	if from.Before(earliest) && forceDays <= 0 {
		from = earliest
	}
	if from.After(to) {
		from = to
	}
	return from, to
}

// adsEnabled reports whether the ads sync flag is on for the tenant.
func (s *service) adsEnabled(ctx context.Context, tenantID uuid.UUID) bool {
	return s.d.Flags.Enabled(ctx, tenantID, FlagAdsSync)
}

// provider resolves the Meta adapter (simulator unless OWLETLY_INTEGRATIONS_MODE=live).
func (s *service) provider(cfg Settings) (ads.Provider, error) {
	return s.d.Integr.Ads(ads.MetaName, cfg.adCredentials())
}

// reconcileAccounts makes sure every configured ad account has a row and that accounts dropped from the settings
// are paused (kept for history). It returns the accounts to sync.
func (s *service) reconcileAccounts(ctx context.Context, tenantID uuid.UUID, cfg Settings) ([]AdAccount, error) {
	var out []AdAccount
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		existing, err := s.st.adAccounts(ctx, tx)
		if err != nil {
			return err
		}
		now := s.now()
		want := map[string]bool{}
		for _, ext := range cfg.AdAccountIDs {
			want[ext] = true
		}
		for _, a := range existing {
			switch {
			case want[a.ExternalID] && a.Status == "paused":
				if err := s.st.updateAdAccount(ctx, tx, a.ID, "", "active", now); err != nil {
					return err
				}
			case !want[a.ExternalID] && a.Status != "paused":
				if err := s.st.updateAdAccount(ctx, tx, a.ID, "", "paused", now); err != nil {
					return err
				}
			}
		}
		for _, ext := range cfg.AdAccountIDs {
			if _, ok, err := s.st.adAccountByExternal(ctx, tx, ext); err != nil {
				return err
			} else if !ok {
				a := AdAccount{ID: ids.New(), TenantID: tenantID, ExternalID: ext, Name: ext, Provider: "meta", Currency: cfg.ReportingCurrency,
					Status: "active", CreatedAt: now}
				if err := s.st.insertAdAccount(ctx, tx, a); err != nil {
					return err
				}
			}
		}
		all, err := s.st.adAccounts(ctx, tx)
		if err != nil {
			return err
		}
		for _, a := range all {
			if want[a.ExternalID] {
				out = append(out, a)
			}
		}
		return nil
	})
	return out, err
}

// syncAll syncs every configured ad account (or only `only`). Failures are recorded per account and returned in
// the results; the error is non-nil only for problems that stop the whole run.
func (s *service) syncAll(ctx context.Context, tenantID uuid.UUID, trigger string, only *uuid.UUID, forceDays int) ([]SyncResult, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	accounts, err := s.reconcileAccounts(ctx, tenantID, cfg)
	if err != nil {
		return nil, err
	}
	results := []SyncResult{}
	for _, a := range accounts {
		if only != nil && a.ID != *only {
			continue
		}
		results = append(results, s.syncAccount(ctx, tenantID, cfg, a, trigger, forceDays))
	}
	if only != nil && len(results) == 0 {
		return nil, apperr.NotFound("ad account", *only)
	}
	if len(results) > 0 {
		if _, err := s.evaluateAlerts(ctx, tenantID, cfg); err != nil {
			s.d.Log.Warn("pulse: alert evaluation failed", "tenant", tenantID, "err", err)
		}
	}
	return results, nil
}

// syncAccount pulls campaigns and per-ad daily spend for one ad account and stores them in one transaction.
func (s *service) syncAccount(ctx context.Context, tenantID uuid.UUID, cfg Settings, a AdAccount, trigger string, forceDays int) SyncResult {
	started := s.now()
	today := clock.StartOfDayIn(started, cfg.Zone())
	from, to := syncWindow(a.SyncedThrough, today, cfg, forceDays)
	res := SyncResult{AdAccountID: a.ID, ExternalID: a.ExternalID, From: from.Format("2006-01-02"), To: to.Format("2006-01-02"), Status: "ok", Currency: a.Currency}
	fail := func(err error) SyncResult {
		msg := redact(err.Error(), cfg)
		res.Status, res.Error = "failed", msg
		s.syncRuns.WithLabelValues("failed").Inc()
		ferr := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			if err := s.st.markSyncFailed(ctx, tx, a.ID, msg, s.now()); err != nil {
				return err
			}
			return s.st.insertSyncRun(ctx, tx, tenantID, syncRun{AdAccountID: a.ID, Trigger: trigger, From: res.From, To: res.To,
				Status: "failed", Error: msg, StartedAt: started, FinishedAt: s.now()})
		})
		if ferr != nil {
			s.d.Log.Error("pulse: could not record ads sync failure", "tenant", tenantID, "err", ferr)
		}
		s.d.Log.Warn("pulse: ads sync failed", "tenant", tenantID, "account", a.ExternalID, "err", msg)
		return res
	}

	p, err := s.provider(cfg)
	if err != nil {
		return fail(err)
	}
	campaigns, err := p.Campaigns(ctx, a.ExternalID)
	if err != nil {
		return fail(err)
	}
	var rows []ads.SpendRow
	for _, c := range chunkDays(from, to, spendChunkDays) {
		chunk, err := p.Spend(ctx, a.ExternalID, c.From, c.To.AddDate(0, 0, 1))
		if err != nil {
			return fail(err)
		}
		rows = append(rows, chunk...)
	}

	// convert every row before opening the transaction: a missing FX rate fails the sync with a clear message
	type conv struct {
		row  ads.SpendRow
		base int64
	}
	converted := make([]conv, 0, len(rows))
	for _, r := range rows {
		if r.AdID == "" || r.CampaignID == "" || r.Date < res.From || r.Date > res.To {
			continue // not attributable to an ad inside the window
		}
		cur := strings.ToUpper(r.Currency)
		if cur == "" {
			cur = cfg.ReportingCurrency
		}
		r.Currency = cur
		base, err := ConvertToBase(r.SpendMinor, cur, cfg.ReportingCurrency, cfg.FXRates)
		if err != nil {
			return fail(err)
		}
		converted = append(converted, conv{r, base})
	}

	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		campaignIDs := map[string]uuid.UUID{}
		for _, c := range campaigns {
			id, err := s.st.upsertCampaign(ctx, tx, tenantID, a.ID, c.ID, c.Name, orStatus(c.Status), c.Objective, now)
			if err != nil {
				return err
			}
			campaignIDs[c.ID] = id
		}
		adsetIDs := map[string]uuid.UUID{}
		adIDs := map[string]uuid.UUID{}
		var cur string
		var keepAds []uuid.UUID
		var keepDates []string
		for _, cv := range converted {
			r := cv.row
			cid, ok := campaignIDs[r.CampaignID]
			if !ok {
				id, err := s.st.upsertCampaign(ctx, tx, tenantID, a.ID, r.CampaignID, r.CampaignName, "active", "", now)
				if err != nil {
					return err
				}
				cid, campaignIDs[r.CampaignID] = id, id
			}
			var adsetID *uuid.UUID
			if r.AdSetID != "" {
				id, ok := adsetIDs[r.AdSetID]
				if !ok {
					var err error
					if id, err = s.st.upsertAdset(ctx, tx, tenantID, cid, r.AdSetID, r.AdSetName, now); err != nil {
						return err
					}
					adsetIDs[r.AdSetID] = id
				}
				adsetID = &id
			}
			adID, ok := adIDs[r.AdID]
			if !ok {
				var err error
				if adID, err = s.st.upsertAd(ctx, tx, tenantID, cid, adsetID, r.AdID, r.AdName, r.PostID, now); err != nil {
					return err
				}
				adIDs[r.AdID] = adID
			}
			if err := s.st.upsertSpend(ctx, tx, tenantID, spendRow{AccountID: a.ID, CampaignID: cid, AdID: adID, Date: r.Date, SpendMinor: r.SpendMinor,
				SpendBaseMinor: cv.base, Currency: r.Currency, Impressions: r.Impressions, Clicks: r.Clicks, Messages: r.Messages, SyncedAt: now}); err != nil {
				return err
			}
			keepAds, keepDates = append(keepAds, adID), append(keepDates, r.Date)
			res.SpendMinor += r.SpendMinor
			res.SpendBaseMinor += cv.base
			cur = r.Currency
		}
		res.Rows, res.Campaigns, res.Ads = len(converted), len(campaignIDs), len(adIDs)
		if cur != "" {
			res.Currency = cur
		}
		if _, err := s.st.deleteStaleSpend(ctx, tx, a.ID, res.From, res.To, keepAds, keepDates); err != nil {
			return err
		}
		if err := s.st.markSynced(ctx, tx, a.ID, res.To, cur, now); err != nil {
			return err
		}
		// spend arrived: re-split ad cost over every day in range (pending attributions are resolved after the commit)
		if err := s.afterSpendChange(ctx, tx, tenantID, res.From, res.To); err != nil {
			return err
		}
		if err := s.st.insertSyncRun(ctx, tx, tenantID, syncRun{AdAccountID: a.ID, Trigger: trigger, From: res.From, To: res.To, Status: "ok",
			Rows: res.Rows, SpendBaseMinor: res.SpendBaseMinor, StartedAt: started, FinishedAt: s.now()}); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantID, EvAdSpendSynced, a.ID.String(), adSpendPayload{AdAccountID: a.ID, From: res.From, To: res.To,
			SpendMinor: res.SpendMinor, Currency: res.Currency, SpendBaseMinor: res.SpendBaseMinor, Rows: res.Rows})
	})
	if err != nil {
		return fail(err)
	}
	s.syncRuns.WithLabelValues("ok").Inc()
	s.spendRows.WithLabelValues().Add(float64(res.Rows))
	// the synced ads can now resolve attributions that waited for them; a failure here leaves them pending for the
	// next sync and does not fail this one (the spend is stored)
	if err := s.resolvePending(ctx, tenantID, cfg); err != nil {
		s.d.Log.Warn("pulse: resolving pending attributions failed", "tenant", tenantID, "account", a.ExternalID, "err", redact(err.Error(), cfg))
	}
	return res
}

func orStatus(st string) string {
	switch st {
	case "active", "paused", "archived":
		return st
	}
	return "active"
}

// afterSpendChange re-splits the ad cost of every (campaign, day) with attributed orders inside [from, to] and marks
// those days for KPI recomputation. It takes group locks only, in the global order, and no order lock: re-resolving
// pending orders in this transaction held a later order's group while waiting on an earlier window group, the
// inverse of a concurrent order event (BUG-0113). resolvePending does that afterwards, one order per transaction.
func (s *service) afterSpendChange(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, from, to string) error {
	groups, err := s.st.attributedGroups(ctx, tx, from, to)
	if err != nil {
		return err
	}
	for _, g := range groups { // sorted by (day, campaign): the same lock order as mutateOrder
		if err := s.st.lockGroup(ctx, tx, tenantID, g.CampaignID, g.Day); err != nil {
			return err
		}
		if err := s.reallocate(ctx, tx, tenantID, g); err != nil {
			return err
		}
	}
	a, _ := clock.ParseDateIn(from, time.UTC) // only the YYYY-MM-DD days between them: any zone lists the same
	b, _ := clock.ParseDateIn(to, time.UTC)
	return s.markDirty(ctx, tx, tenantID, DateRange{From: a, To: b}.Dates())
}

// resolvePending re-derives the orders whose attribution waited for an ad / campaign that is now synced, one order
// per transaction like an event handler (each re-splits its own groups and marks its days).
func (s *service) resolvePending(ctx context.Context, tenantID uuid.UUID, cfg Settings) error {
	var pending []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		pending, err = s.st.unresolvedAttributions(ctx, tx, 500)
		return err
	}); err != nil {
		return err
	}
	return s.mutateEach(ctx, tenantID, cfg, pending)
}

// redact removes secrets from an error message before it is stored or shown.
func redact(msg string, cfg Settings) string {
	for _, secret := range []string{cfg.MetaAdsAccessToken, cfg.MetaAppSecret} {
		if len(secret) >= 8 {
			msg = strings.ReplaceAll(msg, secret, "[redacted]")
		}
	}
	return msg
}

// --- scheduling ---------------------------------------------------------------------------------

// scheduleAdsSync enqueues the next scheduled sync of a tenant: one job per tenant per interval slot (the unique
// key carries the slot, so a running job never blocks the enqueue of its successor).
func (s *service) scheduleAdsSync(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings) (time.Time, error) {
	interval := time.Duration(cfg.AdsSyncIntervalMinutes) * time.Minute
	slot := s.now().Truncate(interval).Add(interval)
	tid := tenantID
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobAdsSync, TenantID: &tid, RunAt: slot,
		UniqueKey: fmt.Sprintf("%s:%s:%d", JobAdsSync, tenantID, slot.Unix()), Payload: jobs.MustJSON(syncJob{Trigger: TriggerSchedule})})
	return slot, err
}

// ensureAdsSync starts (or keeps alive) the tenant's sync chain. Best effort and throttled per process: the chain
// normally survives restarts because its next job is persisted; this restarts it when it was stopped (flag off,
// settings edited in ops) and a business event proves the workspace is active.
func (s *service) ensureAdsSync(ctx context.Context, tenantID uuid.UUID, cfg Settings) {
	if len(cfg.AdAccountIDs) == 0 || !s.adsEnabled(ctx, tenantID) {
		return
	}
	s.mu.Lock()
	until, ok := s.scheduled[tenantID]
	if ok && s.now().Before(until) {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	var slot time.Time
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		slot, err = s.scheduleAdsSync(ctx, tx, tenantID, cfg)
		return err
	})
	if err != nil {
		s.d.Log.Warn("pulse: could not schedule ads sync", "tenant", tenantID, "err", err)
		return
	}
	s.mu.Lock()
	s.scheduled[tenantID] = slot
	s.mu.Unlock()
}

type syncJob struct {
	AdAccountID *uuid.UUID `json:"ad_account_id,omitempty"`
	Trigger     string     `json:"trigger"`
	Days        int        `json:"days,omitempty"`
}

// runAdsSync is the JobAdsSync handler. A scheduled run first enqueues its successor (so a crash or a failure
// never ends the chain), then syncs. Per-account failures are recorded on the account and do not fail the job.
func (s *service) runAdsSync(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("pulse: %s needs a tenant", JobAdsSync))
	}
	tid := *j.TenantID
	var p syncJob
	if err := j.Decode(&p); err != nil {
		return jobs.Permanent(err)
	}
	if p.Trigger == "" {
		p.Trigger = TriggerSchedule
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	if p.Trigger == TriggerSchedule {
		if len(cfg.AdAccountIDs) == 0 || !s.adsEnabled(ctx, tid) {
			s.mu.Lock()
			delete(s.scheduled, tid)
			s.mu.Unlock()
			return nil // the chain ends; ensureAdsSync restarts it when ad accounts and the flag are back
		}
		var slot time.Time
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			var err error
			slot, err = s.scheduleAdsSync(ctx, tx, tid, cfg)
			return err
		}); err != nil {
			return err
		}
		s.mu.Lock()
		s.scheduled[tid] = slot
		s.mu.Unlock()
	} else if !s.adsEnabled(ctx, tid) {
		return nil
	}
	_, err = s.syncAll(ctx, tid, p.Trigger, p.AdAccountID, p.Days)
	return err
}

// --- ad account management (API) ----------------------------------------------------------------

// ConnectInput connects a Meta ad account.
type ConnectInput struct {
	ExternalID  string `json:"external_id"`
	Name        string `json:"name"`
	AccessToken string `json:"access_token"` // optional: stored as the write-only meta_ads_access_token setting
}

// normalizeExternalID validates and normalises an ad account id for the integration mode.
func (s *service) normalizeExternalID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if s.d.Integr.Simulated() {
		if !adAccountSimRe.MatchString(id) {
			return "", apperr.Invalid("invalid ad account", apperr.Field("external_id", "invalid", "use letters, digits, '_' or '-' (3–64 characters)"))
		}
		return id, nil
	}
	if !ads.ValidMetaAccountID(id) {
		return "", apperr.Invalid("invalid ad account", apperr.Field("external_id", "invalid", "use the numeric ad account id from Meta Ads Manager (act_123456789)"))
	}
	return ads.NormalizeAccountID(id), nil
}

// ConnectAccount stores the account id (and token) in the tenant's settings, registers the account and queues its
// first sync. Idempotent: connecting a connected account updates its name (and token) only.
func (s *service) ConnectAccount(ctx context.Context, tenantID uuid.UUID, in ConnectInput) (AdAccount, error) {
	ext, err := s.normalizeExternalID(in.ExternalID)
	if err != nil {
		return AdAccount{}, err
	}
	name := strings.TrimSpace(in.Name)
	if len(name) > 120 {
		return AdAccount{}, apperr.Invalid("invalid ad account", apperr.Field("name", "too_long", "at most 120 characters"))
	}
	layer, err := s.d.Settings.Get(ctx, &tenantID, ModuleID)
	if err != nil {
		return AdAccount{}, err
	}
	next := settings.DeepMerge(layer, nil)
	list, _ := next["ad_account_ids"].([]any)
	if list == nil {
		eff, err := s.d.Settings.Effective(ctx, tenantID, ModuleID)
		if err != nil {
			return AdAccount{}, err
		}
		list, _ = eff["ad_account_ids"].([]any)
	}
	if !slices.ContainsFunc(list, func(v any) bool { return v == ext }) {
		list = append(append([]any{}, list...), ext)
	}
	next["ad_account_ids"] = list
	if tok := strings.TrimSpace(in.AccessToken); tok != "" {
		next["meta_ads_access_token"] = tok
	}
	actor := audit.ActorFrom(ctx)
	if _, err := s.d.Settings.Set(ctx, &tenantID, ModuleID, next, actor.String()); err != nil {
		return AdAccount{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return AdAccount{}, err
	}
	var acct AdAccount
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		a, ok, err := s.st.adAccountByExternal(ctx, tx, ext)
		if err != nil {
			return err
		}
		if !ok {
			a = AdAccount{ID: ids.New(), TenantID: tenantID, ExternalID: ext, Name: orDefault(name, ext), Provider: "meta",
				Currency: cfg.ReportingCurrency, Status: "active", CreatedAt: now}
			if err := s.st.insertAdAccount(ctx, tx, a); err != nil {
				return err
			}
		} else if err := s.st.updateAdAccount(ctx, tx, a.ID, name, "active", now); err != nil {
			return err
		}
		if acct, err = s.st.adAccount(ctx, tx, a.ID); err != nil {
			return err
		}
		tid := tenantID
		if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobAdsSync, TenantID: &tid,
			UniqueKey: fmt.Sprintf("%s:connect:%s", JobAdsSync, a.ID), Payload: jobs.MustJSON(syncJob{AdAccountID: &a.ID, Trigger: TriggerManual})}); err != nil {
			return err
		}
		if _, err := s.scheduleAdsSync(ctx, tx, tenantID, cfg); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "pulse.ad_account.connected", Resource: "pulse.ad_account", ResourceID: a.ID.String(),
			After: map[string]any{"external_id": ext, "name": acct.Name, "token_updated": strings.TrimSpace(in.AccessToken) != ""}})
	})
	return acct, err
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// DisconnectAccount removes the account from the sync set (history is kept; the account is paused).
func (s *service) DisconnectAccount(ctx context.Context, tenantID, id uuid.UUID) (AdAccount, error) {
	var a AdAccount
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		a, err = s.st.adAccount(ctx, tx, id)
		return err
	}); err != nil {
		return a, err
	}
	layer, err := s.d.Settings.Get(ctx, &tenantID, ModuleID)
	if err != nil {
		return a, err
	}
	eff, err := s.d.Settings.Effective(ctx, tenantID, ModuleID)
	if err != nil {
		return a, err
	}
	list, _ := eff["ad_account_ids"].([]any)
	kept := []any{}
	for _, v := range list {
		if v != a.ExternalID {
			kept = append(kept, v)
		}
	}
	next := settings.DeepMerge(layer, nil)
	next["ad_account_ids"] = kept
	if _, err := s.d.Settings.Set(ctx, &tenantID, ModuleID, next, audit.ActorFrom(ctx).String()); err != nil {
		return a, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.updateAdAccount(ctx, tx, id, "", "paused", s.now()); err != nil {
			return err
		}
		a, err = s.st.adAccount(ctx, tx, id)
		if err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "pulse.ad_account.disconnected", Resource: "pulse.ad_account", ResourceID: id.String(),
			After: map[string]any{"external_id": a.ExternalID}})
	})
	return a, err
}
