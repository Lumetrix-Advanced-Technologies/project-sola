package try

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Analytics limits.
const (
	maxAnalyticsDays     = 366
	defaultAnalyticsDays = 30
	defaultTopProducts   = 20
	maxTopProducts       = 100
)

// Metrics is a funnel with its rates. Rates are basis points (10000 = 100 %) of visits: how many visits
// launched AR, clicked the order button, ended in an order.
type Metrics struct {
	Counts
	ARRateBP         int64 `json:"ar_rate_bp"`
	CTARateBP        int64 `json:"cta_rate_bp"`
	ConversionRateBP int64 `json:"conversion_rate_bp"`
	// CTAConversionRateBP is orders per order-button visit (how well the checkout converts those who tapped).
	CTAConversionRateBP int64 `json:"cta_conversion_rate_bp"`
}

func metricsOf(c Counts) Metrics {
	return Metrics{Counts: c, ARRateBP: rateBP(c.ARSessions, c.Views), CTARateBP: rateBP(c.CTASessions, c.Views),
		ConversionRateBP: rateBP(c.Conversions, c.Views), CTAConversionRateBP: rateBP(c.Conversions, c.CTASessions)}
}

// ProductMetrics is the funnel of one product.
type ProductMetrics struct {
	ProductID uuid.UUID `json:"product_id"`
	SKU       string    `json:"sku,omitempty"`
	Name      string    `json:"name,omitempty"`
	Metrics
}

// DayMetrics is the funnel of one calendar day of the workspace's zone (Analytics.Timezone).
type DayMetrics struct {
	Day string `json:"day"`
	Metrics
}

// GroupMetrics is the funnel of one device class or operating system.
type GroupMetrics struct {
	Key string `json:"key"`
	Metrics
}

// Analytics is GET /v1/try/analytics.
type Analytics struct {
	From     time.Time        `json:"from"`
	To       time.Time        `json:"to"`
	Totals   Metrics          `json:"totals"`
	Products []ProductMetrics `json:"products"`
	Daily    []DayMetrics     `json:"daily"`
	Devices  []GroupMetrics   `json:"devices"`
	OS       []GroupMetrics   `json:"os"`
	// Timezone is the IANA zone of Daily's days and of date-only bounds: the workspace's own (BUG-1043; Asia/Dhaka
	// for a Bangladeshi workspace).
	Timezone string `json:"timezone" ts:"?"`
}

// AnalyticsQuery selects the range (From inclusive, To exclusive), an optional product and the product list size.
// Loc is the workspace's zone (the days of Daily); nil is Asia/Dhaka.
type AnalyticsQuery struct {
	From      time.Time
	To        time.Time
	ProductID *uuid.UUID
	Limit     int
	Loc       *time.Location
}

// parseRangeBound reads a range bound: a calendar date of loc (YYYY-MM-DD; loc midnight) or an RFC 3339 instant.
func parseRangeBound(field, raw string, loc *time.Location) (t time.Time, dateOnly bool, err error) {
	raw = strings.TrimSpace(raw)
	if d, e := clock.ParseDateIn(raw, loc); e == nil {
		return d, true, nil
	}
	if i, e := time.Parse(time.RFC3339, raw); e == nil {
		return i.UTC(), false, nil
	}
	return time.Time{}, false, apperr.Invalid("invalid range", apperr.Field(field, "invalid", "use YYYY-MM-DD (a day of the workspace's time zone) or an RFC 3339 timestamp"))
}

// ResolveRange turns the from / to query strings into a half-open [from, to) range of instants (UTC). Dates are days
// of loc, the workspace's zone (BUG-1043). Empty values default to the last 30 days including today; a date-only
// `to` is inclusive (the whole day counts, 23 or 25 hours on a daylight-saving change).
func ResolveRange(fromRaw, toRaw string, now time.Time, loc *time.Location) (from, to time.Time, err error) {
	today := clock.StartOfDayIn(now, loc)
	from, to = today.AddDate(0, 0, -(defaultAnalyticsDays-1)), today.AddDate(0, 0, 1)
	if strings.TrimSpace(fromRaw) != "" {
		if from, _, err = parseRangeBound("from", fromRaw, loc); err != nil {
			return
		}
	}
	if strings.TrimSpace(toRaw) != "" {
		var dateOnly bool
		if to, dateOnly, err = parseRangeBound("to", toRaw, loc); err != nil {
			return
		}
		if dateOnly {
			to = to.AddDate(0, 0, 1) // in loc: the next midnight
		}
	}
	from, to = from.UTC(), to.UTC()
	if !to.After(from) {
		return from, to, apperr.Invalid("invalid range", apperr.Field("to", "out_of_range", "to must be after from"))
	}
	if to.Sub(from) > maxAnalyticsDays*24*time.Hour {
		return from, to, apperr.Invalid("invalid range", apperr.Field("to", "out_of_range", "the range may span at most 366 days"))
	}
	return from, to, nil
}

// dayZone is the zone the workspace counts its days in (tenant.timezone, D-024; BUG-1043). While the profile cannot
// be read the analytics still answer, in Dhaka days, and say so in Analytics.Timezone.
func (s *service) dayZone(ctx context.Context, tenantID uuid.UUID) *time.Location {
	_, loc, err := contracts.WorkspaceZone(ctx, s.d.Ports, tenantID)
	if err != nil && ports.Has[contracts.Workspace](s.d.Ports) {
		s.d.Log.Warn("try: workspace time zone unavailable; analytics in Dhaka days", "tenant_id", tenantID, "err", err)
	}
	return loc
}

// Analytics computes views, AR launches, order-button clicks and conversions: overall, per product, per
// day of the workspace's zone, per device class and per OS. Product names are resolved through the catalog when it is there.
func (s *service) Analytics(ctx context.Context, tenantID uuid.UUID, q AnalyticsQuery) (Analytics, error) {
	if q.Limit <= 0 {
		q.Limit = defaultTopProducts
	}
	if q.Limit > maxTopProducts {
		q.Limit = maxTopProducts
	}
	loc := q.Loc
	if loc == nil {
		loc = clock.Dhaka
	}
	out := Analytics{From: q.From, To: q.To, Products: []ProductMetrics{}, Daily: []DayMetrics{}, Devices: []GroupMetrics{}, OS: []GroupMetrics{},
		Timezone: clock.ZoneName(loc)}
	var days []dayCounts
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		tot, err := s.st.totals(ctx, tx, q.From, q.To, q.ProductID)
		if err != nil {
			return err
		}
		out.Totals = metricsOf(tot)
		prods, err := s.st.byProduct(ctx, tx, q.From, q.To, q.ProductID, q.Limit)
		if err != nil {
			return err
		}
		for _, p := range prods {
			out.Products = append(out.Products, ProductMetrics{ProductID: p.ProductID, Metrics: metricsOf(p.Counts)})
		}
		if days, err = s.st.byDay(ctx, tx, q.From, q.To, q.ProductID, clock.ZoneName(loc)); err != nil {
			return err
		}
		devs, err := s.st.byColumn(ctx, tx, "device", q.From, q.To, q.ProductID)
		if err != nil {
			return err
		}
		for _, g := range devs {
			out.Devices = append(out.Devices, GroupMetrics{Key: g.Key, Metrics: metricsOf(g.Counts)})
		}
		oss, err := s.st.byColumn(ctx, tx, "os", q.From, q.To, q.ProductID)
		if err != nil {
			return err
		}
		for _, g := range oss {
			out.OS = append(out.OS, GroupMetrics{Key: g.Key, Metrics: metricsOf(g.Counts)})
		}
		return nil
	})
	if err != nil {
		return Analytics{}, err
	}
	out.Daily = fillDays(days, q.From, q.To, loc)
	s.nameProducts(ctx, tenantID, out.Products)
	return out, nil
}

// fillDays returns one entry per calendar day of loc in [from, to), zero-filled where nothing happened, so a
// chart needs no gap handling.
func fillDays(have []dayCounts, from, to time.Time, loc *time.Location) []DayMetrics {
	byDay := make(map[string]Counts, len(have))
	for _, d := range have {
		byDay[d.Day] = d.Counts
	}
	out := []DayMetrics{}
	for d := clock.StartOfDayIn(from, loc); d.Before(to); d = d.AddDate(0, 0, 1) {
		key := d.Format("2006-01-02")
		out = append(out, DayMetrics{Day: key, Metrics: metricsOf(byDay[key])})
		if len(out) > maxAnalyticsDays+1 {
			break
		}
	}
	return out
}

// nameProducts adds SKU and name to the product rows (best effort: a missing catalog or product just leaves them blank).
func (s *service) nameProducts(ctx context.Context, tenantID uuid.UUID, rows []ProductMetrics) {
	cat, err := s.catalog()
	if err != nil {
		return
	}
	for i := range rows {
		if p, err := cat.GetProduct(ctx, tenantID, rows[i].ProductID); err == nil {
			rows[i].SKU, rows[i].Name = p.SKU, p.Name
		}
	}
}

// ListSessions lists visits newest first (fetch limit+1 for the next page).
func (s *service) ListSessions(ctx context.Context, tenantID uuid.UUID, f sessionFilter, limit int) ([]Session, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Session, error) {
		return s.st.listSessions(ctx, tx, f, limit)
	})
}
