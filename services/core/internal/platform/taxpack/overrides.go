package taxpack

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// SettingKey is the books global setting that holds operator overrides (ops console → books → global settings).
// Only the global (platform-wide) layer is read: a tenant-layer value is ignored, because merchants never own
// statutory rates.
const SettingKey = "tax_rate_overrides"

// RateOverride is an operator's edit of one rate code: books global setting tax_rate_overrides.<country>.<code>.
// A changed rate must cite its source (source_url or source_ref). Before effective_from the built-in rate applies.
// A write that sets rate_bps of a taxable code must date it (effective_from; today for an immediate correction): the
// dated switch (books.tax_rate_switch) is what moves the codes stored in merchants' books, and it only sees dated
// changes (BUG-0555). Reading stays lenient: an undated override stored before that still applies at once, and it
// blocks no other settings write (the date rule is the settings check RateDated, run on the codes a write sets or
// changes; BUG-1022).
type RateOverride struct {
	RateBps           *int   `json:"rate_bps,omitempty"`
	EffectiveFrom     string `json:"effective_from,omitempty"` // YYYY-MM-DD
	SourceURL         string `json:"source_url,omitempty"`
	SourceRef         string `json:"source_ref,omitempty"`
	VerifiedAt        string `json:"verified_at,omitempty"` // YYYY-MM-DD
	Confidence        string `json:"confidence,omitempty"`
	VerifiedByAdviser *bool  `json:"verified_by_adviser,omitempty"`
	Note              string `json:"note,omitempty"`
}

// Overrides are operator rate overrides: country → rate code → override. The country lock applies: a code can only
// be edited under the country whose regime owns it.
type Overrides map[string]map[string]RateOverride

var (
	dateRe = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$`)
	urlRe  = regexp.MustCompile(`^https?://\S+$`)
)

// ParseOverrides decodes the setting value (map[string]any from settings, or nil).
func ParseOverrides(v any) (Overrides, error) {
	if v == nil {
		return Overrides{}, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var o Overrides
	if err := json.Unmarshal(b, &o); err != nil {
		return nil, apperr.Invalid("invalid tax overrides", apperr.Field(SettingKey, "invalid", err.Error()))
	}
	if o == nil {
		o = Overrides{}
	}
	return o, nil
}

// Validate enforces the country lock and each code's treatment on operator overrides (400 validation_failed;
// field codes tax_country_locked, tax_regime_unconfigured, out_of_range, source_required, invalid).
func (o Overrides) Validate() error {
	var fes []apperr.FieldError
	for _, cc := range slices.Sorted(maps.Keys(o)) {
		f := SettingKey + "." + cc
		reg, ok := builtin.regimes[cc]
		if !ok {
			fes = append(fes, apperr.Field(f, "tax_regime_unconfigured",
				fmt.Sprintf("%s has no configured tax regime; rates can only be edited for BD or AU (adding a regime is a code change)", cc)))
			continue
		}
		for _, code := range slices.Sorted(maps.Keys(o[cc])) {
			ov := o[cc][code]
			ff := f + "." + code
			rate, ok := reg.Rate(code)
			if !ok || rate.Code != code {
				msg := fmt.Sprintf("%s is not a rate code of %s", code, reg.Code)
				if owner, ok := CountryOfCode(code); ok && owner != cc {
					msg = fmt.Sprintf("%s belongs to %s: a rate can only be edited for its own country", code, owner)
				}
				fes = append(fes, apperr.Field(ff, "tax_country_locked", msg))
				continue
			}
			if ov.RateBps != nil {
				bps := *ov.RateBps
				switch {
				case bps < 0 || bps > 10000:
					fes = append(fes, apperr.Field(ff+".rate_bps", "out_of_range", "0–10000 basis points"))
				case zeroTreatments[rate.Treatment] && bps != 0:
					fes = append(fes, apperr.Field(ff+".rate_bps", "out_of_range", fmt.Sprintf("%s is %s and stays 0", code, rate.Treatment)))
				case !zeroTreatments[rate.Treatment] && bps == 0:
					fes = append(fes, apperr.Field(ff+".rate_bps", "out_of_range", fmt.Sprintf("%s is %s and needs a rate above 0", code, rate.Treatment)))
				}
				if strings.TrimSpace(ov.SourceURL) == "" && strings.TrimSpace(ov.SourceRef) == "" {
					fes = append(fes, apperr.Field(ff+".source_url", "source_required", "a changed rate must cite its source (source_url or source_ref)"))
				}
			}
			if ov.EffectiveFrom != "" && !dateRe.MatchString(ov.EffectiveFrom) {
				fes = append(fes, apperr.Field(ff+".effective_from", "invalid", "YYYY-MM-DD"))
			}
			if ov.VerifiedAt != "" && !dateRe.MatchString(ov.VerifiedAt) {
				fes = append(fes, apperr.Field(ff+".verified_at", "invalid", "YYYY-MM-DD"))
			}
			if ov.SourceURL != "" && !urlRe.MatchString(ov.SourceURL) {
				fes = append(fes, apperr.Field(ff+".source_url", "invalid", "http(s) URL"))
			}
			if ov.Confidence != "" && ov.Confidence != ConfidenceHigh && ov.Confidence != ConfidenceMedium && ov.Confidence != ConfidenceLow {
				fes = append(fes, apperr.Field(ff+".confidence", "invalid", "high, medium or low"))
			}
		}
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid tax rate overrides", fes...)
	}
	return nil
}

func (o Overrides) clone() Overrides {
	out := Overrides{}
	for cc, m := range o {
		out[cc] = maps.Clone(m)
	}
	return out
}

// applyOverrides applies validated overrides of one country to its regime.
func applyOverrides(r Regime, ov map[string]RateOverride) Regime {
	if len(ov) == 0 {
		return r
	}
	for i := range r.Rates {
		x := &r.Rates[i]
		o, ok := ov[x.Code]
		if !ok {
			continue
		}
		x.Overridden = true
		if o.RateBps != nil && *o.RateBps != x.RateBps {
			if o.EffectiveFrom != "" {
				prev := x.RateBps
				x.PreviousRateBps = &prev
			}
			x.RateBps = *o.RateBps
			x.EffectiveFrom = o.EffectiveFrom
			// a changed rate is a new, unreviewed claim until the operator says otherwise
			x.VerifiedByAdviser = false
		}
		if o.SourceURL != "" {
			x.SourceURL = o.SourceURL
		}
		if o.SourceRef != "" {
			x.SourceRef = o.SourceRef
		}
		if o.VerifiedAt != "" {
			x.VerifiedAt = o.VerifiedAt
		}
		if o.Confidence != "" {
			x.Confidence = o.Confidence
		}
		if o.VerifiedByAdviser != nil {
			x.VerifiedByAdviser = *o.VerifiedByAdviser
		}
		if o.Note != "" {
			x.Note = o.Note
		}
	}
	return r
}

// CheckRateDated names the settings check (platform/settings "x-check") on each taxable code of tax_rate_overrides:
// RateDated. books registers it (taxpack stays free of the settings store).
const CheckRateDated = "taxpack.rate_dated"

// RateDated is the settings check of one taxable code's override (settings.Check): a rate change must carry the date it
// applies from (BUG-0555). It is a check rather than JSON Schema because settings validate the whole merged document on
// every write, and a check runs only on a code the write sets or changes: an undated override stored before the rule
// is refused when that code is written again, never on an unrelated books settings write (BUG-1022).
func RateDated(value any, _ time.Time) string {
	o, ok := value.(map[string]any)
	if !ok || o["rate_bps"] == nil {
		return ""
	}
	if d, _ := o["effective_from"].(string); strings.TrimSpace(d) != "" {
		return ""
	}
	return "a rate change needs the date it applies from: effective_from (YYYY-MM-DD; today for an immediate correction)"
}

// OverridesSchema is the JSON Schema of the books setting tax_rate_overrides. It encodes the country lock (each
// country only lists its own regime's codes; unknown countries are rejected), each code's treatment (0 % codes
// stay 0; taxable codes stay above 0) and the source requirement for changed rates, so an ops settings write that
// breaks them is refused with 400 validation_failed. The date a taxable code's rate changes on (effective_from,
// BUG-0555) is the check RateDated ("x-check" on the code), which runs only on the codes a write sets or changes
// (BUG-1022): Validate (read time) and every other write still accept a stored undated change.
func OverridesSchema() map[string]any {
	countries := map[string]any{}
	for _, cc := range builtin.Countries() {
		reg := builtin.regimes[cc]
		codes := map[string]any{}
		for _, x := range reg.Rates {
			rate := map[string]any{"type": "integer", "minimum": 1, "maximum": 10000}
			if zeroTreatments[x.Treatment] {
				rate = map[string]any{"type": "integer", "const": 0}
			}
			cited := map[string]any{"anyOf": []any{
				map[string]any{"required": []any{"source_url"}},
				map[string]any{"required": []any{"source_ref"}},
			}}
			node := map[string]any{
				"type": "object", "additionalProperties": false,
				"description": fmt.Sprintf("%s (%s, built-in %s). Research, not tax advice: verify with an adviser.", x.Name, x.Treatment, PercentLabel(x.RateBps)),
				"properties": map[string]any{
					"rate_bps":            rate,
					"effective_from":      map[string]any{"type": "string", "pattern": dateRe.String()},
					"source_url":          map[string]any{"type": "string", "pattern": urlRe.String(), "maxLength": 1000},
					"source_ref":          map[string]any{"type": "string", "maxLength": 500},
					"verified_at":         map[string]any{"type": "string", "pattern": dateRe.String()},
					"confidence":          map[string]any{"type": "string", "enum": []any{ConfidenceHigh, ConfidenceMedium, ConfidenceLow}},
					"verified_by_adviser": map[string]any{"type": "boolean"},
					"note":                map[string]any{"type": "string", "maxLength": 1000},
				},
				"dependentSchemas": map[string]any{"rate_bps": cited},
			}
			if !zeroTreatments[x.Treatment] {
				// a taxable rate changes on a date the switch can see, checked on the codes a write sets or changes
				// (0 % codes cannot change: no date needed)
				node["x-check"] = CheckRateDated
			}
			codes[x.Code] = node
		}
		countries[cc] = map[string]any{"type": "object", "additionalProperties": false,
			"description": fmt.Sprintf("%s rate overrides (country-locked: only %s codes)", reg.Code, cc), "properties": codes}
	}
	return map[string]any{
		"type": "object", "additionalProperties": false, "properties": countries,
		"description": "Operator overrides of statutory VAT/GST rates per country (global layer only; tenant values are ignored). " +
			"A code can only be edited under its own country. A changed rate must cite its source and the date it applies from " +
			"(effective_from; today for an immediate correction): books.tax_rate_switch moves merchants' stored tax codes on that date. " +
			"Not tax advice: verify with an adviser.",
	}
}
