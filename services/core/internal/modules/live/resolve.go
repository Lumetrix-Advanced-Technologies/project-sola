package live

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Pure helpers that turn a parsed comment plus catalog facts into a concrete variant and quantity, and render
// reply templates. They hold no state and do no I/O (unit-tested in resolve_test.go).

// VariantChoice is the result of matching a parsed comment against a template product's variants.
type VariantChoice struct {
	Chosen         *contracts.Product  // exactly one variant matched
	Candidates     []contracts.Product // the variants still matching (ambiguous when > 1)
	Size           string              // size used for matching ("" = none)
	SizeFromNumber int                 // a bare number consumed as the size (0 = none)
	Options        string              // human list of the available sizes / colours (reply text)
}

// canonicalSize normalises a size for comparison ("xl" → "XL", "2xl" → "XXL", "free size" → "FREE").
func canonicalSize(s string) string {
	s = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
	switch s {
	case "FREESIZE", "FREE":
		return "FREE"
	case "SMALL":
		return "S"
	case "MEDIUM":
		return "M"
	case "LARGE":
		return "L"
	}
	if len(s) == 3 && s[1:] == "XL" && s[0] >= '2' && s[0] <= '5' {
		return strings.Repeat("X", int(s[0]-'0')) + "L"
	}
	return s
}

func colorMatches(attr, want string) bool {
	if want == "" {
		return true
	}
	if attr == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(attr), want) {
		return true
	}
	if c := CanonicalColor(attr); c != "" && c == CanonicalColor(want) {
		return true
	}
	return CanonicalColor(attr) == want
}

// VariantLabel renders "M / Black" from a variant's attributes.
func VariantLabel(v contracts.Product) string {
	var parts []string
	if s := strings.TrimSpace(v.Attributes["size"]); s != "" {
		parts = append(parts, s)
	}
	if c := strings.TrimSpace(v.Attributes["color"]); c != "" {
		parts = append(parts, c)
	}
	return strings.Join(parts, " / ")
}

// variantOptions lists the distinct sizes and colours of variants ("M, L, XL · Black, Maroon").
func variantOptions(vs []contracts.Product) string {
	var sizes, colors []string
	for _, v := range vs {
		if s := strings.TrimSpace(v.Attributes["size"]); s != "" && !slices.Contains(sizes, s) {
			sizes = append(sizes, s)
		}
		if c := strings.TrimSpace(v.Attributes["color"]); c != "" && !slices.Contains(colors, c) {
			colors = append(colors, c)
		}
	}
	var parts []string
	if len(sizes) > 0 {
		parts = append(parts, strings.Join(sizes, ", "))
	}
	if len(colors) > 0 {
		parts = append(parts, strings.Join(colors, ", "))
	}
	return strings.Join(parts, " · ")
}

func hasNumericSizes(vs []contracts.Product) bool {
	for _, v := range vs {
		if _, err := strconv.Atoi(strings.TrimSpace(v.Attributes["size"])); err == nil {
			return true
		}
	}
	return false
}

// PickVariant matches the comment's size / colour hints (and bare numbers that equal a variant size, e.g. a
// panjabi "40") against the variants of a template product.
func PickVariant(p Parsed, variants []contracts.Product) VariantChoice {
	vc := VariantChoice{Options: variantOptions(variants), Size: canonicalSize(p.Size)}
	if vc.Size == "" && len(p.Numbers) > 0 {
		for _, n := range p.Numbers {
			ns := strconv.Itoa(n)
			for _, v := range variants {
				if canonicalSize(v.Attributes["size"]) == ns {
					vc.Size, vc.SizeFromNumber = ns, n
					break
				}
			}
			if vc.Size != "" {
				break
			}
		}
		// a two-digit number on a product sized 38/40/42 is a size that does not exist, not a quantity of 40
		if vc.Size == "" && hasNumericSizes(variants) {
			for _, n := range p.Numbers {
				if n >= 10 {
					vc.Size, vc.SizeFromNumber = strconv.Itoa(n), n
					break
				}
			}
		}
	}
	for _, v := range variants {
		if vc.Size != "" && canonicalSize(v.Attributes["size"]) != vc.Size {
			continue
		}
		if !colorMatches(v.Attributes["color"], p.Color) {
			continue
		}
		vc.Candidates = append(vc.Candidates, v)
	}
	if len(vc.Candidates) == 1 {
		c := vc.Candidates[0]
		vc.Chosen = &c
	}
	return vc
}

// ResolveQty picks the quantity: an explicit marker, else the first bare number not used as a size, else 1.
// The result is capped by maxQty (> 0); capped reports whether the request was reduced.
func ResolveQty(p Parsed, sizeFromNumber, maxQty int) (requested, granted int, capped bool) {
	requested = 1
	switch {
	case p.QtyExplicit && p.Qty > 0:
		requested = p.Qty
	default:
		skipped := false
		for _, n := range p.Numbers {
			if !skipped && sizeFromNumber != 0 && n == sizeFromNumber {
				skipped = true
				continue
			}
			requested = n
			break
		}
	}
	if requested < 1 {
		requested = 1
	}
	granted = requested
	if maxQty > 0 && granted > maxQty {
		granted, capped = maxQty, true
	}
	return requested, granted, capped
}

// ---- reply templates --------------------------------------------------------------------------

// replyVars are the placeholders available in reply templates.
type replyVars struct {
	Name, Product, Variant, Code, Qty, Price, Total, Link, Minutes, Expires, Options string
}

// renderTemplate substitutes {name} {product} {variant} {code} {qty} {price} {total} {link} {minutes}
// {expires} {options} and tidies punctuation left by empty values.
func renderTemplate(tpl string, v replyVars) string {
	variant := ""
	if v.Variant != "" {
		variant = " (" + v.Variant + ")"
	}
	out := strings.NewReplacer(
		"{name}", v.Name, "{product}", v.Product, "{variant}", variant, "{code}", v.Code, "{qty}", v.Qty,
		"{price}", v.Price, "{total}", v.Total, "{link}", v.Link, "{minutes}", v.Minutes, "{expires}", v.Expires,
		"{options}", v.Options,
	).Replace(tpl)
	for strings.Contains(out, "  ") {
		out = strings.ReplaceAll(out, "  ", " ")
	}
	out = strings.TrimSpace(out)
	out = strings.TrimLeft(out, ",;: ")
	return strings.TrimSpace(out)
}

// formatPrice renders minor units for a customer message ("৳1,850", "৳1,850.50").
func formatPrice(minor int64, currency string) string {
	if currency == "" {
		currency = "BDT"
	}
	s := money.New(minor, currency).Format()
	return strings.TrimSuffix(s, ".00")
}

// formatClock renders an instant as HH:MM in Asia/Dhaka.
func formatClock(t time.Time) string { return clock.InDhaka(t).Format("15:04") }

// pickLanguage resolves the reply language from the reply_language setting and the comment.
func pickLanguage(setting string, p Parsed) string {
	switch setting {
	case "bn", "en":
		return setting
	}
	if p.Language == "bn" {
		return "bn"
	}
	return "en"
}
