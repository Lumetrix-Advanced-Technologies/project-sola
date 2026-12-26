package commerce

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// --- catalog ----------------------------------------------------------------------------------------------------

type wooMeta struct {
	ID    flexString `json:"id,omitempty"`
	Key   string     `json:"key"`
	Value any        `json:"value"`
}

type wooProduct struct {
	ID              flexString `json:"id"`
	Name            string     `json:"name"`
	Type            string     `json:"type"`
	Status          string     `json:"status"`
	Description     string     `json:"description"`
	SKU             string     `json:"sku"`
	Price           string     `json:"price"`
	RegularPrice    string     `json:"regular_price"`
	SalePrice       string     `json:"sale_price"`
	ManageStock     any        `json:"manage_stock"` // bool, or "parent" on variations
	StockQuantity   *int64     `json:"stock_quantity"`
	Permalink       string     `json:"permalink"`
	DateModifiedGMT string     `json:"date_modified_gmt"`
	Images          []struct {
		Src string `json:"src"`
		Alt string `json:"alt"`
	} `json:"images"`
	Attributes []struct {
		Name      string   `json:"name"`
		Option    string   `json:"option"`
		Options   []string `json:"options"`
		Variation bool     `json:"variation"`
		Visible   bool     `json:"visible"`
	} `json:"attributes"`
	MetaData []wooMeta `json:"meta_data"`
}

func wooTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{"2006-01-02T15:04:05", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func wooDate(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05") }

func wooListingStatus(s string) string {
	switch s {
	case "publish":
		return ListingActive
	case "private":
		return ListingPaused
	case "trash":
		return ListingArchived
	}
	return ListingDraft // draft, pending, future
}

func wooProductStatus(s string) string {
	switch s {
	case "", ListingActive:
		return "publish"
	case ListingPaused:
		return "private"
	}
	return "draft"
}

// wooVariantID: a simple product is its own variant ("123"); a variation is "<product>:<variation>" (the stock
// push needs the parent).
func wooVariantID(productID, variationID string) string {
	if variationID == "" || variationID == "0" {
		return productID
	}
	return productID + ":" + variationID
}

func (w wooProduct) variant(id, cur string) Variant {
	v := Variant{ExternalID: id, SKU: w.SKU, Title: w.Name, Price: mustMinor(cmp.Or(w.Price, w.RegularPrice), cur)}
	if reg := mustMinor(w.RegularPrice, cur); w.SalePrice != "" && reg.Minor > v.Price.Minor {
		v.CompareAt = &reg
	}
	if b, ok := w.ManageStock.(bool); ok && b && w.StockQuantity != nil {
		q := *w.StockQuantity
		v.Available = &q
	}
	for _, a := range w.Attributes {
		if a.Option != "" {
			if v.Options == nil {
				v.Options = map[string]string{}
			}
			v.Options[a.Name] = a.Option
		}
	}
	return v
}

func (p *wooProvider) variations(ctx context.Context, productID string) ([]wooProduct, error) {
	var all []wooProduct
	for page := 1; page <= 20; page++ {
		var vs []wooProduct
		res, err := p.call(ctx, http.MethodGet, wooAPIPath+"/products/"+url.PathEscape(productID)+"/variations", url.Values{
			"per_page": {"100"}, "page": {strconv.Itoa(page)}}, nil, &vs)
		if err != nil {
			return nil, err
		}
		all = append(all, vs...)
		if page >= wooPages(res.Header) || len(vs) == 0 {
			break
		}
	}
	return all, nil
}

func (p *wooProvider) listing(ctx context.Context, w wooProduct, cur string) (Listing, error) {
	l := Listing{ExternalID: w.ID.String(), Title: w.Name, Description: w.Description, Status: wooListingStatus(w.Status),
		URL: w.Permalink, UpdatedAt: wooTime(w.DateModifiedGMT)}
	for _, im := range w.Images {
		l.Images = append(l.Images, Image{URL: im.Src, Alt: im.Alt})
	}
	if w.Type == "variable" {
		vs, err := p.variations(ctx, w.ID.String())
		if err != nil {
			return Listing{}, err
		}
		for _, v := range vs {
			l.Variants = append(l.Variants, v.variant(wooVariantID(w.ID.String(), v.ID.String()), cur))
		}
	} else {
		l.Variants = []Variant{w.variant(w.ID.String(), cur)}
	}
	return l, nil
}

// ListListings pages through products (stable id order) with their variations.
func (p *wooProvider) ListListings(ctx context.Context, q ListingQuery) (Page[Listing], error) {
	cur, err := p.shopCurrency(ctx)
	if err != nil {
		return Page[Listing]{}, err
	}
	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	page, _ := strconv.Atoi(string(q.Cursor))
	page = max(page, 1)
	qs := url.Values{"per_page": {strconv.Itoa(limit)}, "page": {strconv.Itoa(page)}, "orderby": {"id"}, "order": {"asc"}}
	if q.UpdatedSince != nil {
		qs.Set("modified_after", wooDate(*q.UpdatedSince))
		qs.Set("dates_are_gmt", "true")
	}
	var ps []wooProduct
	res, err := p.call(ctx, http.MethodGet, wooAPIPath+"/products", qs, nil, &ps)
	if err != nil {
		return Page[Listing]{}, err
	}
	out := Page[Listing]{Next: Cursor(strconv.Itoa(page))}
	for _, w := range ps {
		l, err := p.listing(ctx, w, cur)
		if err != nil {
			return Page[Listing]{}, err
		}
		out.Items = append(out.Items, l)
	}
	if page < wooPages(res.Header) {
		out.HasMore, out.Next = true, Cursor(strconv.Itoa(page+1))
	}
	return out, nil
}

func (p *wooProvider) product(ctx context.Context, id string) (wooProduct, error) {
	var w wooProduct
	_, err := p.call(ctx, http.MethodGet, wooAPIPath+"/products/"+url.PathEscape(id), nil, nil, &w)
	return w, err
}

// wooPrice sets regular / sale price from owletly's price and compare-at.
func wooPrice(m map[string]any, v VariantInput) {
	if v.CompareAt != nil && v.CompareAt.Minor > v.Price.Minor {
		m["regular_price"], m["sale_price"] = minorDecimal(*v.CompareAt), minorDecimal(v.Price)
		return
	}
	m["regular_price"], m["sale_price"] = minorDecimal(v.Price), ""
}

func wooStock(m map[string]any, q *int64) {
	if q != nil {
		m["manage_stock"], m["stock_quantity"] = true, max(*q, 0)
	}
}

// wooAttributes computes the variable product's attributes from the variants (merged with the existing ones).
func wooAttributes(vs []VariantInput, existing wooProduct) ([]map[string]any, []string) {
	opts := map[string][]string{}
	var names []string
	add := func(n, v string) {
		if n == "" || v == "" {
			return
		}
		if _, ok := opts[n]; !ok {
			names = append(names, n)
		}
		if !containsString(opts[n], v) {
			opts[n] = append(opts[n], v)
		}
	}
	for _, a := range existing.Attributes {
		for _, o := range a.Options {
			add(a.Name, o)
		}
	}
	for _, v := range vs {
		keys := make([]string, 0, len(v.Options))
		for k := range v.Options {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			add(k, v.Options[k])
		}
	}
	out := make([]map[string]any, 0, len(names))
	for _, n := range names {
		out = append(out, map[string]any{"name": n, "options": opts[n], "variation": true, "visible": true})
	}
	return out, names
}

func wooVariationAttrs(v VariantInput) []map[string]any {
	keys := make([]string, 0, len(v.Options))
	for k := range v.Options {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]any{"name": k, "option": v.Options[k]})
	}
	return out
}

// findProduct finds a product a retried create already made: by SKU (simple) or by title + owletly ref (variable).
func (p *wooProvider) findProduct(ctx context.Context, in ListingInput, simple bool) (string, error) {
	if simple && strings.TrimSpace(in.Variants[0].SKU) != "" {
		var ps []wooProduct
		if _, err := p.call(ctx, http.MethodGet, wooAPIPath+"/products", url.Values{"sku": {strings.TrimSpace(in.Variants[0].SKU)}}, nil, &ps); err != nil {
			return "", err
		}
		for _, w := range ps {
			if w.SKU == strings.TrimSpace(in.Variants[0].SKU) {
				return w.ID.String(), nil
			}
		}
		return "", nil
	}
	if in.Ref == "" {
		return "", nil
	}
	var ps []wooProduct
	if _, err := p.call(ctx, http.MethodGet, wooAPIPath+"/products", url.Values{"search": {strings.TrimSpace(in.Title)}, "per_page": {"20"}}, nil, &ps); err != nil {
		return "", err
	}
	for _, w := range ps {
		for _, m := range w.MetaData {
			if m.Key == wooRefMeta && fmt.Sprint(m.Value) == in.Ref {
				return w.ID.String(), nil
			}
		}
	}
	return "", nil
}

// UpsertListing creates or updates a simple product (one variant without options) or a variable product with its
// variations (variations the merchant added on WooCommerce are never deleted).
func (p *wooProvider) UpsertListing(ctx context.Context, in ListingInput) (Listing, error) {
	if err := in.Validate(); err != nil {
		return Listing{}, unprocessable("invalid_listing", err.Error())
	}
	cur, err := p.shopCurrency(ctx)
	if err != nil {
		return Listing{}, err
	}
	for _, v := range in.Variants {
		if v.Price.Currency != "" && !strings.EqualFold(v.Price.Currency, cur) {
			return Listing{}, unprocessable("currency_mismatch", "the shop sells in "+cur+", the price is in "+v.Price.Currency)
		}
	}
	simple := len(in.Variants) == 1 && len(in.Variants[0].Options) == 0
	id, _, _ := strings.Cut(strings.TrimSpace(in.ExternalID), ":")
	if id == "" {
		if id, err = p.findProduct(ctx, in, simple); err != nil {
			return Listing{}, err
		}
	}
	body := map[string]any{"name": strings.TrimSpace(in.Title), "status": wooProductStatus(in.Status)}
	if strings.TrimSpace(in.Description) != "" {
		body["description"] = in.Description
	}
	var existing wooProduct
	if id != "" {
		if existing, err = p.product(ctx, id); err != nil {
			return Listing{}, err
		}
		simple = existing.Type != "variable"
	} else {
		body["meta_data"] = []wooMeta{{Key: wooRefMeta, Value: in.Ref}}
		var imgs []map[string]any
		for _, im := range in.Images {
			if strings.HasPrefix(im.URL, "https://") {
				imgs = append(imgs, map[string]any{"src": im.URL, "alt": im.Alt})
			}
		}
		if len(imgs) > 0 {
			body["images"] = imgs
		}
	}
	if simple {
		v := in.Variants[0]
		body["type"] = "simple"
		body["sku"] = strings.TrimSpace(v.SKU)
		wooPrice(body, v)
		wooStock(body, v.Quantity)
	} else {
		body["type"] = "variable"
		attrs, _ := wooAttributes(in.Variants, existing)
		body["attributes"] = attrs
	}
	var saved wooProduct
	if id == "" {
		_, err = p.call(ctx, http.MethodPost, wooAPIPath+"/products", nil, body, &saved)
	} else {
		delete(body, "type")
		_, err = p.call(ctx, http.MethodPut, wooAPIPath+"/products/"+url.PathEscape(id), nil, body, &saved)
	}
	if err != nil {
		return Listing{}, err
	}
	id = saved.ID.String()
	if !simple {
		if err := p.upsertVariations(ctx, id, in.Variants); err != nil {
			return Listing{}, err
		}
	}
	return p.listing(ctx, saved, cur)
}

func (p *wooProvider) upsertVariations(ctx context.Context, productID string, vs []VariantInput) error {
	existing, err := p.variations(ctx, productID)
	if err != nil {
		return err
	}
	var create, update []map[string]any
	for _, v := range vs {
		m := map[string]any{"sku": strings.TrimSpace(v.SKU)}
		wooPrice(m, v)
		wooStock(m, v.Quantity)
		_, vid, _ := strings.Cut(v.ExternalID, ":")
		for _, e := range existing {
			if (vid != "" && e.ID.String() == vid) || (v.SKU != "" && e.SKU == strings.TrimSpace(v.SKU)) {
				m["id"] = e.ID.String()
				break
			}
		}
		if _, ok := m["id"]; ok {
			update = append(update, m)
			continue
		}
		m["attributes"] = wooVariationAttrs(v)
		m["meta_data"] = []wooMeta{{Key: wooRefMeta, Value: v.Ref}}
		create = append(create, m)
	}
	for start := 0; start < max(len(create), len(update)); start += wooBatch {
		req := map[string]any{}
		if start < len(create) {
			req["create"] = create[start:min(start+wooBatch, len(create))]
		}
		if start < len(update) {
			req["update"] = update[start:min(start+wooBatch, len(update))]
		}
		var res wooBatchResult
		if _, err := p.call(ctx, http.MethodPost, wooAPIPath+"/products/"+url.PathEscape(productID)+"/variations/batch", nil, req, &res); err != nil {
			return err
		}
		for _, list := range [][]wooBatchItem{res.Create, res.Update} {
			for _, it := range list {
				if it.Error != nil {
					return unprocessable("woo_error", "WooCommerce refused a variation: "+it.Error.Message)
				}
			}
		}
	}
	return nil
}

// SetListingStatus publishes a product or makes it private (paused: not purchasable, kept for the owner).
func (p *wooProvider) SetListingStatus(ctx context.Context, externalListingID, status string) error {
	id, _, _ := strings.Cut(strings.TrimSpace(externalListingID), ":")
	var st string
	switch status {
	case ListingActive:
		st = "publish"
	case ListingPaused:
		st = "private"
	case ListingDraft, ListingArchived:
		st = "draft"
	default:
		return unprocessable("invalid_status", "unknown listing status "+status)
	}
	_, err := p.call(ctx, http.MethodPut, wooAPIPath+"/products/"+url.PathEscape(id), nil, map[string]any{"status": st}, nil)
	return err
}

// --- inventory --------------------------------------------------------------------------------------------------

type wooBatchItem struct {
	ID    flexString `json:"id"`
	Error *wooError  `json:"error"`
}

type wooBatchResult struct {
	Create []wooBatchItem `json:"create"`
	Update []wooBatchItem `json:"update"`
}

// SetInventory sets stock_quantity (manage_stock on) through the batch endpoints: simple products in
// /products/batch, variations per parent in /products/<id>/variations/batch. WooCommerce has one stock location.
func (p *wooProvider) SetInventory(ctx context.Context, updates []InventoryUpdate) ([]InventoryResult, error) {
	results := make([]InventoryResult, len(updates))
	groups := map[string][]int{} // parent ("" = simple products) → indexes
	var parents []string
	for i, u := range updates {
		results[i] = InventoryResult{ExternalVariantID: u.ExternalVariantID, Available: max(u.Available, 0)}
		if strings.TrimSpace(u.LocationID) != "" {
			results[i].Error, results[i].Permanent = "WooCommerce has a single stock location", true
			continue
		}
		parent, _, isVar := strings.Cut(u.ExternalVariantID, ":")
		if !isVar {
			parent = ""
		}
		if _, ok := groups[parent]; !ok {
			parents = append(parents, parent)
		}
		groups[parent] = append(groups[parent], i)
	}
	for _, parent := range parents {
		idx := groups[parent]
		path := wooAPIPath + "/products/batch"
		if parent != "" {
			path = wooAPIPath + "/products/" + url.PathEscape(parent) + "/variations/batch"
		}
		for start := 0; start < len(idx); start += wooBatch {
			chunk := idx[start:min(start+wooBatch, len(idx))]
			ups := make([]map[string]any, len(chunk))
			for j, i := range chunk {
				id := updates[i].ExternalVariantID
				if parent != "" {
					_, id, _ = strings.Cut(id, ":")
				}
				ups[j] = map[string]any{"id": id, "manage_stock": true, "stock_quantity": results[i].Available}
			}
			var res wooBatchResult
			if _, err := p.call(ctx, http.MethodPost, path, nil, map[string]any{"update": ups}, &res); err != nil {
				if IsRetryable(err) || apperr.HasCode(err, ErrUnauthorized.Code) {
					return nil, err
				}
				for _, i := range chunk {
					results[i].Error, results[i].Permanent = apperr.From(err).Message, apperr.IsNotFound(err)
				}
				continue
			}
			for j, i := range chunk {
				if j >= len(res.Update) {
					results[i].Error = "no result from WooCommerce"
					continue
				}
				if e := res.Update[j].Error; e != nil {
					results[i].Error = platformMessage(e.Message)
					results[i].Permanent = strings.HasSuffix(e.Code, "_invalid_id")
				}
			}
		}
	}
	return results, nil
}
