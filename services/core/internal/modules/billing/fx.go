package billing

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// The platform FX table converts the revenue report into one reporting currency (a management view). Rates are
// dated and entered by operators (action billing.set_fx_rate, audited with before / after); the report uses, per
// currency, the latest rate on or before its end date and lists every rate it used with its date and source.
// A currency with no rate is left out of the converted total and named: currencies are never mixed silently.

// fxRate is an exchange rate with 8 decimal places (numeric(18,8)): 1 unit of From = rate units of To.
type fxRate int64

// fxScale is the fixed-point scale of fxRate.
const fxScale = 100_000_000

// parseFXRate parses "117.25" (> 0, at most 8 decimals).
func parseFXRate(s string) (fxRate, error) {
	s = strings.TrimSpace(s)
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" {
		whole = "0"
	}
	if strings.HasPrefix(whole, "-") || strings.HasPrefix(whole, "+") {
		return 0, fmt.Errorf("invalid rate %q", s)
	}
	if len(frac) > 8 {
		if strings.TrimRight(frac[8:], "0") != "" {
			return 0, fmt.Errorf("rate %q has more than 8 decimals", s)
		}
		frac = frac[:8]
	}
	frac += strings.Repeat("0", 8-len(frac))
	n, ok := new(big.Int).SetString(whole+frac, 10)
	if !ok || n.Sign() <= 0 || !n.IsInt64() {
		return 0, fmt.Errorf("invalid rate %q", s)
	}
	return fxRate(n.Int64()), nil
}

// String renders the rate with trailing zeros trimmed ("117.25").
func (r fxRate) String() string {
	w, f := int64(r)/fxScale, int64(r)%fxScale
	if f == 0 {
		return fmt.Sprint(w)
	}
	return strings.TrimRight(fmt.Sprintf("%d.%08d", w, f), "0")
}

// invert returns 1 / r at 8 decimals (half away from zero).
func (r fxRate) invert() fxRate {
	if r <= 0 {
		return 0
	}
	return fxRate(divHalfAway(new(big.Int).Mul(big.NewInt(fxScale), big.NewInt(fxScale)), big.NewInt(int64(r))))
}

// convert converts amountMinor in from into to's minor units at rate (1 from = rate to), rounding half away
// from zero, honouring both currencies' minor-unit exponents (BDT 2, USD 2, JPY 0).
func (r fxRate) convert(amountMinor int64, from, to string) int64 {
	if amountMinor == 0 || r <= 0 {
		return 0
	}
	num := new(big.Int).Mul(big.NewInt(amountMinor), big.NewInt(int64(r)))
	den := big.NewInt(fxScale)
	shift := money.Exponent(to) - money.Exponent(from)
	pow := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(abs(shift))), nil)
	if shift > 0 {
		num.Mul(num, pow)
	} else if shift < 0 {
		den.Mul(den, pow)
	}
	return divHalfAway(num, den)
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// divHalfAway divides rounding half away from zero (int64 result; callers stay far below the bound).
func divHalfAway(num, den *big.Int) int64 {
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	twice := new(big.Int).Mul(new(big.Int).Abs(r), big.NewInt(2))
	if twice.Cmp(new(big.Int).Abs(den)) >= 0 {
		if (num.Sign() < 0) != (den.Sign() < 0) {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	return q.Int64()
}

// FXRate is one row of the platform FX table.
type FXRate struct {
	FromCurrency string    `json:"from_currency"`
	ToCurrency   string    `json:"to_currency"`
	Rate         string    `json:"rate"`
	AsOf         string    `json:"as_of"` // YYYY-MM-DD
	Source       string    `json:"source"`
	Note         string    `json:"note,omitempty"`
	CreatedBy    string    `json:"created_by,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	rate         fxRate
	asOf         time.Time
}

// FXRateInput is action billing.set_fx_rate.
type FXRateInput struct {
	FromCurrency string `json:"from_currency"`
	ToCurrency   string `json:"to_currency"`
	Rate         string `json:"rate"`
	AsOf         string `json:"as_of"`
	Source       string `json:"source"`
	Note         string `json:"note"`
}

func (in FXRateInput) normalise() (FXRateInput, fxRate, time.Time, error) {
	var fes []apperr.FieldError
	in.FromCurrency = strings.ToUpper(strings.TrimSpace(in.FromCurrency))
	in.ToCurrency = strings.ToUpper(strings.TrimSpace(in.ToCurrency))
	in.Source, in.Note = strings.TrimSpace(in.Source), strings.TrimSpace(in.Note)
	if !currencyRe.MatchString(in.FromCurrency) {
		fes = append(fes, apperr.Field("from_currency", "invalid", "ISO 4217 code"))
	}
	if !currencyRe.MatchString(in.ToCurrency) {
		fes = append(fes, apperr.Field("to_currency", "invalid", "ISO 4217 code"))
	}
	if in.FromCurrency == in.ToCurrency {
		fes = append(fes, apperr.Field("to_currency", "invalid", "the two currencies must differ"))
	}
	r, err := parseFXRate(in.Rate)
	if err != nil {
		fes = append(fes, apperr.Field("rate", "invalid", "a positive decimal with at most 8 decimals, e.g. 0.00817"))
	}
	d, derr := time.Parse(time.DateOnly, strings.TrimSpace(in.AsOf))
	if derr != nil {
		fes = append(fes, apperr.Field("as_of", "invalid", "a date YYYY-MM-DD"))
	}
	if len(in.Source) < 2 {
		fes = append(fes, apperr.Field("source", "required", "where the rate comes from (e.g. Bangladesh Bank reference rate, the bank's statement)"))
	}
	if len(fes) > 0 {
		return in, 0, time.Time{}, apperr.Invalid("invalid FX rate", fes...)
	}
	in.Rate, in.AsOf = r.String(), d.Format(time.DateOnly)
	return in, r, d, nil
}

const fxCols = `from_currency, to_currency, rate::text, as_of, source, coalesce(note, ''), created_by, created_at, updated_at`

func scanFX(row pgx.Row) (FXRate, error) {
	var f FXRate
	err := row.Scan(&f.FromCurrency, &f.ToCurrency, &f.Rate, &f.asOf, &f.Source, &f.Note, &f.CreatedBy, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		return FXRate{}, err
	}
	f.AsOf = f.asOf.Format(time.DateOnly)
	if f.rate, err = parseFXRate(f.Rate); err != nil {
		return FXRate{}, err
	}
	f.Rate = f.rate.String()
	return f, nil
}

// setFXRate records (or corrects) the rate of a pair on a date, with an audit record holding before / after.
func (s *service) setFXRate(ctx context.Context, in FXRateInput) (FXRate, error) {
	in, _, d, err := in.normalise()
	if err != nil {
		return FXRate{}, err
	}
	by := audit.ActorFrom(ctx).String()
	var out FXRate
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var before *FXRate
		prev, err := scanFX(tx.QueryRow(ctx, `SELECT `+fxCols+` FROM billing.fx_rates WHERE from_currency=$1 AND to_currency=$2 AND as_of=$3 FOR UPDATE`,
			in.FromCurrency, in.ToCurrency, d))
		switch {
		case err == nil:
			before = &prev
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		now := s.now()
		out, err = scanFX(tx.QueryRow(ctx, `INSERT INTO billing.fx_rates (id, from_currency, to_currency, rate, as_of, source, note,
			created_by, created_at, updated_at) VALUES ($1,$2,$3,$4::numeric,$5,$6,$7,$8,$9,$9)
			ON CONFLICT (from_currency, to_currency, as_of) DO UPDATE SET rate = EXCLUDED.rate, source = EXCLUDED.source,
			note = EXCLUDED.note, updated_at = EXCLUDED.updated_at
			RETURNING `+fxCols, ids.New(), in.FromCurrency, in.ToCurrency, in.Rate, d, in.Source, nullStr(in.Note), by, now))
		if err != nil {
			return err
		}
		var b any
		if before != nil {
			b = before
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "billing.fx_rate.set", Resource: "billing.fx_rate",
			ResourceID: in.FromCurrency + "/" + in.ToCurrency + "@" + in.AsOf, Before: b, After: out})
	})
	return out, err
}

// listFXRates lists the table, newest date first (currency "" = every pair).
func (s *service) listFXRates(ctx context.Context, currency string, limit int) ([]FXRate, error) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	out := []FXRate{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+fxCols+` FROM billing.fx_rates WHERE $1 = '' OR from_currency = $1 OR to_currency = $1
			ORDER BY as_of DESC, from_currency, to_currency LIMIT $2`, currency, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			f, err := scanFX(rows)
			if err != nil {
				return err
			}
			out = append(out, f)
		}
		return rows.Err()
	})
	return out, err
}

// fxTable is the set of rates a report may use (every row dated on or before the report's end date).
type fxTable []FXRate

// loadFXTable reads the rates dated on or before asOf (YYYY-MM-DD).
func (s *service) loadFXTable(ctx context.Context, tx pgx.Tx, asOf string) (fxTable, error) {
	rows, err := tx.Query(ctx, `SELECT `+fxCols+` FROM billing.fx_rates WHERE as_of <= $1::date ORDER BY as_of DESC, updated_at DESC`, asOf)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := fxTable{}
	for rows.Next() {
		f, err := scanFX(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// lookup returns the rate converting from → to: the latest direct rate, else the latest reverse rate inverted
// (when both exist, the more recent date wins; on the same date the direct one). ok=false when neither exists.
func (t fxTable) lookup(from, to string) (fxRate, contracts.FXRateUsed, bool) {
	var direct, reverse *FXRate
	for i := range t { // newest first
		f := &t[i]
		if direct == nil && f.FromCurrency == from && f.ToCurrency == to {
			direct = f
		}
		if reverse == nil && f.FromCurrency == to && f.ToCurrency == from {
			reverse = f
		}
	}
	switch {
	case direct != nil && (reverse == nil || !reverse.asOf.After(direct.asOf)):
		return direct.rate, contracts.FXRateUsed{From: from, To: to, Rate: direct.rate.String(), AsOf: direct.AsOf, Source: direct.Source}, true
	case reverse != nil:
		inv := reverse.rate.invert()
		return inv, contracts.FXRateUsed{From: from, To: to, Rate: inv.String(), AsOf: reverse.AsOf, Source: reverse.Source, Inverted: true}, inv > 0
	}
	return 0, contracts.FXRateUsed{}, false
}
