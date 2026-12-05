package connect

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Catalog landing links (follow-up, 2026-12-04). Meta catalog and Google Merchant Center products send buyers to the
// shop's own checkout (Profile.LandingLink). Before this, publish put one checkout link per product into the catalog:
// a checkout link is single-use (after the first buyer's order every later shopper saw that buyer's order page) and
// expires with checkout's max_link_ttl_hours (90 days). Now the catalog carries a stable landing link per (connection,
// product) and variant:
//
//	GET /public/v1/connect/l/{slug}?v=<variant id>   → 303 to a fresh checkout link for one unit of that variant
//
// so every visitor gets their own link and nothing expires while the listing exists. Listings published before
// carry the old link: the sweep connect.landing_sweep re-publishes them (and any published listing whose landing
// link the channel has not accepted yet).

const (
	LandingPath      = "/public/v1/connect/l/"
	JobLandingSweep  = "connect.landing_sweep"
	landingTTL       = 48 * time.Hour // each visitor's own checkout link
	landingIPPerMin  = 60
	landingSweepEach = 15 * time.Minute
)

var landingSlugRe = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)

func newLandingSlug() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// landingPlatforms are the platforms whose listings carry a landing link.
func landingPlatforms() []string {
	var out []string
	for _, p := range commerce.PlatformNames() {
		if prof, ok := commerce.ProfileOf(p); ok && prof.LandingLink {
			out = append(out, p)
		}
	}
	return out
}

type landingRow struct {
	ID   uuid.UUID
	Slug string
}

// ensureLandingLink returns the (connection, product) landing link, creating it on first use.
func (s *service) ensureLandingLink(ctx context.Context, tid, connID, productID uuid.UUID) (landingRow, error) {
	var out landingRow
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT id, slug FROM connect.landing_links WHERE connection_id=$1 AND product_id=$2`, connID, productID).
			Scan(&out.ID, &out.Slug)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		slug, err := newLandingSlug()
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO connect.landing_links (id, tenant_id, connection_id, product_id, slug, created_at)
			VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (tenant_id, connection_id, product_id) DO UPDATE SET slug = connect.landing_links.slug
			RETURNING id, slug`, ids.New(), tid, connID, productID, slug, s.now()).Scan(&out.ID, &out.Slug)
	})
	return out, err
}

// landingURLs fills the listing's and each variant's landing link (publish). ok is false when there is nothing to
// land on: checkout is not installed or no public origin is configured (the channel then reports the missing link).
func (s *service) landingURLs(ctx context.Context, tid uuid.UUID, c Connection, productID uuid.UUID, in *commerce.ListingInput) (landingRow, bool) {
	if !ports.Has[contracts.Links](s.d.Ports) {
		return landingRow{}, false
	}
	gcfg, err := s.settings(ctx, uuid.Nil)
	base := strings.TrimRight(gcfg.CallbackBaseURL, "/")
	if err != nil || base == "" {
		return landingRow{}, false
	}
	lk, err := s.ensureLandingLink(ctx, tid, c.ID, productID)
	if err != nil {
		s.d.Log.Warn("connect: no landing link", "connection", c.ID, "code", apperr.From(err).Code)
		return landingRow{}, false
	}
	in.CheckoutURL = base + LandingPath + lk.Slug
	for i := range in.Variants {
		if in.Variants[i].Ref != "" && in.Variants[i].Ref != productID.String() {
			in.Variants[i].CheckoutURL = in.CheckoutURL + "?v=" + in.Variants[i].Ref
		}
	}
	return lk, true
}

// landingPublished records that the channel accepted a listing carrying the landing link.
func (s *service) landingPublished(ctx context.Context, tid uuid.UUID, lk landingRow, externalListingID string) {
	if lk.ID == uuid.Nil {
		return
	}
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE connect.landing_links SET published_at=$2, external_listing_id=$3 WHERE id=$1`, lk.ID, s.now(), externalListingID)
		return err
	}); err != nil {
		s.d.Log.Warn("connect: landing link not marked published", "code", apperr.From(err).Code)
	}
}

// --- the public landing route ---------------------------------------------------------------------------------------

var landingTpl = template.Must(template.New("landing").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{if .Shop}}{{.Shop}}{{else}}Shop{{end}}</title>
<style>body{font-family:system-ui,sans-serif;background:#f6f7f7;color:#1f2a2c;margin:0;padding:24px;line-height:1.5}
main{max-width:480px;margin:10vh auto 0;background:#fff;border-radius:12px;padding:24px;box-shadow:0 1px 3px rgba(0,0,0,.12)}
h1{font-size:20px;margin:0 0 8px}</style></head><body><main>
<h1>{{if .Shop}}{{.Shop}}{{else}}This shop{{end}}</h1>
<p>{{.Message}}</p>
</main></body></html>`))

func (m *Module) landingPage(w http.ResponseWriter, status int, shop, msg string) {
	securityHeaders(w)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var buf bytes.Buffer
	_ = landingTpl.Execute(&buf, map[string]string{"Shop": shop, "Message": msg})
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// landing serves GET /public/v1/connect/l/{slug}: a fresh checkout link for one unit of the product (the variant the
// buyer picked on the channel), 303. Shopper-facing: the pages present the shop, never owletly's internals.
func (m *Module) landing(w http.ResponseWriter, r *http.Request) {
	s := m.svc
	ctx := r.Context()
	ip := httpx.ClientIP(ctx)
	if d, err := cache.RateLimit(ctx, s.d.Cache, "rl:connect:landing:"+ip, cache.PerMinute(landingIPPerMin)); err == nil && !d.Allowed {
		w.Header().Set("Retry-After", "60")
		m.landingPage(w, http.StatusTooManyRequests, "", "Too many requests. Please try again in a minute.")
		return
	}
	slug := chi.URLParam(r, "slug")
	gone := "This product is not available here any more."
	if !landingSlugRe.MatchString(slug) {
		m.landingPage(w, http.StatusNotFound, "", gone)
		return
	}
	var tid, connID, productID uuid.UUID
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT tenant_id, connection_id, product_id FROM connect.route_landing($1)`, slug).Scan(&tid, &connID, &productID)
	})
	if err != nil {
		m.landingPage(w, http.StatusNotFound, "", gone)
		return
	}
	shop := ""
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tid); err == nil {
			shop = p.Name
		}
	}
	if err := httpx.CheckModuleFor(ctx, tid); err != nil {
		m.landingPage(w, http.StatusServiceUnavailable, shop, "This shop's checkout is not available right now. Please try again later.")
		return
	}
	url, err := s.landingCheckout(ctx, tid, connID, productID, r.URL.Query().Get("v"))
	switch {
	case err == nil:
		securityHeaders(w)
		http.Redirect(w, r, url, http.StatusSeeOther)
	case apperr.IsNotFound(err) || apperr.HasCode(err, "connection_disconnected"):
		m.landingPage(w, http.StatusGone, shop, gone)
	default:
		s.d.Log.Warn("connect: landing link failed", "tenant_id", tid, "code", apperr.From(err).Code)
		m.landingPage(w, http.StatusServiceUnavailable, shop, "This shop's checkout is not available right now. Please try again later.")
	}
}

// landingCheckout issues the visitor's own checkout link for one unit of the variant (or the product).
func (s *service) landingCheckout(ctx context.Context, tid, connID, productID uuid.UUID, variant string) (string, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return "", err
	}
	c, err := s.getConnection(ctx, tid, connID)
	if err != nil {
		return "", err
	}
	if c.Status == StatusDisconnected {
		return "", apperr.Conflict("connection_disconnected", "the connection was disconnected")
	}
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return "", err
	}
	links, err := ports.Get[contracts.Links](s.d.Ports)
	if err != nil {
		return "", err
	}
	prod, err := cat.GetProduct(ctx, tid, productID)
	if err != nil {
		return "", err
	}
	target := prod.ID
	if prod.VariantCount > 0 {
		vars, err := cat.ListVariants(ctx, tid, prod.ID)
		if err != nil {
			return "", err
		}
		if len(vars) == 0 {
			return "", apperr.NotFound("product", productID)
		}
		target = vars[0].ID
		if vid, err := uuid.Parse(strings.TrimSpace(variant)); err == nil {
			for _, v := range vars {
				if v.ID == vid {
					target = v.ID
				}
			}
		}
	}
	u, _, err := links.IssueOrderLink(ctx, tid, contracts.LinkInput{Purpose: contracts.LinkCheckout, Channel: contracts.ChannelWeb,
		Cart: []contracts.CartLine{{ProductID: target, Qty: qtyOne}}, TTL: landingTTL})
	if err != nil {
		return "", err
	}
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE connect.landing_links SET visits=visits+1, last_visit_at=$3 WHERE connection_id=$1 AND product_id=$2`,
			connID, productID, s.now())
		return err
	})
	return u, nil
}

// --- the sweep ----------------------------------------------------------------------------------------------------

// runLandingSweep re-publishes listings on landing-link platforms that do not carry an accepted landing link (those
// published with a single-use checkout link before 2026-12-04; a publish that failed after the link was created).
func (s *service) runLandingSweep(ctx context.Context, _ jobs.Job) error {
	type due struct{ tid, conn, product uuid.UUID }
	var rows []due
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rs, err := tx.Query(ctx, `SELECT tenant_id, connection_id, product_id FROM connect.landing_due($1, 500)`, landingPlatforms())
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var d due
			if err := rs.Scan(&d.tid, &d.conn, &d.product); err != nil {
				return err
			}
			rows = append(rows, d)
		}
		return rs.Err()
	}); err != nil {
		return err
	}
	byConn := map[uuid.UUID][]uuid.UUID{}
	tenantOf := map[uuid.UUID]uuid.UUID{}
	for _, d := range rows {
		if len(byConn[d.conn]) < 50 {
			byConn[d.conn] = append(byConn[d.conn], d.product)
		}
		tenantOf[d.conn] = d.tid
	}
	for conn, products := range byConn {
		tid := tenantOf[conn]
		if s.d.RefuseIfKilled(ctx, tid) != nil || !ports.Has[contracts.Links](s.d.Ports) {
			continue
		}
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return s.enqueue(ctx, tx, tid, JobPushCatalog, connJob{ConnectionID: conn, Trigger: TriggerSchedule, ProductIDs: products},
				"connect:landing:"+conn.String(), time.Time{})
		}); err != nil {
			s.d.Log.Warn("connect: landing sweep could not queue a publish", "connection", conn, "code", apperr.From(err).Code)
		}
	}
	return nil
}
