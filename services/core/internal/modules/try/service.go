package try

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/linktoken"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

type service struct {
	d      *module.Deps
	st     store
	sign   *linktoken.Signer
	prober Prober

	probed      *prometheus.CounterVec // result: ready | failed | retry | skipped
	linksMade   *prometheus.CounterVec // how: created | reused
	experiences *prometheus.CounterVec // state
	visitEvents *prometheus.CounterVec // type
	ctaLinks    *prometheus.CounterVec // result: issued | unavailable | error
	converted   *prometheus.CounterVec // device
}

func newService(d *module.Deps, prober Prober) *service {
	if prober == nil {
		prober = newHTTPProber()
	}
	return &service{
		d: d, sign: newSigner(d.Config.LinkSecret, d.Config.LinkSecretPrevious...), prober: prober,
		probed:      d.Metrics.Counter(ModuleID, "assets_probed_total", "Asset URL checks by result", "result"),
		linksMade:   d.Metrics.Counter(ModuleID, "share_links_created_total", "Share links issued (created or reused)", "how"),
		experiences: d.Metrics.Counter(ModuleID, "experiences_total", "Public try pages served by state", "state"),
		visitEvents: d.Metrics.Counter(ModuleID, "events_total", "Visit events recorded by type", "type"),
		ctaLinks:    d.Metrics.Counter(ModuleID, "cta_links_total", "Checkout cart links issued from a try page by result", "result"),
		converted:   d.Metrics.Counter(ModuleID, "conversions_total", "Visits that ended in an order by device", "device"),
	}
}

func (s *service) now() time.Time { return s.d.Clock.Now() }

// Problem sentinels.
var (
	errLinkNotFound = &apperr.Error{Kind: apperr.KindNotFound, Code: "link_not_found", Message: "this link is not valid"}
	errLinkExpired  = &apperr.Error{Kind: apperr.KindNotFound, Code: "link_expired", Message: "this link has expired; ask the shop for a new one"}
	errLinkRevoked  = &apperr.Error{Kind: apperr.KindNotFound, Code: "link_revoked", Message: "this link is no longer active; ask the shop for a new one"}

	errCatalogUnavailable = apperr.Unavailable("catalog_unavailable", "the product catalog (owlERP Stock) is not available")
)

// ------------------------------------------------------------------------------------------------
// ports, used lazily and never inside a transaction (they take their own connection)
// ------------------------------------------------------------------------------------------------

func (s *service) catalog() (contracts.Catalog, error) {
	c, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil, errCatalogUnavailable
	}
	return c, nil
}

// requireProduct resolves a product for a write; an unknown product is a field error on `field`.
func (s *service) requireProduct(ctx context.Context, tenantID, productID uuid.UUID, field string) (contracts.Product, error) {
	cat, err := s.catalog()
	if err != nil {
		return contracts.Product{}, err
	}
	p, err := cat.GetProduct(ctx, tenantID, productID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return contracts.Product{}, apperr.Invalid("validation failed", apperr.Field(field, "not_found", "no such product in the catalog"))
		}
		return contracts.Product{}, err
	}
	return p, nil
}

func isUniqueViolation(err error, constraint string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505" && (constraint == "" || pg.ConstraintName == constraint)
}

// ------------------------------------------------------------------------------------------------
// assets
// ------------------------------------------------------------------------------------------------

// validateAssetInput checks a create body against the tenant's settings and returns the normalised asset.
func validateAssetInput(in AssetInput, cfg Settings) (Asset, error) {
	var fes []apperr.FieldError
	if in.ProductID == uuid.Nil {
		fes = append(fes, apperr.Field("product_id", "required", "product_id is required"))
	}
	switch {
	case !KindValid(in.Kind):
		fes = append(fes, apperr.Field("kind", "invalid", "kind must be one of "+strings.Join(Kinds, ", ")))
	case !cfg.kindEnabled(in.Kind):
		fes = append(fes, apperr.Field("kind", "kind_disabled", fmt.Sprintf("%s assets are switched off for this workspace", in.Kind)))
	}
	name := strings.TrimSpace(in.Name)
	if utf8.RuneCountInString(name) > maxNameLen {
		fes = append(fes, apperr.Field("name", "too_long", fmt.Sprintf("name must be at most %d characters", maxNameLen)))
	}
	u, fe := ValidateAssetURL("url", in.URL, in.Kind, roleAsset, cfg.AssetHostAllowlist)
	if fe != nil {
		fes = append(fes, *fe)
	}
	var poster *string
	if in.PosterURL != nil && strings.TrimSpace(*in.PosterURL) != "" {
		pu, fe := ValidateAssetURL("poster_url", *in.PosterURL, in.Kind, rolePoster, cfg.AssetHostAllowlist)
		if fe != nil {
			fes = append(fes, *fe)
		}
		poster = &pu
	}
	if KindValid(in.Kind) {
		fes = append(fes, in.Metadata.Validate(in.Kind)...)
	}
	pos := -1
	if in.Position != nil {
		if *in.Position < 0 || *in.Position > maxPosition {
			fes = append(fes, apperr.Field("position", "out_of_range", fmt.Sprintf("position must be between 0 and %d", maxPosition)))
		}
		pos = *in.Position
	}
	if len(fes) > 0 {
		return Asset{}, apperr.Invalid("invalid asset", fes...)
	}
	return Asset{ProductID: in.ProductID, Kind: in.Kind, Name: name, URL: u, PosterURL: poster, Metadata: in.Metadata, Position: pos}, nil
}

// CreateAsset registers an asset by URL. With probing on it starts "processing" and a job checks the URL
// (then it goes ready or failed and the matching event is published); with probing off it is ready at once.
func (s *service) CreateAsset(ctx context.Context, tenantID uuid.UUID, in AssetInput, by string) (Asset, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Asset{}, err
	}
	a, err := validateAssetInput(in, cfg)
	if err != nil {
		return Asset{}, err
	}
	if _, err := s.requireProduct(ctx, tenantID, a.ProductID, "product_id"); err != nil {
		return Asset{}, err
	}
	now := s.now()
	a.ID, a.CreatedBy, a.Version, a.CreatedAt, a.UpdatedAt = ids.New(), by, 1, now, now
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		count, next, err := s.st.productAssetStats(ctx, tx, a.ProductID)
		if err != nil {
			return err
		}
		if count >= cfg.MaxAssetsPerProduct {
			return apperr.Unprocessable("asset_limit", fmt.Sprintf("a product can have at most %d assets", cfg.MaxAssetsPerProduct))
		}
		if a.Position < 0 {
			a.Position = next
		}
		if cfg.ProbeAssets {
			a.Status = StatusProcessing
		} else {
			a.Status, a.CheckedAt = StatusReady, &now
		}
		if err := s.st.insertAsset(ctx, tx, tenantID, a); err != nil {
			if isUniqueViolation(err, "assets_url_uq") {
				return apperr.Conflict("asset_exists", "this product already has an asset of this kind with that URL")
			}
			return err
		}
		if a.Status == StatusReady {
			if err := s.publish(ctx, tx, tenantID, EventAssetPublished, a.ID, assetPublishedEvent{AssetID: a.ID, ProductID: a.ProductID, Kind: a.Kind}); err != nil {
				return err
			}
		} else if err := s.enqueueValidation(ctx, tx, a.ID); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, "try.asset.create", "try.asset", a.ID, nil, assetAudit(a))
	})
	if err != nil {
		return Asset{}, err
	}
	return a, nil
}

func assetAudit(a Asset) map[string]any {
	return map[string]any{"product_id": a.ProductID, "kind": a.Kind, "name": a.Name, "url": a.URL, "status": a.Status, "position": a.Position}
}

func (s *service) enqueueValidation(ctx context.Context, tx pgx.Tx, assetID uuid.UUID) error {
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobValidateAsset, Payload: jobs.MustJSON(validatePayload{AssetID: assetID}),
		UniqueKey: JobValidateAsset + ":" + assetID.String()})
	return err
}

// GetAsset loads one asset.
func (s *service) GetAsset(ctx context.Context, tenantID, id uuid.UUID) (Asset, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Asset, error) {
		return s.st.getAsset(ctx, tx, id, false)
	})
}

// ListAssets lists assets newest first (fetch limit+1 for the next page).
func (s *service) ListAssets(ctx context.Context, tenantID uuid.UUID, f assetFilter, limit int) ([]Asset, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Asset, error) {
		return s.st.listAssets(ctx, tx, f, limit)
	})
}

// UpdateAsset edits an asset. Changing the URL sends it back through validation (processing, or ready when
// probing is off); everything else keeps the verdict.
func (s *service) UpdateAsset(ctx context.Context, tenantID, id uuid.UUID, p AssetPatch) (Asset, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Asset{}, err
	}
	var out Asset
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, err := s.st.getAsset(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if p.Version != nil && *p.Version != a.Version {
			return apperr.Conflict("version_conflict", "the asset was changed by someone else; reload it and retry")
		}
		before := assetAudit(a)
		var fes []apperr.FieldError
		urlChanged := false
		if p.Name != nil {
			n := strings.TrimSpace(*p.Name)
			if utf8.RuneCountInString(n) > maxNameLen {
				fes = append(fes, apperr.Field("name", "too_long", fmt.Sprintf("name must be at most %d characters", maxNameLen)))
			}
			a.Name = n
		}
		if p.URL != nil {
			u, fe := ValidateAssetURL("url", *p.URL, a.Kind, roleAsset, cfg.AssetHostAllowlist)
			if fe != nil {
				fes = append(fes, *fe)
			} else if u != a.URL {
				a.URL, urlChanged = u, true
			}
		}
		if p.PosterURL.Set {
			if p.PosterURL.Val == nil || strings.TrimSpace(*p.PosterURL.Val) == "" {
				a.PosterURL = nil
			} else {
				pu, fe := ValidateAssetURL("poster_url", *p.PosterURL.Val, a.Kind, rolePoster, cfg.AssetHostAllowlist)
				if fe != nil {
					fes = append(fes, *fe)
				} else {
					a.PosterURL = &pu
				}
			}
		}
		if p.Metadata != nil {
			fes = append(fes, p.Metadata.Validate(a.Kind)...)
			a.Metadata = *p.Metadata
		}
		if p.Position != nil {
			if *p.Position < 0 || *p.Position > maxPosition {
				fes = append(fes, apperr.Field("position", "out_of_range", fmt.Sprintf("position must be between 0 and %d", maxPosition)))
			}
			a.Position = *p.Position
		}
		if len(fes) > 0 {
			return apperr.Invalid("invalid asset", fes...)
		}
		now := s.now()
		prev := a.Status
		if urlChanged {
			a.SizeBytes, a.ContentType, a.StatusReason = nil, "", ""
			if cfg.ProbeAssets {
				a.Status, a.CheckedAt = StatusProcessing, nil
			} else {
				a.Status, a.CheckedAt = StatusReady, &now
			}
		}
		a.UpdatedAt = now
		if err := s.st.updateAssetDef(ctx, tx, a); err != nil {
			if isUniqueViolation(err, "assets_url_uq") {
				return apperr.Conflict("asset_exists", "this product already has an asset of this kind with that URL")
			}
			return err
		}
		a.Version++
		if urlChanged && a.Status == StatusProcessing {
			if err := s.enqueueValidation(ctx, tx, a.ID); err != nil {
				return err
			}
		}
		if a.Status == StatusReady && prev != StatusReady {
			if err := s.publish(ctx, tx, tenantID, EventAssetPublished, a.ID, assetPublishedEvent{AssetID: a.ID, ProductID: a.ProductID, Kind: a.Kind}); err != nil {
				return err
			}
		}
		out = a
		return s.auditTx(ctx, tx, "try.asset.update", "try.asset", a.ID, before, assetAudit(a))
	})
	return out, err
}

// DeleteAsset removes an asset (hard delete: nothing else references it; the audit log keeps the record).
func (s *service) DeleteAsset(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, err := s.st.getAsset(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if _, err := s.st.deleteAsset(ctx, tx, id); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, "try.asset.delete", "try.asset", id, assetAudit(a), nil)
	})
}

// ------------------------------------------------------------------------------------------------
// asset validation (the HEAD check)
// ------------------------------------------------------------------------------------------------

// errProbeRetry marks a transient probe failure: the job layer retries it with backoff.
type errProbeRetry struct{ res ProbeResult }

func (e errProbeRetry) Error() string { return "try: asset probe failed transiently: " + e.res.Reason }

// validateOpts tune one validation run.
type validateOpts struct {
	Final bool // the last attempt: a transient failure now fails the asset instead of being retried
	Trust bool // probing is off: promote a processing asset to ready without a network check (jobs)

	pass int // how many times this run already re-probed because the asset was edited meanwhile
}

// maxReprobes bounds how often one run re-probes an asset that keeps being edited under it.
const maxReprobes = 2

// validateAsset probes an asset's URL (outside any transaction: it takes up to the probe timeout) and
// records the verdict, publishing try.asset.published / try.asset.failed on a status change. The verdict is
// applied only if the asset was not edited meanwhile.
func (s *service) validateAsset(ctx context.Context, tenantID, id uuid.UUID, o validateOpts) (Asset, ProbeResult, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Asset{}, ProbeResult{}, err
	}
	a, err := s.GetAsset(ctx, tenantID, id)
	if err != nil {
		return Asset{}, ProbeResult{}, err
	}
	var res ProbeResult
	if !cfg.ProbeAssets {
		if !o.Trust {
			return a, ProbeResult{}, apperr.Unprocessable("probe_disabled", "URL probing is switched off for this workspace (probe_assets)")
		}
		s.probed.WithLabelValues("skipped").Inc()
		if a.Status == StatusProcessing {
			res = ProbeResult{OK: true, ContentType: a.ContentType, SizeBytes: a.SizeBytes}
		} else {
			return a, ProbeResult{OK: a.Status == StatusReady}, nil
		}
	} else {
		res = s.prober.Probe(ctx, ProbeRequest{URL: a.URL, Kind: a.Kind, MaxBytes: cfg.maxAssetBytes(), Timeout: cfg.probeTimeout(), Allow: cfg.AssetHostAllowlist})
		if res.Transient && !o.Final {
			s.probed.WithLabelValues("retry").Inc()
			return a, res, errProbeRetry{res}
		}
	}
	status, reason := StatusReady, ""
	if !res.OK {
		status, reason = StatusFailed, res.Reason
		if res.Detail != "" {
			reason += ": " + res.Detail
		}
		if len([]rune(reason)) > 300 {
			reason = string([]rune(reason)[:300])
		}
	}
	s.probed.WithLabelValues(status).Inc()
	now := s.now()
	var out Asset
	stale := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.getAsset(ctx, tx, id, true)
		if err != nil {
			return err
		}
		out = cur
		if cur.Version != a.Version { // edited while we were probing: the verdict is about an old URL
			stale = cur.Status == StatusProcessing
			return nil
		}
		ok, err := s.st.setAssetProbe(ctx, tx, id, cur.Version, status, reason, res.SizeBytes, res.ContentType, now)
		if err != nil || !ok {
			return err
		}
		out.Status, out.StatusReason, out.SizeBytes, out.ContentType, out.CheckedAt, out.UpdatedAt = status, reason, res.SizeBytes, res.ContentType, &now, now
		if status == cur.Status {
			return nil
		}
		switch status {
		case StatusReady:
			if err := s.publish(ctx, tx, tenantID, EventAssetPublished, id, assetPublishedEvent{AssetID: id, ProductID: cur.ProductID, Kind: cur.Kind, SizeBytes: res.SizeBytes}); err != nil {
				return err
			}
		case StatusFailed:
			if err := s.publish(ctx, tx, tenantID, EventAssetFailed, id, assetFailedEvent{AssetID: id, ProductID: cur.ProductID, Kind: cur.Kind, Reason: res.Reason, Detail: res.Detail}); err != nil {
				return err
			}
		}
		return s.auditTx(ctx, tx, "try.asset.validate", "try.asset", id, map[string]any{"status": cur.Status}, map[string]any{"status": status, "reason": reason})
	})
	if err == nil && stale {
		// The edit that reset the asset to "processing" asked the queue for a new check, but this very job
		// still holds the queue's unique key, so that request was deduplicated away. Check the new URL now
		// instead of leaving the asset in "processing" forever.
		if o.pass < maxReprobes {
			o.pass++
			return s.validateAsset(ctx, tenantID, id, o)
		}
		if !o.Final {
			return out, res, errProbeRetry{ProbeResult{Reason: "asset_edited", Detail: "the asset keeps changing", Transient: true}}
		}
	}
	return out, res, err
}

// validationRequest is the input of the try.validate_assets action.
type validationRequest struct {
	ProductID *uuid.UUID `json:"product_id"`
	Statuses  []string   `json:"statuses"`
	Limit     int        `json:"limit"`
	DryRun    bool       `json:"dry_run"`
}

// ValidationQueued is the result of the try.validate_assets action.
type ValidationQueued struct {
	Matched     int    `json:"matched"`
	Queued      int    `json:"queued"`
	DryRun      bool   `json:"dry_run"`
	ProbeAssets bool   `json:"probe_assets"`
	Note        string `json:"note,omitempty"`
}

// queueValidation enqueues one validation job per matching asset (jobs run on the workers, a few at a time,
// so a big catalogue never blocks the ops request).
func (s *service) queueValidation(ctx context.Context, tenantID uuid.UUID, rq validationRequest) (ValidationQueued, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ValidationQueued{}, err
	}
	if rq.Limit <= 0 {
		rq.Limit = 500
	}
	if len(rq.Statuses) == 0 {
		rq.Statuses = Statuses
	}
	out := ValidationQueued{DryRun: rq.DryRun, ProbeAssets: cfg.ProbeAssets}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		idsFound, err := s.st.assetIDsForValidation(ctx, tx, rq.ProductID, rq.Statuses, rq.Limit)
		if err != nil {
			return err
		}
		out.Matched = len(idsFound)
		if rq.DryRun {
			return nil
		}
		if !cfg.ProbeAssets {
			out.Note = "probe_assets is off for this workspace: nothing was queued"
			return nil
		}
		for _, id := range idsFound {
			if err := s.enqueueValidation(ctx, tx, id); err != nil {
				return err
			}
			out.Queued++
		}
		return nil
	})
	return out, err
}

// ------------------------------------------------------------------------------------------------
// housekeeping
// ------------------------------------------------------------------------------------------------

// PurgeResult is the result of a clean-up run.
type PurgeResult struct {
	Cutoff           time.Time `json:"cutoff"`
	LinksDeleted     int64     `json:"links_deleted"`
	SessionsDeleted  int64     `json:"sessions_deleted,omitempty"`
	DryRun           bool      `json:"dry_run"`
	NextRunScheduled bool      `json:"next_run_scheduled,omitempty"`
}

// purgeExpiredLinks deletes links that stopped working more than olderThan ago (expired or revoked).
func (s *service) purgeExpiredLinks(ctx context.Context, tenantID uuid.UUID, olderThan time.Duration, dryRun bool) (PurgeResult, error) {
	res := PurgeResult{Cutoff: s.now().Add(-olderThan), DryRun: dryRun}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		n, err := s.st.purgeLinks(ctx, tx, res.Cutoff, dryRun)
		if err != nil {
			return err
		}
		res.LinksDeleted = n
		if dryRun || n == 0 {
			return nil
		}
		return s.auditTx(ctx, tx, "try.share_link.purge", "try.share_link", tenantID, nil, map[string]any{"deleted": n, "cutoff": res.Cutoff})
	})
	return res, err
}

// newSigner is the link signer of try's key domain (platform/linktoken, D-056): a checkout or play token never opens a try page.
func newSigner(secret string, previous ...string) *linktoken.Signer {
	return linktoken.NewSigner("try", secret, previous...)
}
