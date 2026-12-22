package billing

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// Month-end exchange rates for the revenue report, fetched automatically and approved by a person (founders' P2-08,
// D-1095: "an AUD total with automated management with HITL"; alpha-plan P2d).
//
//   - Job billing.fx_fetch (every few hours) reads the PUBLISHED rates: the Reserve Bank of Australia's F11.1 table
//     (A$1 = USD, the 4 pm Sydney indicative rate) and Bangladesh Bank's FX rate sheet (USD/BDT weighted average rate).
//     During month M it keeps one PROPOSAL per pair for M, refreshed with the latest published day, so the proposal
//     standing when M ends is M's month-end rate. Pairs: AUD→USD (RBA), USD→BDT (Bangladesh Bank) and the cross
//     AUD→BDT (= AUD→USD × USD→BDT), enough to convert every billing currency to AUD (or USD).
//   - Nothing reaches the revenue report until a person approves the month's proposals after the month has ended
//     (action billing.review_fx_rates): approved rates enter billing.fx_rates dated as published, audited with the
//     reviewer; rejected ones are refetched or entered by hand (billing.set_fx_rate).
//   - Action billing.close_month freezes a month once its rates are approved: the AUD totals (per settlement account,
//     the one holder and overall) and the rates used are stored (billing.revenue_months). Voided invoices reverse in the month they are voided (revenue.go).
//   - In simulator integration mode (dev, test) the sources are a simulator with fixed rates; nothing is fetched.

// FX sources.
const (
	FXSourcePublished = "published"
	FXSourceSimulator = "simulator"
)

// Proposal statuses.
const (
	FXProposed = "proposed"
	FXApproved = "approved"
	FXRejected = "rejected"
)

// Jobs and actions.
const (
	JobFXFetch           = "billing.fx_fetch"
	ActionFetchFXRates   = "billing.fetch_fx_rates"
	ActionListFXProposal = "billing.list_fx_proposals"
	ActionReviewFXRates  = "billing.review_fx_rates"
	ActionCloseMonth     = "billing.close_month"
	ActionListMonths     = "billing.list_revenue_months"
)

// FXFetchInterval is how often job billing.fx_fetch runs.
const FXFetchInterval = 6 * time.Hour

// Source labels stored with the rates.
const (
	srcRBA   = "Reserve Bank of Australia F11.1 (A$1=USD, 4 pm Sydney)"
	srcBB    = "Bangladesh Bank FX rate sheet (USD/BDT weighted average)"
	srcCross = "cross rate: RBA A$1=USD × Bangladesh Bank USD/BDT"
	srcSim   = "simulator (dev/test only)"
)

// FXSettings configure the automatic month-end rates (setting fx).
type FXSettings struct {
	// AutoFetch: job billing.fx_fetch proposes rates (a person still approves them). Off: rates are entered by hand.
	AutoFetch bool `json:"auto_fetch"`
	// Source: published (the RBA and Bangladesh Bank pages) | simulator (fixed rates). Simulator integration mode
	// always uses the simulator.
	Source            string `json:"source"`
	RBAURL            string `json:"rba_url"`
	BangladeshBankURL string `json:"bangladesh_bank_url"`
}

func (f FXSettings) validate() []apperr.FieldError {
	var fes []apperr.FieldError
	if f.Source != "" && f.Source != FXSourcePublished && f.Source != FXSourceSimulator {
		fes = append(fes, apperr.Field("fx.source", "invalid", "published | simulator"))
	}
	return fes
}

func fxSchema() map[string]any {
	url := map[string]any{"type": "string", "pattern": "^https://[^\\s]+$", "maxLength": 300}
	return map[string]any{"type": "object", "additionalProperties": false,
		"description": "Month-end exchange rates for the AUD revenue total: fetched from the Reserve Bank of Australia and Bangladesh Bank, approved by a person (P2-08).",
		"properties": map[string]any{
			"auto_fetch":          map[string]any{"type": "boolean", "description": "Propose the month's rates automatically (job billing.fx_fetch). A person approves them with billing.review_fx_rates."},
			"source":              map[string]any{"type": "string", "enum": []any{FXSourcePublished, FXSourceSimulator}, "description": "published (RBA and Bangladesh Bank) or simulator (fixed rates); simulator integration mode always uses the simulator."},
			"rba_url":             url,
			"bangladesh_bank_url": url,
		}}
}

func fxDefaults() map[string]any {
	return map[string]any{"auto_fetch": true, "source": FXSourcePublished,
		"rba_url":             "https://www.rba.gov.au/statistics/tables/csv/f11.1-data.csv",
		"bangladesh_bank_url": "https://www.bb.org.bd/en/index.php/econdata/exchangerate"}
}

// publishedRate is one rate as a source published it.
type publishedRate struct {
	Rate   fxRate
	AsOf   time.Time
	Source string
	Detail map[string]any
}

// fxSource reads the published rates for a day (the latest published on or before it).
type fxSource interface {
	AUDUSD(ctx context.Context, day time.Time) (publishedRate, error)
	USDBDT(ctx context.Context, day time.Time) (publishedRate, error)
}

// simFX is the simulator source: fixed rates dated on the requested day.
type simFX struct{}

func (simFX) AUDUSD(_ context.Context, day time.Time) (publishedRate, error) {
	return publishedRate{Rate: 65_000_000, AsOf: day, Source: srcSim, Detail: map[string]any{"A$1=USD": "0.65"}}, nil
}

func (simFX) USDBDT(_ context.Context, day time.Time) (publishedRate, error) {
	return publishedRate{Rate: 12_200_000_000, AsOf: day, Source: srcSim, Detail: map[string]any{"USD/BDT": "122"}}, nil
}

// httpFX reads the published pages.
type httpFX struct {
	client  *http.Client
	rbaURL  string
	bbURL   string
	maxBody int64
}

func (h httpFX) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "owletly-billing/1 (month-end rates; +https://owletly.com)")
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, apperr.Unavailable("fx_source_unavailable", "the rate source could not be reached: "+err.Error())
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, apperr.Unavailable("fx_source_unavailable", fmt.Sprintf("the rate source answered %d", resp.StatusCode))
	}
	return io.ReadAll(io.LimitReader(resp.Body, h.maxBody))
}

func (h httpFX) AUDUSD(ctx context.Context, day time.Time) (publishedRate, error) {
	body, err := h.get(ctx, h.rbaURL)
	if err != nil {
		return publishedRate{}, err
	}
	return parseRBA(body, day)
}

func (h httpFX) USDBDT(ctx context.Context, day time.Time) (publishedRate, error) {
	body, err := h.get(ctx, h.bbURL)
	if err != nil {
		return publishedRate{}, err
	}
	return parseBangladeshBank(body, day)
}

// parseRBA reads the RBA F11.1 CSV: the "Title" row names the columns (A$1=USD), data rows start with a date
// "02-Jan-2026". It returns the last USD rate dated on or before day.
func parseRBA(body []byte, day time.Time) (publishedRate, error) {
	sc := bufio.NewScanner(strings.NewReader(strings.TrimPrefix(string(body), "\ufeff")))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	col := -1
	var best publishedRate
	limit := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	for sc.Scan() {
		f := strings.Split(strings.TrimSpace(sc.Text()), ",")
		if len(f) < 2 {
			continue
		}
		if f[0] == "Title" {
			for i, t := range f {
				if strings.TrimSpace(t) == "A$1=USD" {
					col = i
				}
			}
			continue
		}
		d, err := time.Parse("02-Jan-2006", strings.TrimSpace(f[0]))
		if err != nil || col < 0 || col >= len(f) || d.After(limit) {
			continue
		}
		r, err := parseFXRate(f[col])
		if err != nil {
			continue
		}
		if best.AsOf.IsZero() || !d.Before(best.AsOf) {
			best = publishedRate{Rate: r, AsOf: d, Source: srcRBA, Detail: map[string]any{"A$1=USD": f[col], "date": f[0]}}
		}
	}
	if col < 0 {
		return publishedRate{}, apperr.Unavailable("fx_source_changed", "the RBA table has no A$1=USD column (format changed?)")
	}
	if best.AsOf.IsZero() {
		return publishedRate{}, apperr.Unavailable("fx_rate_missing", "the RBA table has no A$1=USD rate on or before "+limit.Format(time.DateOnly))
	}
	return best, nil
}

var (
	bbDateRe = regexp.MustCompile(`effective for\s*(\d{2})/(\d{2})/(\d{4})`)
	bbUSDRe  = regexp.MustCompile(`(?s)>\s*USD\s*<.*?>\s*([0-9]+\.[0-9]+)\s*<.*?>\s*([0-9]+\.[0-9]+)\s*<.*?>\s*([0-9]+\.[0-9]+)\s*<`)
)

// parseBangladeshBank reads Bangladesh Bank's FX rate sheet page ("FX Rate Sheet effective for DD/MM/YYYY"; the USD row
// of section A: bid, ask and the weighted average rate, WAR). The WAR is the month's rate. The sheet must be dated on or
// before day (a sheet dated after day is refused: the month's own rate is kept from an earlier fetch).
func parseBangladeshBank(body []byte, day time.Time) (publishedRate, error) {
	s := string(body)
	dm := bbDateRe.FindStringSubmatch(s)
	if dm == nil {
		return publishedRate{}, apperr.Unavailable("fx_source_changed", "the Bangladesh Bank sheet has no effective date (format changed?)")
	}
	d, err := time.Parse("02/01/2006", dm[1]+"/"+dm[2]+"/"+dm[3])
	if err != nil {
		return publishedRate{}, apperr.Unavailable("fx_source_changed", "the Bangladesh Bank sheet date is unreadable")
	}
	um := bbUSDRe.FindStringSubmatch(s)
	if um == nil {
		return publishedRate{}, apperr.Unavailable("fx_source_changed", "the Bangladesh Bank sheet has no USD row (format changed?)")
	}
	r, err := parseFXRate(um[3])
	if err != nil {
		return publishedRate{}, apperr.Unavailable("fx_source_changed", "the Bangladesh Bank USD rate is unreadable")
	}
	limit := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	if d.After(limit) {
		return publishedRate{}, apperr.Unavailable("fx_rate_missing", "the Bangladesh Bank sheet is dated after "+limit.Format(time.DateOnly))
	}
	return publishedRate{Rate: r, AsOf: d, Source: srcBB, Detail: map[string]any{"bid": um[1], "ask": um[2], "war": um[3], "date": d.Format(time.DateOnly)}}, nil
}

// mulRates is a × b at 8 decimals (half away from zero): the cross rate.
func mulRates(a, b fxRate) fxRate {
	n := new(big.Int).Mul(big.NewInt(int64(a)), big.NewInt(int64(b)))
	return fxRate(divHalfAway(n, big.NewInt(fxScale)))
}

// fxSourceFor picks the source (the simulator in simulator integration mode).
func (s *service) fxSourceFor(cfg Settings) fxSource {
	if s.fxSrc != nil {
		return s.fxSrc
	}
	if !s.integrationsLive() || cfg.FX.Source == FXSourceSimulator {
		return simFX{}
	}
	return httpFX{client: &http.Client{Timeout: 20 * time.Second}, rbaURL: cfg.FX.RBAURL, bbURL: cfg.FX.BangladeshBankURL, maxBody: 4 << 20}
}

// FXProposal is one proposed month-end rate.
type FXProposal struct {
	ID           string         `json:"id"`
	Month        string         `json:"month"`
	FromCurrency string         `json:"from_currency"`
	ToCurrency   string         `json:"to_currency"`
	Rate         string         `json:"rate"`
	AsOf         string         `json:"as_of"`
	Source       string         `json:"source"`
	SourceDetail map[string]any `json:"source_detail,omitempty"`
	Status       string         `json:"status"`
	FetchedAt    time.Time      `json:"fetched_at"`
	ReviewedBy   string         `json:"reviewed_by,omitempty"`
	ReviewedAt   *time.Time     `json:"reviewed_at,omitempty"`
	ReviewNote   string         `json:"review_note,omitempty"`
}

const fxpCols = `id::text, month, from_currency, to_currency, rate::text, as_of, source, source_detail, status, fetched_at,
	coalesce(reviewed_by,''), reviewed_at, coalesce(review_note,'')`

func scanFXP(row pgx.Row) (FXProposal, error) {
	var p FXProposal
	var asOf time.Time
	var detail []byte
	if err := row.Scan(&p.ID, &p.Month, &p.FromCurrency, &p.ToCurrency, &p.Rate, &asOf, &p.Source, &detail, &p.Status, &p.FetchedAt,
		&p.ReviewedBy, &p.ReviewedAt, &p.ReviewNote); err != nil {
		return FXProposal{}, err
	}
	p.AsOf = asOf.Format(time.DateOnly)
	if r, err := parseFXRate(p.Rate); err == nil {
		p.Rate = r.String()
	}
	_ = json.Unmarshal(detail, &p.SourceDetail)
	return p, nil
}

// reportLocation is the time zone months are counted in for the AUD report: the international rail's filing zone
// (issuer_intl.timezone, Lumetrix's own calendar; ADR-0028).
func (s Settings) reportLocation() *time.Location { return s.IssuerIntl.location() }

// monthEndedAt is when the month starting at start (its first day, in any zone) has ended everywhere it is reported: in
// every rail's filing time zone (each rail's figures cover its own month, BUG-0548, ADR-0028) and in UTC. Both rails'
// zones are ahead of UTC (Dhaka, Sydney), so that is 00:00 UTC on the next month's first day. Its rates are approved and
// it is closed from then; the ops Month-end panel uses the same instant (apps/ops monthEnded).
func (s Settings) monthEndedAt(start time.Time) time.Time {
	day1 := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, time.UTC)
	return holders(s).envelope(day1, day1.AddDate(0, 1, 0), true).to
}

// monthOfTime is "YYYY-MM" of t in loc.
func monthOfTime(t time.Time, loc *time.Location) string { return t.In(loc).Format("2006-01") }

// monthBounds parses "YYYY-MM" to [start, next start) in loc.
func monthBounds(month string, loc *time.Location) (time.Time, time.Time, error) {
	t, err := time.ParseInLocation("2006-01", strings.TrimSpace(month), loc)
	if err != nil {
		return time.Time{}, time.Time{}, apperr.Invalid("invalid month", apperr.Field("month", "invalid", "YYYY-MM"))
	}
	return t, t.AddDate(0, 1, 0), nil
}

// FetchResult answers billing.fetch_fx_rates (and the job's report).
type FetchResult struct {
	Month     string       `json:"month"`
	Proposals []FXProposal `json:"proposals"`
	Errors    []string     `json:"errors,omitempty"`
	Skipped   string       `json:"skipped,omitempty"`
}

// fetchFX proposes the month's rates from the published sources for the latest published day on or before day (the
// current day for the current month; a past month's last day otherwise). A month that is already approved is left
// alone; a still-proposed rate is replaced by a newer published one.
func (s *service) fetchFX(ctx context.Context, month string) (FetchResult, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return FetchResult{}, err
	}
	loc := cfg.reportLocation()
	now := s.now()
	if month == "" {
		month = monthOfTime(now, loc)
	}
	start, next, err := monthBounds(month, loc)
	if err != nil {
		return FetchResult{}, err
	}
	if start.After(now) {
		return FetchResult{}, apperr.Unprocessable("month_in_future", "rates can only be fetched for the current or a past month")
	}
	day := next.Add(-time.Nanosecond)
	if now.Before(next) {
		day = now
	}
	day = day.In(loc)
	res := FetchResult{Month: month, Proposals: []FXProposal{}}
	src := s.fxSourceFor(cfg)
	aud, err1 := src.AUDUSD(ctx, day)
	bdt, err2 := src.USDBDT(ctx, day)
	for _, e := range []error{err1, err2} {
		if e != nil {
			res.Errors = append(res.Errors, apperr.From(e).Message)
			s.d.Log.Warn("billing: month-end rate source failed", "month", month, "err", e)
		}
	}
	type pair struct {
		from, to string
		r        publishedRate
	}
	var pairs []pair
	if err1 == nil {
		pairs = append(pairs, pair{"AUD", "USD", aud})
	}
	if err2 == nil {
		pairs = append(pairs, pair{"USD", "BDT", bdt})
	}
	if err1 == nil && err2 == nil {
		asOf := aud.AsOf
		if bdt.AsOf.Before(asOf) {
			asOf = bdt.AsOf
		}
		pairs = append(pairs, pair{"AUD", "BDT", publishedRate{Rate: mulRates(aud.Rate, bdt.Rate), AsOf: asOf, Source: srcCross,
			Detail: map[string]any{"A$1=USD": aud.Rate.String(), "USD/BDT": bdt.Rate.String(), "aud_date": aud.AsOf.Format(time.DateOnly),
				"bdt_date": bdt.AsOf.Format(time.DateOnly)}}})
	}
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var approved int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM billing.fx_proposals WHERE month=$1 AND status='approved'`, month).Scan(&approved); err != nil {
			return err
		}
		if approved > 0 {
			res.Skipped = "the month's rates are already approved"
			return nil
		}
		for _, p := range pairs {
			if p.r.AsOf.Before(start.AddDate(0, 0, -7)) { // a stale publication is not this month's rate
				res.Errors = append(res.Errors, fmt.Sprintf("%s/%s: the latest published rate (%s) is too old for %s", p.from, p.to,
					p.r.AsOf.Format(time.DateOnly), month))
				continue
			}
			detail, _ := json.Marshal(p.r.Detail)
			if _, err := tx.Exec(ctx, `DELETE FROM billing.fx_proposals WHERE month=$1 AND from_currency=$2 AND to_currency=$3
				AND status='proposed' AND as_of <= $4`, month, p.from, p.to, p.r.AsOf); err != nil {
				return err
			}
			fp, err := scanFXP(tx.QueryRow(ctx, `INSERT INTO billing.fx_proposals (id, month, from_currency, to_currency, rate, as_of, source,
				source_detail, status, fetched_at) VALUES ($1,$2,$3,$4,$5::numeric,$6,$7,$8,'proposed',$9)
				ON CONFLICT (month, from_currency, to_currency) WHERE status = 'proposed' DO NOTHING
				RETURNING `+fxpCols, ids.New(), month, p.from, p.to, p.r.Rate.String(), p.r.AsOf, p.r.Source, detail, now))
			if errors.Is(err, pgx.ErrNoRows) {
				continue // a newer proposal is already there
			}
			if err != nil {
				return err
			}
			res.Proposals = append(res.Proposals, fp)
		}
		return nil
	})
	return res, err
}

func (s *service) runFXFetchJob(ctx context.Context, _ jobs.Job) error {
	cfg, err := s.settings(ctx)
	if err != nil {
		return err
	}
	if !cfg.FX.AutoFetch {
		return nil
	}
	res, err := s.fetchFX(ctx, "")
	if err != nil {
		return err
	}
	// in the first days of a month, also settle the previous month's proposal if a later publication exists
	loc := cfg.reportLocation()
	if now := s.now().In(loc); now.Day() <= 3 {
		if _, err := s.fetchFX(ctx, now.AddDate(0, 0, -now.Day()).Format("2006-01")); err != nil {
			s.d.Log.Warn("billing: previous month's rates", "err", err)
		}
	}
	if len(res.Errors) > 0 {
		s.d.Log.Warn("billing: month-end rates incomplete", "month", res.Month, "errors", res.Errors)
	}
	return nil
}

// listFXProposals is action billing.list_fx_proposals.
func (s *service) listFXProposals(ctx context.Context, month string) ([]FXProposal, error) {
	out := []FXProposal{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+fxpCols+` FROM billing.fx_proposals WHERE $1 = '' OR month = $1
			ORDER BY month DESC, fetched_at DESC, from_currency, to_currency LIMIT 200`, strings.TrimSpace(month))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanFXP(rows)
			if err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, err
}

// FXReview is action billing.review_fx_rates.
type FXReview struct {
	Month    string `json:"month"`
	Decision string `json:"decision"` // approve | reject
	Note     string `json:"note"`
}

// reviewFX approves (into billing.fx_rates, dated as published) or rejects the month's proposed rates. Approval waits for
// the month to end everywhere (a month-end rate does not exist before; monthEndedAt, the same instant as closing) and
// for a closed month never changes.
func (s *service) reviewFX(ctx context.Context, in FXReview) ([]FXProposal, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	loc := cfg.reportLocation()
	start, _, err := monthBounds(in.Month, loc)
	if err != nil {
		return nil, err
	}
	if in.Decision != "approve" && in.Decision != "reject" {
		return nil, apperr.Invalid("invalid decision", apperr.Field("decision", "invalid", "approve | reject"))
	}
	if in.Decision == "approve" && s.now().Before(cfg.monthEndedAt(start)) {
		return nil, apperr.Unprocessable("month_not_ended", "month-end rates can be approved once "+in.Month+" has ended")
	}
	by := audit.ActorFrom(ctx).String()
	month := strings.TrimSpace(in.Month)
	out := []FXProposal{}
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var closed bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM billing.revenue_months WHERE month=$1)`, month).Scan(&closed); err != nil {
			return err
		}
		if closed {
			return apperr.Conflict("month_closed", month+" is closed; its rates do not change")
		}
		rows, err := tx.Query(ctx, `SELECT `+fxpCols+` FROM billing.fx_proposals WHERE month=$1 AND status='proposed' FOR UPDATE`, month)
		if err != nil {
			return err
		}
		var props []FXProposal
		for rows.Next() {
			p, err := scanFXP(rows)
			if err != nil {
				rows.Close()
				return err
			}
			props = append(props, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(props) == 0 {
			return apperr.Unprocessable("nothing_to_review", "no proposed rates for "+month+" (run billing.fetch_fx_rates)")
		}
		now := s.now()
		status := FXApproved
		if in.Decision == "reject" {
			status = FXRejected
		}
		for _, p := range props {
			if status == FXApproved {
				if _, err := tx.Exec(ctx, `INSERT INTO billing.fx_rates (id, from_currency, to_currency, rate, as_of, source, note,
					created_by, created_at, updated_at) VALUES ($1,$2,$3,$4::numeric,$5::date,$6,$7,$8,$9,$9)
					ON CONFLICT (from_currency, to_currency, as_of) DO UPDATE SET rate = EXCLUDED.rate, source = EXCLUDED.source,
					note = EXCLUDED.note, updated_at = EXCLUDED.updated_at`,
					ids.New(), p.FromCurrency, p.ToCurrency, p.Rate, p.AsOf, p.Source, "month-end "+month+", approved by "+by, by, now); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE billing.fx_proposals SET status=$2, reviewed_by=$3, reviewed_at=$4, review_note=$5 WHERE id=$1::uuid`,
				p.ID, status, by, now, nullStr(truncate(strings.TrimSpace(in.Note), 500))); err != nil {
				return err
			}
			p.Status, p.ReviewedBy, p.ReviewedAt, p.ReviewNote = status, by, &now, in.Note
			out = append(out, p)
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "billing.fx_rates." + status, Resource: "billing.fx_proposal", ResourceID: month,
			After: map[string]any{"month": month, "rates": out, "note": in.Note}})
	})
	return out, err
}

// RevenueMonth is a closed month.
type RevenueMonth struct {
	Month             string                           `json:"month"`
	ReportingCurrency string                           `json:"reporting_currency"`
	ClosedAt          time.Time                        `json:"closed_at"`
	ClosedBy          string                           `json:"closed_by"`
	Note              string                           `json:"note,omitempty"`
	Rates             []contracts.FXRateUsed           `json:"rates"`
	Totals            contracts.ReportingTotal         `json:"totals"`
	Reconciliation    *contracts.RevenueReconciliation `json:"reconciliation,omitempty"`
}

// CloseMonthInput is action billing.close_month.
type CloseMonthInput struct {
	Month string `json:"month"`
	Note  string `json:"note"`
}

// closeMonth freezes a month's revenue in the reporting currency: refused while the month runs, while any of its rates
// waits for review, or while a currency has no approved rate (the total would be incomplete). Each rail's figures
// cover its own month, in its filing time zone (the zone its month rows are counted in, BUG-0548), so the month closes
// once it has ended on every rail (monthEndedAt).
func (s *service) closeMonth(ctx context.Context, in CloseMonthInput) (RevenueMonth, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return RevenueMonth{}, err
	}
	loc := cfg.reportLocation()
	start, next, err := monthBounds(in.Month, loc)
	if err != nil {
		return RevenueMonth{}, err
	}
	month := start.Format("2006-01")
	q := contracts.RevenueQuery{FromDate: start.Format(time.DateOnly), ToDate: next.Format(time.DateOnly)}
	if s.now().Before(cfg.monthEndedAt(start)) { // ended in every rail's zone and in UTC
		return RevenueMonth{}, apperr.Unprocessable("month_not_ended", month+" has not ended")
	}
	var pending int
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM billing.fx_proposals WHERE month=$1 AND status='proposed'`, month).Scan(&pending)
	}); err != nil {
		return RevenueMonth{}, err
	}
	if pending > 0 {
		return RevenueMonth{}, apperr.Unprocessable("rates_not_reviewed", fmt.Sprintf("%d proposed rate(s) for %s wait for review (billing.review_fx_rates)", pending, month))
	}
	rep, err := s.revenue(ctx, q)
	if err != nil {
		return RevenueMonth{}, err
	}
	if !rep.Total.Complete {
		return RevenueMonth{}, apperr.Unprocessable("rates_missing", "no approved rate for "+strings.Join(rep.Total.Missing, ", ")+
			" into "+rep.Total.Currency+": fetch and approve the month's rates first").WithMeta("missing", rep.Total.Missing)
	}
	// every rate used must be the month's own: dated within the month (an approved month-end rate, or one an operator
	// entered for a day of the month), or the rate a person approved FOR this month (a publication a few days before it,
	// fetchFX's grace). The report falls back to the newest older rate, so a month whose fetch failed, or whose
	// proposals were rejected, would otherwise close at last month's rates with nobody approving a rate for it (P2-08,
	// D-1095)
	approvedFor := map[string]bool{}
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT from_currency, to_currency, as_of::text FROM billing.fx_proposals WHERE month=$1 AND status=$2`,
			month, FXApproved)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f, t, d string
			if err := rows.Scan(&f, &t, &d); err != nil {
				return err
			}
			approvedFor[f+"/"+t+"@"+d] = true
		}
		return rows.Err()
	}); err != nil {
		return RevenueMonth{}, err
	}
	first := start.Format("2006-01-02")
	var stale []string
	for _, r := range rep.Total.Rates {
		pair := r.From + "/" + r.To
		if r.Inverted {
			pair = r.To + "/" + r.From
		}
		if r.AsOf < first && !approvedFor[pair+"@"+r.AsOf] {
			stale = append(stale, r.From+"→"+r.To+" ("+r.AsOf+")")
		}
	}
	if len(stale) > 0 {
		return RevenueMonth{}, apperr.Unprocessable("rates_stale", "the rates for "+strings.Join(stale, ", ")+" are older than "+month+
			": fetch and approve the month's rates (billing.fetch_fx_rates, billing.review_fx_rates) or enter them (billing.set_fx_rate)").
			WithMeta("stale", stale)
	}
	if !rep.Reconciliation.Balanced {
		return RevenueMonth{}, apperr.Unprocessable("revenue_unbalanced", "the revenue report does not reconcile; report the defect before closing")
	}
	by := audit.ActorFrom(ctx).String()
	out := RevenueMonth{Month: month, ReportingCurrency: rep.Total.Currency, ClosedAt: s.now(), ClosedBy: by, Note: strings.TrimSpace(in.Note),
		Rates: rep.Total.Rates, Totals: rep.Total, Reconciliation: &rep.Reconciliation}
	rates, _ := json.Marshal(out.Rates)
	totals, _ := json.Marshal(out.Totals)
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO billing.revenue_months (month, reporting_currency, closed_at, closed_by, note, rates, totals)
			VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (month) DO NOTHING`, month, out.ReportingCurrency, out.ClosedAt, by,
			nullStr(truncate(out.Note, 500)), rates, totals)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.Conflict("month_closed", month+" is already closed")
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "billing.revenue_month.closed", Resource: "billing.revenue_month", ResourceID: month,
			After: map[string]any{"reporting_currency": out.ReportingCurrency, "total": out.Totals, "note": out.Note}})
	})
	return out, err
}

// listRevenueMonths is action billing.list_revenue_months.
func (s *service) listRevenueMonths(ctx context.Context) ([]RevenueMonth, error) {
	out := []RevenueMonth{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT month, reporting_currency, closed_at, closed_by, coalesce(note,''), rates, totals
			FROM billing.revenue_months ORDER BY month DESC LIMIT 60`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m RevenueMonth
			var rates, totals []byte
			if err := rows.Scan(&m.Month, &m.ReportingCurrency, &m.ClosedAt, &m.ClosedBy, &m.Note, &rates, &totals); err != nil {
				return err
			}
			_ = json.Unmarshal(rates, &m.Rates)
			_ = json.Unmarshal(totals, &m.Totals)
			out = append(out, m)
		}
		return rows.Err()
	})
	return out, err
}
