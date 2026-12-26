package books

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// --- periods --------------------------------------------------------------------------------------------------

// LockResult reports a period lock.
type LockResult struct {
	CompanyID     uuid.UUID      `json:"company_id"`
	ThroughDate   Date           `json:"through_date"`
	LockedPeriods []FiscalPeriod `json:"locked_periods"`
}

// LockPeriod hard-locks the books through a date: every period ending on or before it is locked and the
// company lock date moves forward (never backward — use ReopenPeriod).
func (s *service) LockPeriod(ctx context.Context, tid uuid.UUID, companyID uuid.UUID, through Date) (LockResult, error) {
	var res LockResult
	if through.IsZero() {
		return res, apperr.Invalid("invalid lock", apperr.Field("through_date", "required", "through_date is required"))
	}
	if through.After(s.today()) {
		return res, apperr.Unprocessable("lock_in_future", "cannot lock a date in the future")
	}
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, companyID)
		if err != nil {
			return err
		}
		res.CompanyID, res.ThroughDate = c.ID, through
		if !c.LockDate.IsZero() && !through.After(c.LockDate) {
			return apperr.Conflict("already_locked", fmt.Sprintf("books are already locked through %s", c.LockDate))
		}
		for fy := FiscalYear(through, c.FiscalYearStartMonth) - 1; fy <= FiscalYear(through, c.FiscalYearStartMonth); fy++ {
			if err := ensurePeriods(ctx, tx, tid, c, fy, s.now()); err != nil {
				return err
			}
		}
		who := actorName(ctx)
		rows, err := tx.Query(ctx, `UPDATE books.fiscal_periods SET locked_at=$2, locked_by=$3, updated_at=$2
			WHERE company_id=$1 AND locked_at IS NULL AND ends_on <= $4
			RETURNING id, fiscal_year, name, starts_on, ends_on, locked_at, locked_by`, c.ID, s.now(), who, through)
		if err != nil {
			return err
		}
		res.LockedPeriods, err = collect(rows, func(r pgx.Row) (FiscalPeriod, error) {
			var p FiscalPeriod
			err := r.Scan(&p.ID, &p.FiscalYear, &p.Name, &p.StartsOn, &p.EndsOn, &p.LockedAt, &p.LockedBy)
			p.Locked = true
			return p, err
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE books.companies SET lock_date=$2, updated_at=$3 WHERE id=$1`, c.ID, through, s.now()); err != nil {
			return err
		}
		for _, p := range res.LockedPeriods {
			if err := s.publish(ctx, tx, tid, EventPeriodClosed, p.ID.String(), map[string]any{"company_id": c.ID, "period_id": p.ID,
				"name": p.Name, "starts_on": p.StartsOn.String(), "ends_on": p.EndsOn.String(), "by": who}); err != nil {
				return err
			}
		}
		if len(res.LockedPeriods) == 0 { // lock date inside a period: still announce the lock
			if err := s.publish(ctx, tx, tid, EventPeriodClosed, c.ID.String(), map[string]any{"company_id": c.ID, "period_id": nil,
				"name": "lock_date", "starts_on": nil, "ends_on": through.String(), "by": who}); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, "books.period.locked", "books.company", c.ID.String(),
			map[string]any{"lock_date": c.LockDate}, map[string]any{"lock_date": through, "periods": len(res.LockedPeriods)})
	})
	if err == nil {
		s.bumpReportEpoch(ctx, tid)
	}
	return res, err
}

// ReopenPeriod unlocks every period from a date on and moves the company lock date back before it.
func (s *service) ReopenPeriod(ctx context.Context, tid, companyID uuid.UUID, from Date, reason string) (LockResult, error) {
	var res LockResult
	if from.IsZero() || strings.TrimSpace(reason) == "" {
		return res, apperr.Invalid("invalid reopen", apperr.Field("from_date", "required", "from_date and reason are required"))
	}
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, companyID)
		if err != nil {
			return err
		}
		who := actorName(ctx)
		rows, err := tx.Query(ctx, `UPDATE books.fiscal_periods SET locked_at=NULL, locked_by='', updated_at=$2
			WHERE company_id=$1 AND locked_at IS NOT NULL AND ends_on >= $3
			RETURNING id, fiscal_year, name, starts_on, ends_on, locked_at, locked_by`, c.ID, s.now(), from)
		if err != nil {
			return err
		}
		res.LockedPeriods, err = collect(rows, func(r pgx.Row) (FiscalPeriod, error) {
			var p FiscalPeriod
			return p, r.Scan(&p.ID, &p.FiscalYear, &p.Name, &p.StartsOn, &p.EndsOn, &p.LockedAt, &p.LockedBy)
		})
		if err != nil {
			return err
		}
		newLock := from.AddDays(-1)
		res.CompanyID, res.ThroughDate = c.ID, newLock
		if !c.LockDate.IsZero() && !c.LockDate.Before(from) {
			if _, err := tx.Exec(ctx, `UPDATE books.companies SET lock_date=$2, updated_at=$3 WHERE id=$1`, c.ID, newLock, s.now()); err != nil {
				return err
			}
		}
		for _, p := range res.LockedPeriods {
			if err := s.publish(ctx, tx, tid, EventPeriodReopened, p.ID.String(), map[string]any{"company_id": c.ID, "period_id": p.ID,
				"name": p.Name, "starts_on": p.StartsOn.String(), "ends_on": p.EndsOn.String(), "by": who, "reason": reason}); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, "books.period.reopened", "books.company", c.ID.String(),
			map[string]any{"lock_date": c.LockDate}, map[string]any{"from": from, "reason": reason, "periods": len(res.LockedPeriods)})
	})
	return res, err
}

// Periods lists fiscal periods (ensuring the current fiscal year exists).
func (s *service) Periods(ctx context.Context, tid uuid.UUID, fy *int) ([]FiscalPeriod, error) {
	var out []FiscalPeriod
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		cur := FiscalYear(s.today(), c.FiscalYearStartMonth)
		if fy != nil {
			cur = *fy
		}
		if err := ensurePeriods(ctx, tx, tid, c, cur, s.now()); err != nil {
			return err
		}
		out, err = listPeriods(ctx, tx, c.ID, fy)
		return err
	})
	return out, err
}

// --- fx rates ---------------------------------------------------------------------------------------------------

// FXRateInput stores a rate.
type FXRateInput struct {
	Date         Date   `json:"date"`
	FromCurrency string `json:"from_currency" ts:"!"`
	ToCurrency   string `json:"to_currency" ts:"!"`
	Rate         Rate   `json:"rate" ts:"! RateString | number"`
	Source       string `json:"source"`
}

// SetFXRate upserts a rate for a date and publishes books.fx_rate.updated.
func (s *service) SetFXRate(ctx context.Context, tid uuid.UUID, in FXRateInput) (FXRate, error) {
	in.FromCurrency = strings.ToUpper(strings.TrimSpace(in.FromCurrency))
	in.ToCurrency = strings.ToUpper(strings.TrimSpace(in.ToCurrency))
	var fes []apperr.FieldError
	if len(in.FromCurrency) != 3 || len(in.ToCurrency) != 3 || in.FromCurrency == in.ToCurrency {
		fes = append(fes, apperr.Field("from_currency", "invalid", "two different ISO 4217 codes are required"))
	}
	if in.Rate <= 0 {
		fes = append(fes, apperr.Field("rate", "invalid", "rate must be positive"))
	}
	if in.Date.IsZero() {
		in.Date = s.today()
	}
	if len(fes) > 0 {
		return FXRate{}, apperr.Invalid("invalid rate", fes...)
	}
	out := FXRate{ID: ids.New(), Date: in.Date, FromCurrency: in.FromCurrency, ToCurrency: in.ToCurrency, Rate: in.Rate,
		Source: orDefault(in.Source, "manual"), CreatedAt: s.now()}
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO books.fx_rates (id, tenant_id, rate_date, from_currency, to_currency, rate, source, created_by, created_at)
			VALUES ($1,$2,$3,$4,$5,$6::text::numeric,$7,$8,$9)
			ON CONFLICT (tenant_id, from_currency, to_currency, rate_date) DO UPDATE SET rate = EXCLUDED.rate, source = EXCLUDED.source,
			  created_by = EXCLUDED.created_by, created_at = EXCLUDED.created_at
			RETURNING id`, out.ID, tid, out.Date, out.FromCurrency, out.ToCurrency, out.Rate.String(), out.Source, actorName(ctx), out.CreatedAt).
			Scan(&out.ID); err != nil {
			return err
		}
		return s.publish(ctx, tx, tid, EventFXRateUpdated, out.ID.String(), map[string]any{"base": out.FromCurrency, "quote": out.ToCurrency,
			"rate": out.Rate.String(), "as_of": out.Date.String()})
	})
	return out, err
}
