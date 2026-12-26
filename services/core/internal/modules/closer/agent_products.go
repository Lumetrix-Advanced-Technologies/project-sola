package closer

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// =================================================================================================
// greeting, quotes and products
// =================================================================================================

func (t *turn) greet(ctx context.Context, intent string) {
	t.intent = intent
	if intent == brain.IntentGreeting && t.cfg.PicksCount > 0 && t.conv.Context.AITurns == 0 && len(t.conv.Context.Cart) == 0 {
		if picks := t.s.picks(ctx, t.tid, t.cfg.PicksCount, t.now, t.lang); len(picks) > 0 {
			t.extra = picksLine(t.lang, picks)
		}
	}
}

// picks returns top / seasonal products, priced by Catalog.QuotePrice (event > season > base).
func (s *service) picks(ctx context.Context, tenantID uuid.UUID, n int, now time.Time, lang string) []Pick {
	cat, err := s.catalog()
	if err != nil {
		return nil
	}
	ps, err := cat.SearchProducts(ctx, tenantID, "", 40)
	if err != nil {
		return nil
	}
	type cand struct {
		p    Pick
		rank int
	}
	var cands []cand
	seen := map[uuid.UUID]bool{}
	for _, p := range ps {
		id, name, code := p.ID, p.Name, p.Code
		if p.ParentID != nil { // browse lists variants: show the template once
			if seen[*p.ParentID] {
				continue
			}
			if tpl, err := cat.GetProduct(ctx, tenantID, *p.ParentID); err == nil {
				id, name, code = tpl.ID, tpl.Name, tpl.Code
				if lang == brain.LangBengali && tpl.NameBN != "" {
					name = tpl.NameBN
				}
			}
		} else if lang == brain.LangBengali && p.NameBN != "" {
			name = p.NameBN
		}
		if seen[id] || (p.Type == contracts.ProductService) {
			continue
		}
		seen[id] = true
		q, err := cat.QuotePrice(ctx, tenantID, id, now)
		if err != nil || !q.Available || q.PreOrder || q.Price.Minor <= 0 {
			continue
		}
		r := 2
		switch {
		case strings.HasPrefix(q.Rule, contracts.RuleEventPfx):
			r = 0
		case q.Rule == contracts.RuleSeason:
			r = 1
		}
		cands = append(cands, cand{Pick{Name: name, Code: code, PriceMinor: q.Price.Minor, Currency: q.Price.Currency, Label: q.EventName}, r})
		if len(cands) >= 3*n {
			break
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].rank < cands[j].rank })
	var out []Pick
	for i := 0; i < len(cands) && i < n; i++ {
		out = append(out, cands[i].p)
	}
	return out
}

var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`dam daam koto price prices cost rate ache ase ki er ta ti eta eita ei oi apnar amar ami apni
		nibo nebo chai lagbe order korbo korte kinbo available stock size color colour please plz pls vai bhai bhaiya apu din den hobe
		kemon the is a an do you have this that what how much and or for with any can i want need show me send pic picture details
		price? koi kothay ar o to na hi hello salam assalamu alaikum ji ok okay taka tk bdt
		দাম কত আছে অর্ডার করব চাই লাগবে এটা এটার এই কি আমার আপনার দেন দিন প্লিজ সাইজ কালার টাকা`) {
		stopWords[w] = true
	}
}

// searchQuery strips chatter, codes and numbers from a message to search the catalog by name.
func searchQuery(text string, codes []string) string {
	codeSet := map[string]bool{}
	for _, c := range codes {
		codeSet[strings.ToLower(c)] = true
	}
	var keep []string
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 0x0980 && r <= 0x09FF || r == '-')
	}) {
		w = strings.Trim(w, "-")
		if len([]rune(w)) < 3 || stopWords[w] || codeSet[w] {
			continue
		}
		keep = append(keep, w)
	}
	if len(keep) > 4 {
		keep = keep[:4]
	}
	return strings.Join(keep, " ")
}

var refersBackRe = regexp.MustCompile(`(?i)\b(eta|eita|oita|this|that|it|same)\b|এটা|এটার|ওটা|এইটা`)

// resolveProducts finds the products a message is about: product codes, else
// the product under discussion ("eta koto?"), else a catalog name search.
// Variants are reported through their template (with the variant remembered).
func (t *turn) resolveProducts(ctx context.Context, allowSearch bool) ([]resolved, error) {
	cat, err := t.s.catalog()
	if err != nil {
		return nil, err
	}
	var out []resolved
	seen := map[uuid.UUID]bool{}
	add := func(p contracts.Product) {
		r := resolved{product: p}
		if p.ParentID != nil {
			if tpl, err := cat.GetProduct(ctx, t.tid, *p.ParentID); err == nil {
				v := p
				r.product, r.variant = tpl, &v
			}
		}
		if seen[r.product.ID] || len(out) >= 3 {
			return
		}
		seen[r.product.ID] = true
		out = append(out, r)
	}
	for _, code := range t.u.Entities.ProductCodes {
		p, err := cat.GetProductByCode(ctx, t.tid, code)
		if err == nil {
			add(p)
		} else if !apperr.IsNotFound(err) {
			return nil, err
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	q := searchQuery(t.text, t.u.Entities.ProductCodes)
	if focus := t.conv.Context.FocusProductID; focus != nil && (q == "" || refersBackRe.MatchString(t.text)) {
		if p, err := cat.GetProduct(ctx, t.tid, *focus); err == nil {
			add(p)
			return out, nil
		}
	}
	if !allowSearch || q == "" {
		return out, nil
	}
	ps, err := cat.SearchProducts(ctx, t.tid, q, 5)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		add(p)
	}
	return out, nil
}

type resolved struct {
	product contracts.Product
	variant *contracts.Product
}

// productView is a priced, stock-checked product for facts.
type productView struct {
	product  contracts.Product
	variants []contracts.Product
	sizes    []string
	colors   []string
	quote    contracts.Quote
	inStock  *bool
	chosen   *contracts.Product // variant matching the requested size/colour
}

// view prices a product (QuotePrice is the only price source) and checks stock (Inventory.Available).
func (t *turn) view(ctx context.Context, r resolved, size, color string) (productView, error) {
	cat, err := t.s.catalog()
	if err != nil {
		return productView{}, err
	}
	v := productView{product: r.product}
	if r.product.VariantCount > 0 {
		if v.variants, err = cat.ListVariants(ctx, t.tid, r.product.ID); err != nil {
			return v, err
		}
		v.sizes, v.colors = variantOptions(v.variants)
	}
	if r.variant != nil {
		size = firstNonEmpty(size, r.variant.Attributes["size"])
		color = firstNonEmpty(color, r.variant.Attributes["color"])
	}
	priceID := r.product.ID
	if size != "" || color != "" {
		if m := matchVariant(v.variants, size, color); len(m) == 1 {
			v.chosen = &m[0]
			priceID = m[0].ID
		} else if len(m) > 1 {
			priceID = m[0].ID
		}
	}
	if v.quote, err = cat.QuotePrice(ctx, t.tid, priceID, t.now); err != nil {
		if priceID == r.product.ID {
			return v, err
		}
		if v.quote, err = cat.QuotePrice(ctx, t.tid, r.product.ID, t.now); err != nil {
			return v, err
		}
	}
	if inv, ok := t.s.inventory(); ok && r.product.Type != contracts.ProductService && r.product.Type != contracts.ProductConsumable {
		check := []contracts.Product{r.product}
		switch {
		case v.chosen != nil:
			check = []contracts.Product{*v.chosen}
		case len(v.variants) > 0:
			check = matchVariant(v.variants, size, color)
		}
		any := false
		var stocked []contracts.Product
		for _, p := range check {
			q, err := inv.Available(ctx, t.tid, p.ID, nil)
			if err == nil && q.Raw() > 0 {
				any = true
				stocked = append(stocked, p)
			}
		}
		in := any && v.quote.Available
		v.inStock = &in
		if len(v.variants) > 0 && len(stocked) > 0 && v.chosen == nil {
			v.sizes, v.colors = variantOptions(stocked) // offer what is actually in stock
		}
	} else {
		in := v.quote.Available
		v.inStock = &in
	}
	return v, nil
}

func (t *turn) displayName(p contracts.Product) string {
	if t.lang == brain.LangBengali && p.NameBN != "" {
		return p.NameBN
	}
	return p.Name
}

func productCode(p contracts.Product) string {
	if p.Code != "" {
		return p.Code
	}
	if len(p.Codes) > 0 {
		return p.Codes[0]
	}
	return p.SKU
}

// productFacts writes the focus product in owletly-brain's flat facts schema.
func (t *turn) productFacts(v productView) {
	f := t.facts
	f["product_name"] = t.displayName(v.product)
	f["product_code"] = productCode(v.product)
	f["price_minor"] = v.quote.Price.Minor
	f["currency"] = v.quote.Price.Currency
	if v.quote.ListPrice.Minor > v.quote.Price.Minor {
		f["list_price_minor"] = v.quote.ListPrice.Minor
	}
	if v.quote.EventName != "" {
		f["event_name"] = v.quote.EventName
	}
	if v.quote.PreOrder {
		f["pre_order"] = true
	}
	if v.inStock != nil {
		f["in_stock"] = *v.inStock
	}
	if len(v.sizes) > 0 {
		f["sizes"] = toAny(v.sizes)
	}
	if len(v.colors) > 0 {
		f["colors"] = toAny(v.colors)
	}
	if v.product.Description != "" {
		f["description"] = truncate(v.product.Description, 280)
	}
	if t.cfg.DeliveryETA != "" {
		f["delivery_eta"] = t.cfg.DeliveryETA
	}
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func (t *turn) quote(ctx context.Context, intent string) {
	t.intent = intent
	rs, err := t.resolveProducts(ctx, true)
	if err != nil {
		t.s.d.Log.Warn("closer: product lookup failed", "err", err)
		return
	}
	if len(rs) == 0 {
		return // brain asks for a code / screenshot (no product facts)
	}
	c := &t.conv.Context
	var productIDs []any
	var others []map[string]any
	var focus *contracts.Quote
	c.Candidates = nil
	for _, r := range rs {
		v, err := t.view(ctx, r, t.u.Entities.Size, t.u.Entities.Color)
		if err != nil {
			continue
		}
		cand := Candidate{ProductID: r.product.ID, SKU: r.product.SKU, Code: productCode(r.product), Name: r.product.Name,
			PriceMinor: v.quote.Price.Minor, Currency: v.quote.Price.Currency}
		c.Candidates = append(c.Candidates, cand)
		productIDs = append(productIDs, r.product.ID)
		if focus == nil {
			t.productFacts(v)
			id := r.product.ID
			c.FocusProductID = &id
			fq := v.quote
			focus = &fq
			continue
		}
		others = append(others, map[string]any{"name": t.displayName(r.product), "code": productCode(r.product),
			"price_minor": v.quote.Price.Minor})
	}
	if focus != nil {
		t.events = append(t.events, pendingEvent{EvQuoteSent, t.conv.ID.String(), map[string]any{
			"conversation_id": t.conv.ID, "product_ids": productIDs, "quoted_minor": focus.Price.Minor,
			"currency": focus.Price.Currency, "rule": focus.Rule, "sandbox": t.conv.Sandbox}})
	}
	if len(others) > 0 {
		t.facts["products"] = others
	}
	if len(c.Candidates) > maxCandidates {
		c.Candidates = c.Candidates[:maxCandidates]
	}
	if len(c.Candidates) > 0 && t.conv.Stage != StageCheckoutSent && t.conv.Stage != StageAwaitingConfirmation {
		t.stageTo = StageQuoting
	}
}
