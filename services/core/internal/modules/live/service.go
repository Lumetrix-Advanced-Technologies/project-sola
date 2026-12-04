package live

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

type metrics struct {
	comments    *prometheus.CounterVec   // action
	claims      *prometheus.CounterVec   // to status (locked, ordered, expired, released, cancelled)
	replies     *prometheus.CounterVec   // kind, status
	webhooks    *prometheus.CounterVec   // result
	streams     *prometheus.GaugeVec     // open SSE connections
	lockLatency *prometheus.HistogramVec // comment received → stock locked (seconds)
}

func newMetrics(d *module.Deps) metrics {
	if d.Metrics == nil {
		return metrics{}
	}
	return metrics{
		comments: d.Metrics.Counter(ModuleID, "comments_total", "Live comments processed by outcome", "action"),
		claims:   d.Metrics.Counter(ModuleID, "claims_total", "Live claim (stock lock) state changes", "status"),
		replies:  d.Metrics.Counter(ModuleID, "replies_total", "Replies to live comments", "kind", "status"),
		webhooks: d.Metrics.Counter(ModuleID, "webhooks_total", "Meta live comment webhooks by result", "result"),
		streams:  d.Metrics.Gauge(ModuleID, "stream_connections", "Open live console stream connections"),
		lockLatency: d.Metrics.Histogram(ModuleID, "lock_latency_seconds", "Comment received to stock locked",
			[]float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30}),
	}
}

func inc(c *prometheus.CounterVec, labels ...string) {
	if c != nil {
		c.WithLabelValues(labels...).Inc()
	}
}

type service struct {
	d   *module.Deps
	st  store
	bus *broker
	m   metrics
}

func newService(d *module.Deps) *service {
	return &service{d: d, bus: newBroker(), m: newMetrics(d)}
}

func (s *service) now() time.Time { return s.d.Clock.Now().UTC() }

// ---- ports (resolved at call time: providers may initialise after live or be absent in a deployment) ----

func (s *service) catalog() (contracts.Catalog, error) {
	c, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("catalog_unavailable", "owlERP Stock (catalog) is not available")
	}
	return c, nil
}

func (s *service) inventory() (contracts.Inventory, error) {
	c, err := ports.Get[contracts.Inventory](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("inventory_unavailable", "owlERP Stock (inventory) is not available")
	}
	return c, nil
}

func (s *service) contacts() (contracts.Contacts, bool) {
	c, err := ports.Get[contracts.Contacts](s.d.Ports)
	return c, err == nil
}

func (s *service) links() (contracts.Links, bool) {
	c, err := ports.Get[contracts.Links](s.d.Ports)
	return c, err == nil
}

func (s *service) messenger() (contracts.Messenger, bool) {
	c, err := ports.Get[contracts.Messenger](s.d.Ports)
	return c, err == nil
}

func (s *service) orders() (contracts.Orders, bool) {
	c, err := ports.Get[contracts.Orders](s.d.Ports)
	return c, err == nil
}

// publish writes one event to the outbox inside tx (the business transaction).
func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ string, subject uuid.UUID, data any) error {
	e, err := events.New(tenantID, typ, subject.String(), data)
	if err != nil {
		return err
	}
	return s.d.Bus.PublishTx(ctx, tx, e)
}

// savepoint runs fn inside a SAVEPOINT of tx so a failed port call (another module joining the transaction
// through db.WithTx) cannot poison the business transaction.
func savepoint(ctx context.Context, tx pgx.Tx, fn func() error) error {
	sp, err := db.Unwrap(tx).Begin(ctx)
	if err != nil {
		return err
	}
	if ferr := fn(); ferr != nil {
		_ = sp.Rollback(ctx)
		return ferr
	}
	return sp.Commit(ctx)
}

func actorString(ctx context.Context) string {
	a := audit.ActorFrom(ctx)
	if a.Type == "" {
		return "system"
	}
	return a.String()
}

// ---- sessions ---------------------------------------------------------------------------------

// SessionInput creates a session.
type SessionInput struct {
	Title           string          `json:"title"`
	Platform        string          `json:"platform"`
	AccountID       string          `json:"account_id"`
	ExternalVideoID string          `json:"external_video_id"`
	ScheduledAt     *time.Time      `json:"scheduled_at"`
	LockTTLMinutes  *int            `json:"lock_ttl_minutes"`
	CodePattern     string          `json:"code_pattern"`
	CurrentCode     string          `json:"current_code"`
	Notes           string          `json:"notes"`
	Featured        []FeaturedInput `json:"featured"`
}

// FeaturedInput features a product under a code (product_id or sku; code defaults to the product's live code).
type FeaturedInput struct {
	Code           string     `json:"code"`
	ProductID      *uuid.UUID `json:"product_id"`
	SKU            string     `json:"sku"`
	LivePriceMinor *int64     `json:"live_price_minor"`
	MaxPerCustomer *int       `json:"max_per_customer"`
}

// SessionPatch edits a session (absent fields are unchanged; lock_ttl_minutes 0 or code_pattern "" inherit the
// setting again). version, when given, must match (optimistic locking).
type SessionPatch struct {
	Version         *int       `json:"version"`
	Title           *string    `json:"title"`
	AccountID       *string    `json:"account_id"`
	ExternalVideoID *string    `json:"external_video_id"`
	ScheduledAt     *time.Time `json:"scheduled_at"`
	LockTTLMinutes  *int       `json:"lock_ttl_minutes"`
	CodePattern     *string    `json:"code_pattern"`
	CurrentCode     *string    `json:"current_code"`
	Notes           *string    `json:"notes"`
}

const maxFeatured = 100

func validateSessionFields(s *Session) error {
	var fes []apperr.FieldError
	s.Title = cleanText(s.Title, 200)
	if s.Title == "" {
		fes = append(fes, apperr.Field("title", "required", "title is required"))
	}
	if !ValidPlatform(s.Platform) {
		fes = append(fes, apperr.Field("platform", "invalid", "platform must be facebook or instagram"))
	}
	s.AccountID = strings.TrimSpace(s.AccountID)
	if len(s.AccountID) > 128 {
		fes = append(fes, apperr.Field("account_id", "too_long", "at most 128 characters"))
	}
	s.ExternalVideoID = strings.TrimSpace(s.ExternalVideoID)
	if len(s.ExternalVideoID) > 128 || strings.ContainsAny(s.ExternalVideoID, " \t\n") {
		fes = append(fes, apperr.Field("external_video_id", "invalid", "a Meta video / media id without spaces (max 128)"))
	}
	if s.LockTTLMinutes != nil && (*s.LockTTLMinutes < 1 || *s.LockTTLMinutes > 1440) {
		fes = append(fes, apperr.Field("lock_ttl_minutes", "out_of_range", "1..1440 minutes"))
	}
	s.CodePattern = strings.TrimSpace(s.CodePattern)
	if s.CodePattern != "" {
		if _, err := CompileCodePattern(s.CodePattern); err != nil {
			fes = append(fes, apperr.Field("code_pattern", "invalid", "not a usable regular expression (RE2, max 200, must not match empty text)"))
		}
	}
	s.CurrentCode = NormalizeCode(s.CurrentCode)
	if len(s.CurrentCode) > 24 {
		fes = append(fes, apperr.Field("current_code", "too_long", "at most 24 characters"))
	}
	s.Notes = cleanText(s.Notes, 2000)
	if len(fes) > 0 {
		return apperr.Invalid("invalid session", fes...)
	}
	return nil
}

// resolveFeatured validates featured products against the catalog.
func (s *service) resolveFeatured(ctx context.Context, tenantID uuid.UUID, in []FeaturedInput) ([]Featured, error) {
	if len(in) > maxFeatured {
		return nil, fieldErr("featured", "too_many", "at most 100 featured products")
	}
	out := make([]Featured, 0, len(in))
	if len(in) == 0 {
		return out, nil
	}
	cat, err := s.catalog()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var fes []apperr.FieldError
	for i, f := range in {
		field := func(n string) string { return "featured[" + itoa(i) + "]." + n }
		var p contracts.Product
		switch {
		case f.ProductID != nil && *f.ProductID != uuid.Nil:
			p, err = cat.GetProduct(ctx, tenantID, *f.ProductID)
		case strings.TrimSpace(f.SKU) != "":
			p, err = cat.GetProductBySKU(ctx, tenantID, strings.TrimSpace(f.SKU))
		case strings.TrimSpace(f.Code) != "":
			p, err = s.productByCode(ctx, cat, tenantID, NormalizeCode(f.Code))
		default:
			fes = append(fes, apperr.Field(field("product_id"), "required", "product_id, sku or a catalog code is required"))
			continue
		}
		if err != nil {
			if apperr.IsNotFound(err) {
				fes = append(fes, apperr.Field(field("product_id"), "not_found", "product not found"))
				continue
			}
			return nil, err
		}
		if !p.Active {
			fes = append(fes, apperr.Field(field("product_id"), "inactive", p.SKU+" is not active"))
			continue
		}
		code := NormalizeCode(f.Code)
		if code == "" {
			code = NormalizeCode(p.Code)
		}
		if code == "" && len(p.Codes) > 0 {
			code = NormalizeCode(p.Codes[0])
		}
		if code == "" || len(code) > 24 {
			fes = append(fes, apperr.Field(field("code"), "required", "give a code (the product has no live code)"))
			continue
		}
		if seen[code] {
			fes = append(fes, apperr.Field(field("code"), "duplicate", "code "+code+" is used twice"))
			continue
		}
		seen[code] = true
		if f.LivePriceMinor != nil && *f.LivePriceMinor < 0 {
			fes = append(fes, apperr.Field(field("live_price_minor"), "invalid", "must be >= 0"))
			continue
		}
		if f.MaxPerCustomer != nil && (*f.MaxPerCustomer < 1 || *f.MaxPerCustomer > 100) {
			fes = append(fes, apperr.Field(field("max_per_customer"), "out_of_range", "1..100"))
			continue
		}
		cur := p.BasePrice.Currency
		if cur == "" {
			cur = "BDT"
		}
		out = append(out, Featured{Code: code, ProductID: p.ID, SKU: p.SKU, Name: p.Name, LivePriceMinor: f.LivePriceMinor,
			Currency: cur, MaxPerCustomer: f.MaxPerCustomer, Position: i})
	}
	if len(fes) > 0 {
		return nil, apperr.Invalid("invalid featured products", fes...)
	}
	return out, nil
}

func itoa(i int) string { return strconv.Itoa(i) }

// productByCode resolves a compact code through the catalog (as typed, then with a dash: "A12", "A-12").
func (s *service) productByCode(ctx context.Context, cat contracts.Catalog, tenantID uuid.UUID, code string) (contracts.Product, error) {
	var last error = contracts.ErrProductNotFound
	for _, k := range codeLookupKeys(code) {
		p, err := cat.GetProductByCode(ctx, tenantID, k)
		if err == nil {
			return p, nil
		}
		if !apperr.IsNotFound(err) {
			return p, err
		}
		last = err
	}
	return contracts.Product{}, last
}

// CreateSession creates a scheduled session.
func (s *service) CreateSession(ctx context.Context, tenantID uuid.UUID, in SessionInput) (Session, error) {
	now := s.now()
	sess := Session{ID: ids.New(), Title: in.Title, Platform: strings.ToLower(strings.TrimSpace(in.Platform)), AccountID: in.AccountID,
		ExternalVideoID: in.ExternalVideoID, Status: SessionScheduled, ScheduledAt: in.ScheduledAt, LockTTLMinutes: in.LockTTLMinutes,
		CodePattern: in.CodePattern, CurrentCode: in.CurrentCode, Notes: in.Notes, Stats: map[string]any{},
		CreatedBy: actorString(ctx), CreatedAt: now, UpdatedAt: now, Version: 1, Rev: 1}
	if sess.Platform == "" {
		sess.Platform = PlatformFacebook
	}
	if err := validateSessionFields(&sess); err != nil {
		return Session{}, err
	}
	featured, err := s.resolveFeatured(ctx, tenantID, in.Featured)
	if err != nil {
		return Session{}, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.insertSession(ctx, tx, tenantID, sess); err != nil {
			return err
		}
		if err := s.st.replaceMappings(ctx, tx, tenantID, sess.ID, featured, now); err != nil {
			return err
		}
		if err := s.claimRoute(ctx, tx, tenantID, sess); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "live.session.created", Resource: "live.session",
			ResourceID: sess.ID.String(), After: auditSession(sess, len(featured))})
	})
	if err != nil {
		return Session{}, err
	}
	return s.GetSession(ctx, tenantID, sess.ID)
}

func auditSession(s Session, featured int) map[string]any {
	return map[string]any{"title": s.Title, "platform": s.Platform, "status": s.Status, "external_video_id": s.ExternalVideoID,
		"lock_ttl_minutes": s.LockTTLMinutes, "code_pattern": s.CodePattern, "featured": featured}
}

// claimRoute registers the session's video for webhook routing (no-op without a video id or once ended).
func (s *service) claimRoute(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, sess Session) error {
	if err := s.st.routeRelease(ctx, tx, tenantID, sess.ID); err != nil {
		return err
	}
	if sess.ExternalVideoID == "" || sess.Status == SessionEnded {
		return nil
	}
	for _, key := range videoKeys(sess.ExternalVideoID) {
		ok, err := s.st.routeClaim(ctx, tx, sess.Platform, key, tenantID, sess.ID)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.Conflict("video_in_use", "this live video is already connected to another session")
		}
	}
	return nil
}

// videoKeys are the routing keys of a Meta id: the id itself and, for "<page>_<post>" ids, the post part.
func videoKeys(id string) []string {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	keys := []string{id}
	if i := strings.LastIndexByte(id, '_'); i > 0 && i < len(id)-1 {
		keys = append(keys, id[i+1:])
	}
	return keys
}

// GetSession returns a session with its featured products and effective settings.
func (s *service) GetSession(ctx context.Context, tenantID, id uuid.UUID) (Session, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Session{}, err
	}
	var sess Session
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if sess, err = s.st.getSession(ctx, tx, id, ""); err != nil {
			return err
		}
		if sess.Featured, err = s.st.listMappings(ctx, tx, id); err != nil {
			return err
		}
		counts, err := s.st.sessionCounts(ctx, tx, []uuid.UUID{id})
		sess.Counts = counts[id]
		return err
	})
	sess.EffectiveLockTTLMinutes = int(cfg.lockTTL(sess) / time.Minute)
	return sess, err
}

// ListSessions lists sessions newest first with light counts.
func (s *service) ListSessions(ctx context.Context, tenantID uuid.UUID, f sessionFilter, after *pageCursor, limit int) ([]Session, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var out []Session
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if out, err = s.st.listSessions(ctx, tx, f, after, limit); err != nil {
			return err
		}
		idsList := make([]uuid.UUID, len(out))
		for i := range out {
			idsList[i] = out[i].ID
		}
		counts, err := s.st.sessionCounts(ctx, tx, idsList)
		if err != nil {
			return err
		}
		featured, err := s.st.mappingsFor(ctx, tx, idsList)
		if err != nil {
			return err
		}
		for i := range out {
			out[i].Counts = counts[out[i].ID]
			if f, ok := featured[out[i].ID]; ok {
				out[i].Featured = f
			} else {
				out[i].Featured = []Featured{}
			}
			out[i].EffectiveLockTTLMinutes = int(cfg.lockTTL(out[i]) / time.Minute)
		}
		return nil
	})
	return out, err
}

// UpdateSession patches a session.
func (s *service) UpdateSession(ctx context.Context, tenantID, id uuid.UUID, p SessionPatch) (Session, error) {
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		sess, err := s.st.getSession(ctx, tx, id, "update")
		if err != nil {
			return err
		}
		if p.Version != nil && *p.Version != sess.Version {
			return apperr.Conflict("version_conflict", "the session was changed by someone else; reload and retry")
		}
		before := auditSession(sess, 0)
		videoBefore := sess.ExternalVideoID
		if sess.Status == SessionEnded && (p.ExternalVideoID != nil || p.LockTTLMinutes != nil || p.CodePattern != nil ||
			p.CurrentCode != nil || p.ScheduledAt != nil || p.AccountID != nil) {
			return apperr.Conflict("session_ended", "an ended session can only change its title and notes")
		}
		if p.Title != nil {
			sess.Title = *p.Title
		}
		if p.AccountID != nil {
			sess.AccountID = *p.AccountID
		}
		if p.ExternalVideoID != nil {
			sess.ExternalVideoID = *p.ExternalVideoID
		}
		if p.ScheduledAt != nil {
			sess.ScheduledAt = p.ScheduledAt
		}
		if p.LockTTLMinutes != nil {
			if *p.LockTTLMinutes == 0 {
				sess.LockTTLMinutes = nil
			} else {
				v := *p.LockTTLMinutes
				sess.LockTTLMinutes = &v
			}
		}
		if p.CodePattern != nil {
			sess.CodePattern = *p.CodePattern
		}
		if p.CurrentCode != nil {
			sess.CurrentCode = *p.CurrentCode
		}
		if p.Notes != nil {
			sess.Notes = *p.Notes
		}
		if err := validateSessionFields(&sess); err != nil {
			return err
		}
		sess.UpdatedAt = s.now()
		if err := s.st.updateSession(ctx, tx, sess); err != nil {
			return err
		}
		if strings.TrimSpace(videoBefore) != sess.ExternalVideoID {
			if err := s.claimRoute(ctx, tx, tenantID, sess); err != nil {
				return err
			}
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "live.session.updated", Resource: "live.session",
			ResourceID: id.String(), Before: before, After: auditSession(sess, 0)})
	})
	if err != nil {
		return Session{}, err
	}
	s.bus.notify(tenantID, id)
	return s.GetSession(ctx, tenantID, id)
}

// SetFeatured replaces the session's featured products.
func (s *service) SetFeatured(ctx context.Context, tenantID, id uuid.UUID, in []FeaturedInput) (Session, error) {
	featured, err := s.resolveFeatured(ctx, tenantID, in)
	if err != nil {
		return Session{}, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		sess, err := s.st.getSession(ctx, tx, id, "update")
		if err != nil {
			return err
		}
		if sess.Status == SessionEnded {
			return apperr.Conflict("session_ended", "featured products of an ended session are history")
		}
		if err := s.st.replaceMappings(ctx, tx, tenantID, id, featured, s.now()); err != nil {
			return err
		}
		sess.UpdatedAt = s.now()
		if err := s.st.updateSession(ctx, tx, sess); err != nil { // bumps version + rev (stream)
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "live.session.featured_set", Resource: "live.session",
			ResourceID: id.String(), After: map[string]any{"featured": len(featured)}})
	})
	if err != nil {
		return Session{}, err
	}
	s.bus.notify(tenantID, id)
	return s.GetSession(ctx, tenantID, id)
}

// AddFeatured adds (or replaces by code) one featured product.
func (s *service) AddFeatured(ctx context.Context, tenantID, id uuid.UUID, in FeaturedInput) (Session, error) {
	sess, err := s.GetSession(ctx, tenantID, id)
	if err != nil {
		return Session{}, err
	}
	one, err := s.resolveFeatured(ctx, tenantID, []FeaturedInput{in})
	if err != nil {
		return Session{}, err
	}
	list := make([]FeaturedInput, 0, len(sess.Featured)+1)
	for _, f := range sess.Featured {
		if f.Code == one[0].Code {
			continue
		}
		pid := f.ProductID
		list = append(list, FeaturedInput{Code: f.Code, ProductID: &pid, LivePriceMinor: f.LivePriceMinor, MaxPerCustomer: f.MaxPerCustomer})
	}
	list = append(list, in)
	if strings.TrimSpace(in.Code) == "" {
		list[len(list)-1].Code = one[0].Code
	}
	return s.SetFeatured(ctx, tenantID, id, list)
}

// RemoveFeatured removes a featured code.
func (s *service) RemoveFeatured(ctx context.Context, tenantID, id uuid.UUID, code string) (Session, error) {
	sess, err := s.GetSession(ctx, tenantID, id)
	if err != nil {
		return Session{}, err
	}
	code = NormalizeCode(code)
	list := make([]FeaturedInput, 0, len(sess.Featured))
	found := false
	for _, f := range sess.Featured {
		if f.Code == code {
			found = true
			continue
		}
		pid := f.ProductID
		list = append(list, FeaturedInput{Code: f.Code, ProductID: &pid, LivePriceMinor: f.LivePriceMinor, MaxPerCustomer: f.MaxPerCustomer})
	}
	if !found {
		return Session{}, apperr.NotFound("featured code", code)
	}
	return s.SetFeatured(ctx, tenantID, id, list)
}

// DeleteSession deletes a scheduled session that never received comments.
func (s *service) DeleteSession(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		sess, err := s.st.getSession(ctx, tx, id, "update")
		if err != nil {
			return err
		}
		has, err := s.st.sessionHasComments(ctx, tx, id)
		if err != nil {
			return err
		}
		if sess.Status != SessionScheduled || has {
			return apperr.Conflict("session_has_history", "only a scheduled session without comments can be deleted; end it instead")
		}
		if err := s.st.routeRelease(ctx, tx, tenantID, id); err != nil {
			return err
		}
		if err := s.st.deleteSession(ctx, tx, id); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "live.session.deleted", Resource: "live.session",
			ResourceID: id.String(), Before: auditSession(sess, 0)})
	})
}

// StartSession moves a scheduled session to live (idempotent for a live session).
func (s *service) StartSession(ctx context.Context, tenantID, id uuid.UUID) (Session, error) {
	started := false
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		started, err = s.startTx(ctx, tx, tenantID, id)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	if started {
		s.bus.notify(tenantID, id)
	}
	return s.GetSession(ctx, tenantID, id)
}

func (s *service) startTx(ctx context.Context, tx pgx.Tx, tenantID, id uuid.UUID) (bool, error) {
	sess, err := s.st.getSession(ctx, tx, id, "update")
	if err != nil {
		return false, err
	}
	switch sess.Status {
	case SessionLive:
		return false, nil
	case SessionEnded:
		return false, apperr.Conflict("session_ended", "the session has ended; create a new one")
	}
	now := s.now()
	sess.Status, sess.StartedAt, sess.UpdatedAt = SessionLive, &now, now
	if err := s.st.updateSession(ctx, tx, sess); err != nil {
		return false, err
	}
	if err := s.claimRoute(ctx, tx, tenantID, sess); err != nil {
		return false, err
	}
	if err := s.publish(ctx, tx, tenantID, EvSessionStarted, sess.ID, sessionEvent{SessionID: sess.ID,
		ChannelAccountID: sess.AccountID, VideoID: sess.ExternalVideoID, Platform: sess.Platform, Title: sess.Title,
		StartedAt: sess.StartedAt}); err != nil {
		return false, err
	}
	return true, s.d.Audit.Record(ctx, tx, audit.Entry{Action: "live.session.started", Resource: "live.session",
		ResourceID: id.String(), After: auditSession(sess, 0)})
}

// EndResult reports an ended session.
type EndResult struct {
	Session  Session     `json:"session"`
	Released []uuid.UUID `json:"released_claim_ids"`
}

// EndSession ends a live (or cancels a scheduled) session; freezes its stats snapshot and, when asked or when
// release_on_end is set, releases the claims still locked.
func (s *service) EndSession(ctx context.Context, tenantID, id uuid.UUID, releaseLocked *bool) (EndResult, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return EndResult{}, err
	}
	release := cfg.ReleaseOnEnd
	if releaseLocked != nil {
		release = *releaseLocked
	}
	ended := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		sess, err := s.st.getSession(ctx, tx, id, "update")
		if err != nil {
			return err
		}
		if sess.Status == SessionEnded {
			return nil
		}
		now := s.now()
		stats, err := s.statsTx(ctx, tx, sess)
		if err != nil {
			return err
		}
		sess.Status, sess.EndedAt, sess.UpdatedAt = SessionEnded, &now, now
		sess.Stats = stats.snapshot()
		if err := s.st.updateSession(ctx, tx, sess); err != nil {
			return err
		}
		if err := s.st.routeRelease(ctx, tx, tenantID, id); err != nil {
			return err
		}
		es := &sessionEventStats{Comments: stats.Comments, Locks: stats.Claims, Conversions: stats.Ordered + stats.Cancelled,
			Expired: stats.Expired, Released: stats.Released, RevenueMinor: stats.RevenueMinor, Currency: stats.Currency}
		if err := s.publish(ctx, tx, tenantID, EvSessionEnded, sess.ID, sessionEvent{SessionID: sess.ID,
			ChannelAccountID: sess.AccountID, VideoID: sess.ExternalVideoID, Platform: sess.Platform, Title: sess.Title,
			StartedAt: sess.StartedAt, EndedAt: sess.EndedAt, Stats: es}); err != nil {
			return err
		}
		ended = true
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "live.session.ended", Resource: "live.session",
			ResourceID: id.String(), After: map[string]any{"stats": sess.Stats, "release_locked": release}})
	})
	if err != nil {
		return EndResult{}, err
	}
	res := EndResult{Released: []uuid.UUID{}}
	if ended && release {
		var locked []uuid.UUID
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			var err error
			locked, err = s.st.lockedClaimIDs(ctx, tx, id)
			return err
		}); err != nil {
			return res, err
		}
		for _, cid := range locked {
			if _, err := s.ReleaseClaim(ctx, tenantID, cid, "session_ended"); err != nil {
				if apperr.HasCode(err, "claim_not_locked") {
					continue
				}
				return res, err
			}
			res.Released = append(res.Released, cid)
		}
		if len(res.Released) > 0 {
			// the snapshot was frozen before these releases: re-freeze it so GET /sessions/{id} stats agree
			// with the claims (the live.session.ended event keeps the at-end figures)
			if err := s.refreezeStats(ctx, tenantID, id); err != nil {
				return res, err
			}
		}
	}
	s.bus.notify(tenantID, id)
	res.Session, err = s.GetSession(ctx, tenantID, id)
	return res, err
}

// refreezeStats recomputes the frozen stats snapshot of an ended session.
func (s *service) refreezeStats(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		sess, err := s.st.getSession(ctx, tx, id, "update")
		if err != nil {
			return err
		}
		if sess.Status != SessionEnded {
			return nil
		}
		stats, err := s.statsTx(ctx, tx, sess)
		if err != nil {
			return err
		}
		sess.Stats, sess.UpdatedAt = stats.snapshot(), s.now()
		return s.st.updateSession(ctx, tx, sess)
	})
}

var errStop = errors.New("live: stop")

// ListComments lists the comments of a session (newest first by default).
func (s *service) ListComments(ctx context.Context, tenantID uuid.UUID, f commentFilter, after *pageCursor, limit int, newestFirst bool) ([]Comment, error) {
	var out []Comment
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := s.st.getSession(ctx, tx, f.SessionID, ""); err != nil {
			return err
		}
		var err error
		out, err = s.st.listComments(ctx, tx, f, after, limit, newestFirst)
		return err
	})
	if out == nil {
		out = []Comment{}
	}
	return out, err
}

// ListClaims lists claims newest first.
func (s *service) ListClaims(ctx context.Context, tenantID uuid.UUID, f claimFilter, after *pageCursor, limit int) ([]Claim, error) {
	var out []Claim
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if f.SessionID != nil {
			if _, err := s.st.getSession(ctx, tx, *f.SessionID, ""); err != nil {
				return err
			}
		}
		var err error
		out, err = s.st.listClaims(ctx, tx, f, after, limit)
		return err
	})
	if out == nil {
		out = []Claim{}
	}
	return out, err
}

// GetClaim returns one claim.
func (s *service) GetClaim(ctx context.Context, tenantID, id uuid.UUID) (Claim, error) {
	var c Claim
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		c, err = s.st.getClaim(ctx, tx, id, false)
		return err
	})
	return c, err
}
