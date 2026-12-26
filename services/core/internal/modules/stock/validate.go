package stock

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ---------------------------------------------------------------------------
// Validation helpers
// ---------------------------------------------------------------------------

var (
	weekdays   = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
	hoursRe    = regexp.MustCompile(`^(closed|([01]\d|2[0-3]):[0-5]\d-([01]\d|2[0-3]):[0-5]\d)$`)
	skuRe      = regexp.MustCompile(`^[A-Z0-9][A-Z0-9._/-]{0,63}$`)
	codeRe     = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]{0,15}$`)
	slugRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	whCodeRe   = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_-]{0,31}$`)
	locCodeRe  = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_/-]{0,63}$`)
	lotCodeRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$`)
	barcodeRe  = regexp.MustCompile(`^[0-9A-Za-z-]{4,64}$`)
	currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)
)

// NormalizeSKU upper-cases and trims a SKU.
func NormalizeSKU(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// NormalizeCode upper-cases a live/chat code, strips spaces and a leading '#', and maps Bangla digits to ASCII
// ("A১২" typed on a Bangla keyboard is code A12).
func NormalizeCode(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "#")
	s = strings.ReplaceAll(s, " ", "")
	return strings.Map(func(r rune) rune {
		if r >= '০' && r <= '৯' {
			return '0' + (r - '০')
		}
		return r
	}, s)
}

// normalizeBehavior maps the API alias "show_off_price" to the stored "off_season_price".
func normalizeBehavior(b string) string {
	b = strings.ToLower(strings.TrimSpace(b))
	if b == contracts.OffSeasonShowPrice {
		return contracts.OffSeasonPrice
	}
	return b
}

// normalizeMonths dedupes and sorts months; returns an error message on out-of-range values.
func normalizeMonths(ms []int) ([]int, string) {
	seen := map[int]bool{}
	out := []int{}
	for _, m := range ms {
		if m < 1 || m > 12 {
			return nil, fmt.Sprintf("month %d is not in 1..12", m)
		}
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	sort.Ints(out)
	return out, ""
}

// normalizeCodes upper-cases, dedupes and validates live/chat codes.
func normalizeCodes(field string, codes []string) ([]string, []apperr.FieldError) {
	var fes []apperr.FieldError
	out := []string{}
	for i, c := range codes {
		n := NormalizeCode(c)
		if !codeRe.MatchString(n) {
			fes = append(fes, apperr.Field(fmt.Sprintf("%s[%d]", field, i), "invalid", "codes are 1-16 letters, digits or '-' (e.g. A12)"))
			continue
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if len(out) > maxCodes {
		fes = append(fes, apperr.Field(field, "too_many", fmt.Sprintf("at most %d codes", maxCodes)))
	}
	return out, fes
}

// validateProduct checks a fully-resolved product before insert/update.
func validateProduct(p Product, prefix string) []apperr.FieldError {
	var fes []apperr.FieldError
	f := func(field, code, msg string) { fes = append(fes, apperr.Field(prefix+field, code, msg)) }
	if !skuRe.MatchString(p.SKU) {
		f("sku", "invalid", "SKU is 1-64 characters: A-Z, 0-9, '.', '_', '/', '-' (upper-cased)")
	}
	if n := len([]rune(strings.TrimSpace(p.Name))); n < 1 || n > 200 {
		f("name", "required", "name is required (max 200 characters)")
	}
	if len([]rune(p.NameBN)) > 200 {
		f("name_bn", "too_long", "max 200 characters")
	}
	if len(p.Description) > 5000 {
		f("description", "too_long", "max 5000 characters")
	}
	switch p.Type {
	case TypeStockable, TypeConsumable, TypeService:
	default:
		f("type", "invalid", "type is stockable, consumable or service")
	}
	switch p.Tracking {
	case TrackNone, TrackLot, TrackSerial:
	default:
		f("tracking", "invalid", "tracking is none, lot or serial")
	}
	if p.Tracking != TrackNone && p.Type != TypeStockable {
		f("tracking", "invalid", "only stockable products can be lot/serial tracked")
	}
	if l := len(p.UOM); l < 1 || l > 16 {
		f("uom", "invalid", "unit of measure is 1-16 characters")
	}
	if p.ListPriceMinor < 0 {
		f("list_price_minor", "invalid", "must be >= 0")
	}
	if p.CostMinor < 0 {
		f("cost_minor", "invalid", "must be >= 0")
	}
	if !currencyRe.MatchString(p.Currency) {
		f("currency", "invalid", "ISO 4217 code, e.g. BDT")
	}
	if p.TaxRateBP < 0 || p.TaxRateBP > 10000 {
		f("tax_rate_bp", "invalid", "basis points 0..10000")
	}
	if p.Barcode != nil && !barcodeRe.MatchString(*p.Barcode) {
		f("barcode", "invalid", "4-64 letters, digits or '-'")
	}
	if len(p.Images) > maxImages {
		f("images", "too_many", fmt.Sprintf("at most %d images", maxImages))
	}
	for i, u := range p.Images {
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "/") {
			f(fmt.Sprintf("images[%d]", i), "invalid", "image must be an http(s) URL or an absolute path")
		}
	}
	if len(p.Attributes) > 20 {
		f("attributes", "too_many", "at most 20 attributes")
	}
	for k, v := range p.Attributes {
		if k == "" || len(k) > 40 || len(v) > 100 {
			f("attributes", "invalid", "attribute keys are 1-40 and values up to 100 characters")
			break
		}
	}
	if p.IsSeasonal && len(p.ActiveMonths) == 0 {
		f("active_months", "required", "a seasonal product needs at least one active month")
	}
	if len(p.ActiveMonths) == 12 && p.IsSeasonal {
		f("active_months", "invalid", "a product active in all 12 months is not seasonal")
	}
	switch p.OffSeasonBehavior {
	case contracts.OffSeasonHide, contracts.OffSeasonPrice, contracts.OffSeasonPreOrder:
	default:
		f("off_season_behavior", "invalid", "hide, off_season_price (alias show_off_price) or pre_order")
	}
	if p.OffSeasonPriceMinor != nil && *p.OffSeasonPriceMinor < 0 {
		f("off_season_price_minor", "invalid", "must be >= 0")
	}
	return fes
}

// validateBranch checks a fully-resolved branch before insert/update.
func validateBranch(b Branch) []apperr.FieldError {
	var fes []apperr.FieldError
	f := func(field, code, msg string) { fes = append(fes, apperr.Field(field, code, msg)) }
	if !whCodeRe.MatchString(b.Code) {
		f("code", "invalid", "1-32 characters: A-Z, 0-9, '_' or '-' (e.g. CTG)")
	}
	if n := len([]rune(strings.TrimSpace(b.Name))); n < 1 || n > 120 {
		f("name", "required", "name is required (max 120 characters)")
	}
	if len([]rune(b.TradeLicence)) > 64 {
		f("trade_licence", "too_long", "max 64 characters")
	}
	if len([]rune(b.BIN)) > 32 {
		f("bin", "too_long", "max 32 characters")
	}
	if len([]rune(b.Phone)) > 32 {
		f("phone", "too_long", "max 32 characters")
	}
	if n := len(b.Timezone); n < 1 || n > 64 {
		f("timezone", "invalid", "an IANA time zone such as Asia/Dhaka")
	} else if _, err := time.LoadLocation(b.Timezone); err != nil {
		f("timezone", "invalid", "unknown time zone "+b.Timezone)
	}
	for day, hours := range b.OpeningHours {
		if !slices.Contains(weekdays, day) {
			f("opening_hours", "invalid", "days are mon, tue, wed, thu, fri, sat, sun")
			break
		}
		if !hoursRe.MatchString(hours) {
			f("opening_hours."+day, "invalid", `"HH:MM-HH:MM" or "closed"`)
		}
	}
	return fes
}

func validatePriceEvent(e PriceEvent) []apperr.FieldError {
	var fes []apperr.FieldError
	f := func(field, code, msg string) { fes = append(fes, apperr.Field(field, code, msg)) }
	if !slugRe.MatchString(e.Code) {
		f("code", "invalid", "code is a lower-case slug, e.g. eid_ul_fitr_2027")
	}
	if n := len([]rune(strings.TrimSpace(e.Name))); n < 1 || n > 120 {
		f("name", "required", "name is required (max 120 characters)")
	}
	if len([]rune(e.NameBN)) > 120 {
		f("name_bn", "too_long", "max 120 characters")
	}
	switch e.Kind {
	case EventFestival, EventFlash, EventSeason:
	default:
		f("kind", "invalid", "kind is festival, flash or season")
	}
	if e.StartsAt.IsZero() || e.EndsAt.IsZero() || !e.EndsAt.After(e.StartsAt) {
		f("ends_at", "invalid", "starts_at and ends_at are required and ends_at must be after starts_at")
	}
	if (e.PriceMinor == nil) == (e.PercentOffBPS == nil) {
		f("price_minor", "invalid", "set exactly one of price_minor or percent_off_bps")
	}
	if e.PriceMinor != nil && *e.PriceMinor < 0 {
		f("price_minor", "invalid", "must be >= 0")
	}
	if e.PercentOffBPS != nil && (*e.PercentOffBPS < 1 || *e.PercentOffBPS > 10000) {
		f("percent_off_bps", "invalid", "basis points 1..10000 (1500 = 15% off)")
	}
	if !currencyRe.MatchString(e.Currency) {
		f("currency", "invalid", "ISO 4217 code")
	}
	switch e.Scope {
	case ScopeProduct:
		if e.ProductID == nil || e.CategoryID != nil {
			f("product_id", "required", "scope product needs product_id (and no category_id)")
		}
	case ScopeCategory:
		if e.CategoryID == nil || e.ProductID != nil {
			f("category_id", "required", "scope category needs category_id (and no product_id)")
		}
	case ScopeAll:
		if e.CategoryID != nil || e.ProductID != nil {
			f("scope", "invalid", "scope all takes neither product_id nor category_id")
		}
	default:
		f("scope", "invalid", "scope is product, category or all")
	}
	if e.Priority < -1000 || e.Priority > 1000 {
		f("priority", "invalid", "priority is -1000..1000")
	}
	if len(e.BranchIDs) > maxEventBranches {
		f("branch_ids", "too_many", fmt.Sprintf("at most %d branches", maxEventBranches))
	}
	return fes
}

// normalizeBranchIDs dedupes and sorts branch ids (stored sorted so two events limited to the same branches compare
// equal); nil becomes the empty list (every branch).
func normalizeBranchIDs(ids []uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if id != uuid.Nil && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out
}

func ptr[T any](v T) *T { return &v }

// truncateRunes cuts s to at most n characters. Never slice free text by bytes: a Bangla reason cut inside a UTF-8
// sequence is rejected by Postgres (22021) and failed the whole request.
func truncateRunes(s string, n int) string {
	if n < 0 {
		n = 0
	}
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}

func deref[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}
