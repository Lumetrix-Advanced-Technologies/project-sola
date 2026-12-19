package crm

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// SegmentRules is a segment definition. Every present rule must match (AND);
// list rules match any element (OR) except tags_all. Dates are calendar days of
// the workspace's zone (D-023, D-024; Asia/Dhaka in Bangladesh, BUG-1043):
// last_order_before = strictly before that day,
// last_order_after = on or after that day. The *_days variants are relative
// to "now" so a segment such as "Lapsed 90d" never goes stale.
//
// Contacts that are merged, archived or erased never match; blocked contacts
// match only when lifecycle explicitly lists "blocked".
type SegmentRules struct {
	TagsAny             []string    `json:"tags_any,omitempty"`
	TagsAll             []string    `json:"tags_all,omitempty"`
	TagsNone            []string    `json:"tags_none,omitempty"`
	Lifecycle           []Lifecycle `json:"lifecycle,omitempty"`
	Kinds               []Kind      `json:"kinds,omitempty"`
	Districts           []string    `json:"districts,omitempty"`
	SourceChannels      []string    `json:"source_channels,omitempty"`
	LastOrderBefore     string      `json:"last_order_before,omitempty"`      // YYYY-MM-DD
	LastOrderAfter      string      `json:"last_order_after,omitempty"`       // YYYY-MM-DD
	LastOrderBeforeDays *int        `json:"last_order_before_days,omitempty"` // last order more than N days ago
	LastOrderAfterDays  *int        `json:"last_order_after_days,omitempty"`  // last order within the last N days
	MinLTVMinor         *int64      `json:"min_ltv_minor,omitempty"`
	MinOrders           *int        `json:"min_orders,omitempty"`
	OptInOnly           bool        `json:"opt_in_only,omitempty"`
}

const (
	maxRuleItems = 50
	maxRuleDays  = 3650
)

// Normalize validates the rules and returns a canonical copy (normalised
// tags, lower-cased districts/channels, deduped lists).
func (r SegmentRules) Normalize() (SegmentRules, error) {
	var fes []apperr.FieldError
	out := r
	tagList := func(field string, in []string) []string {
		if len(in) > maxRuleItems {
			fes = append(fes, apperr.Field("rules."+field, "too_many", fmt.Sprintf("at most %d items", maxRuleItems)))
			return nil
		}
		t, err := normalizeTags("rules."+field, in)
		if err != nil {
			fes = append(fes, apperr.From(err).Fields...)
			return nil
		}
		if len(t) == 0 {
			return nil
		}
		return t
	}
	out.TagsAny = tagList("tags_any", r.TagsAny)
	out.TagsAll = tagList("tags_all", r.TagsAll)
	out.TagsNone = tagList("tags_none", r.TagsNone)

	out.Lifecycle = nil
	for i, l := range r.Lifecycle {
		if !l.Valid() {
			fes = append(fes, apperr.Field(fmt.Sprintf("rules.lifecycle[%d]", i), "invalid", "lead, customer, vendor or blocked"))
			continue
		}
		if !containsLifecycle(out.Lifecycle, l) {
			out.Lifecycle = append(out.Lifecycle, l)
		}
	}
	out.Kinds = nil
	for i, k := range r.Kinds {
		if !k.Valid() {
			fes = append(fes, apperr.Field(fmt.Sprintf("rules.kinds[%d]", i), "invalid", "person or company"))
			continue
		}
		if !containsKind(out.Kinds, k) {
			out.Kinds = append(out.Kinds, k)
		}
	}
	strList := func(field string, in []string, check func(string) bool) []string {
		if len(in) > maxRuleItems {
			fes = append(fes, apperr.Field("rules."+field, "too_many", fmt.Sprintf("at most %d items", maxRuleItems)))
			return nil
		}
		var res []string
		for i, s := range in {
			s, ok := cleanText(s, 100)
			s = strings.ToLower(s)
			if s == "" || !ok || (check != nil && !check(s)) {
				fes = append(fes, apperr.Field(fmt.Sprintf("rules.%s[%d]", field, i), "invalid", "invalid value"))
				continue
			}
			if !containsStr(res, s) {
				res = append(res, s)
			}
		}
		return res
	}
	out.Districts = strList("districts", r.Districts, nil)
	out.SourceChannels = strList("source_channels", r.SourceChannels, func(s string) bool { return contracts.Channel(s).Valid() })

	var before, after time.Time
	if r.LastOrderBefore != "" {
		t, err := clock.ParseDhakaDate(r.LastOrderBefore)
		if err != nil {
			fes = append(fes, apperr.Field("rules.last_order_before", "invalid_date", "use YYYY-MM-DD"))
		}
		before = t
	}
	if r.LastOrderAfter != "" {
		t, err := clock.ParseDhakaDate(r.LastOrderAfter)
		if err != nil {
			fes = append(fes, apperr.Field("rules.last_order_after", "invalid_date", "use YYYY-MM-DD"))
		}
		after = t
	}
	if !before.IsZero() && !after.IsZero() && !after.Before(before) {
		fes = append(fes, apperr.Field("rules.last_order_after", "empty_range", "last_order_after must be earlier than last_order_before"))
	}
	days := func(field string, p *int) {
		if p != nil && (*p < 1 || *p > maxRuleDays) {
			fes = append(fes, apperr.Field("rules."+field, "out_of_range", fmt.Sprintf("between 1 and %d days", maxRuleDays)))
		}
	}
	days("last_order_before_days", r.LastOrderBeforeDays)
	days("last_order_after_days", r.LastOrderAfterDays)
	if r.LastOrderBeforeDays != nil && r.LastOrderAfterDays != nil && *r.LastOrderAfterDays <= *r.LastOrderBeforeDays {
		fes = append(fes, apperr.Field("rules.last_order_after_days", "empty_range", "last_order_after_days must be greater than last_order_before_days"))
	}
	if r.MinLTVMinor != nil && *r.MinLTVMinor < 0 {
		fes = append(fes, apperr.Field("rules.min_ltv_minor", "out_of_range", "must be ≥ 0"))
	}
	if r.MinOrders != nil && (*r.MinOrders < 0 || *r.MinOrders > 100000) {
		fes = append(fes, apperr.Field("rules.min_orders", "out_of_range", "must be between 0 and 100000"))
	}
	if len(fes) > 0 {
		return SegmentRules{}, apperr.Invalid("invalid segment rules", fes...)
	}
	return out, nil
}

func containsLifecycle(xs []Lifecycle, x Lifecycle) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func containsKind(xs []Kind, x Kind) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func containsStr(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// sqlArgs accumulates positional parameters ($1, $2 …). Only values ever go
// into args; the SQL text is built exclusively from constants in this file.
type sqlArgs struct {
	args []any
}

func (a *sqlArgs) add(v any) string {
	a.args = append(a.args, v)
	return "$" + strconv.Itoa(len(a.args))
}

// compileRules turns normalised rules into a parameterised WHERE fragment over
// crm.contacts aliased "c". Placeholders continue after the args already in
// a (so callers can prepend their own parameters). now anchors *_days rules;
// dates are midnights of loc, the workspace's zone.
// The result never contains user input: only constant SQL and $N references.
func compileRules(r SegmentRules, now time.Time, loc *time.Location, a *sqlArgs) string {
	conds := []string{"c.merged_into_id IS NULL", "c.archived_at IS NULL", "c.anonymized_at IS NULL"}
	if len(r.Lifecycle) > 0 {
		ls := make([]string, len(r.Lifecycle))
		for i, l := range r.Lifecycle {
			ls[i] = string(l)
		}
		conds = append(conds, "c.lifecycle = ANY("+a.add(ls)+"::text[])")
	} else {
		conds = append(conds, "c.lifecycle <> 'blocked'")
	}
	if len(r.Kinds) > 0 {
		ks := make([]string, len(r.Kinds))
		for i, k := range r.Kinds {
			ks[i] = string(k)
		}
		conds = append(conds, "c.kind = ANY("+a.add(ks)+"::text[])")
	}
	if len(r.TagsAny) > 0 {
		conds = append(conds, "c.tags && "+a.add(r.TagsAny)+"::text[]")
	}
	if len(r.TagsAll) > 0 {
		conds = append(conds, "c.tags @> "+a.add(r.TagsAll)+"::text[]")
	}
	if len(r.TagsNone) > 0 {
		conds = append(conds, "NOT (c.tags && "+a.add(r.TagsNone)+"::text[])")
	}
	if len(r.Districts) > 0 {
		conds = append(conds, "lower(c.district) = ANY("+a.add(r.Districts)+"::text[])")
	}
	if len(r.SourceChannels) > 0 {
		conds = append(conds, "c.source_channel = ANY("+a.add(r.SourceChannels)+"::text[])")
	}
	if r.LastOrderBefore != "" {
		if t, err := clock.ParseDateIn(r.LastOrderBefore, loc); err == nil {
			conds = append(conds, "c.last_order_at < "+a.add(t.UTC())+"::timestamptz")
		}
	}
	if r.LastOrderAfter != "" {
		if t, err := clock.ParseDateIn(r.LastOrderAfter, loc); err == nil {
			conds = append(conds, "c.last_order_at >= "+a.add(t.UTC())+"::timestamptz")
		}
	}
	if r.LastOrderBeforeDays != nil {
		conds = append(conds, "c.last_order_at < "+a.add(now.Add(-time.Duration(*r.LastOrderBeforeDays)*24*time.Hour).UTC())+"::timestamptz")
	}
	if r.LastOrderAfterDays != nil {
		conds = append(conds, "c.last_order_at >= "+a.add(now.Add(-time.Duration(*r.LastOrderAfterDays)*24*time.Hour).UTC())+"::timestamptz")
	}
	if r.MinLTVMinor != nil {
		conds = append(conds, "c.ltv_minor >= "+a.add(*r.MinLTVMinor)+"::bigint")
	}
	if r.MinOrders != nil {
		conds = append(conds, "c.orders_count >= "+a.add(*r.MinOrders)+"::int")
	}
	if r.OptInOnly {
		conds = append(conds, "c.marketing_opt_in")
	}
	return strings.Join(conds, " AND ")
}

// matchRules evaluates normalised rules against one contact in Go (same
// semantics as compileRules; used by tests to cross-check the SQL compiler).
func matchRules(r SegmentRules, c Contact, now time.Time, loc *time.Location) bool {
	if !c.Active() {
		return false
	}
	if len(r.Lifecycle) > 0 {
		if !containsLifecycle(r.Lifecycle, c.Lifecycle) {
			return false
		}
	} else if c.Lifecycle == LifecycleBlocked {
		return false
	}
	if len(r.Kinds) > 0 && !containsKind(r.Kinds, c.Kind) {
		return false
	}
	has := func(t string) bool { return containsStr(c.Tags, t) }
	if len(r.TagsAny) > 0 {
		ok := false
		for _, t := range r.TagsAny {
			ok = ok || has(t)
		}
		if !ok {
			return false
		}
	}
	for _, t := range r.TagsAll {
		if !has(t) {
			return false
		}
	}
	for _, t := range r.TagsNone {
		if has(t) {
			return false
		}
	}
	if len(r.Districts) > 0 && !containsStr(r.Districts, strings.ToLower(c.District)) {
		return false
	}
	if len(r.SourceChannels) > 0 && !containsStr(r.SourceChannels, c.SourceChannel) {
		return false
	}
	lo := c.Stats.LastOrderAt
	if r.LastOrderBefore != "" {
		t, _ := clock.ParseDateIn(r.LastOrderBefore, loc)
		if lo == nil || !lo.Before(t) {
			return false
		}
	}
	if r.LastOrderAfter != "" {
		t, _ := clock.ParseDateIn(r.LastOrderAfter, loc)
		if lo == nil || lo.Before(t) {
			return false
		}
	}
	if r.LastOrderBeforeDays != nil {
		if lo == nil || !lo.Before(now.Add(-time.Duration(*r.LastOrderBeforeDays)*24*time.Hour)) {
			return false
		}
	}
	if r.LastOrderAfterDays != nil {
		if lo == nil || lo.Before(now.Add(-time.Duration(*r.LastOrderAfterDays)*24*time.Hour)) {
			return false
		}
	}
	if r.MinLTVMinor != nil && c.Stats.LTVMinor < *r.MinLTVMinor {
		return false
	}
	if r.MinOrders != nil && c.Stats.OrdersCount < *r.MinOrders {
		return false
	}
	if r.OptInOnly && !c.MarketingOptIn {
		return false
	}
	return true
}
