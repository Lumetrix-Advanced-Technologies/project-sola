package commerce

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- items -------------------------------------------------------------------------------------------------------

// mcPrice renders "1850.00 BDT" (amount, space, ISO 4217 code; period decimal separator).
func mcPrice(a money.Amount) string {
	return lvDecimal(a.Minor, a.Currency) + " " + strings.ToUpper(a.Currency)
}

var mcPriceRe = regexp.MustCompile(`[0-9][0-9,]*(\.[0-9]+)?`)

// mcParsePrice reads the formatted price Graph returns on product items ("৳1,850.00", "BDT1,850.00", "1850.00 BDT").
func mcParsePrice(formatted, currency string) money.Amount {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		for _, f := range strings.Fields(formatted) {
			if len(f) == 3 && strings.ToUpper(f) == f && f[0] >= 'A' && f[0] <= 'Z' {
				cur = f
			}
		}
	}
	if cur == "" {
		cur = "BDT"
	}
	m := mcPriceRe.FindString(formatted)
	v, err := lvMinor(strings.ReplaceAll(m, ",", ""), cur)
	if err != nil {
		v = 0
	}
	return money.New(v, cur)
}

func mcAvailability(q *int64) string {
	if q != nil && *q <= 0 {
		return "out of stock"
	}
	return "in stock"
}

var mcGTINRe = regexp.MustCompile(`^[0-9]{8,14}$`)

// itemData builds one PRODUCT_ITEM data map for a variant.
func (p *mcProvider) itemData(in ListingInput, v VariantInput, link string) (map[string]any, error) {
	rid := strings.TrimSpace(cmp.Or(v.SKU, v.Ref))
	if rid == "" || len(rid) > 100 || strings.Contains(rid, ",") {
		return nil, apperr.Invalid("Meta needs a retailer id (the SKU, at most 100 characters, no commas) for every variant")
	}
	title := lvClean(in.Title, 200)
	if v.Title != "" && len(in.Variants) > 1 {
		title = lvClean(in.Title+" - "+v.Title, 200)
	}
	desc := lvStripHTML(in.Description, 9999)
	if desc == "" {
		desc = title
	}
	brand := lvClean(cmp.Or(v.Options["brand"], p.brand), 100)
	if brand == "" {
		brand = title
	}
	d := map[string]any{"id": rid, "title": title, "description": desc, "availability": mcAvailability(v.Quantity), "condition": "new",
		"price": mcPrice(v.Price), "link": link, "brand": brand, "status": "active"}
	if v.CompareAt != nil && v.CompareAt.Minor > v.Price.Minor {
		d["price"], d["sale_price"] = mcPrice(*v.CompareAt), mcPrice(v.Price)
	}
	if len(in.Images) > 0 {
		d["image_link"] = in.Images[0].URL
		var more []string
		for _, im := range in.Images[1:min(len(in.Images), 21)] {
			more = append(more, im.URL)
		}
		if len(more) > 0 {
			d["additional_image_link"] = strings.Join(more, ",")
		}
	}
	if len(in.Variants) > 1 {
		d["item_group_id"] = lvClean(in.Ref, 100)
	}
	if v.Quantity != nil {
		d["quantity_to_sell_on_facebook"] = max(*v.Quantity, 0)
	}
	if c := v.Options["color"]; c != "" {
		d["color"] = lvClean(c, 200)
	}
	if s := v.Options["size"]; s != "" {
		d["size"] = lvClean(s, 200)
	}
	if b := strings.TrimSpace(v.Barcode); mcGTINRe.MatchString(b) {
		d["gtin"] = b
	}
	if in.Status == ListingPaused || in.Status == ListingArchived {
		d["status"] = "archived"
	}
	return d, nil
}

type mcBatchReq struct {
	Method string         `json:"method"`
	Data   map[string]any `json:"data"`
}

type mcItemMessage struct {
	Message string `json:"message"`
}

type mcValidation struct {
	RetailerID string          `json:"retailer_id"`
	Errors     []mcItemMessage `json:"errors"`
	Warnings   []mcItemMessage `json:"warnings"`
}

type mcBatchResp struct {
	Handles          []string       `json:"handles"`
	ValidationStatus []mcValidation `json:"validation_status"`
}

// batch sends one items_batch call (allowUpsert false for partial updates: an update of an unknown item must not
// create an item with stock fields only).
func (p *mcProvider) batch(ctx context.Context, reqs []mcBatchReq, allowUpsert bool) (mcBatchResp, error) {
	var out mcBatchResp
	err := p.c.call(ctx, http.MethodPost, url.PathEscape(p.catalog)+"/items_batch", nil,
		map[string]any{"item_type": "PRODUCT_ITEM", "allow_upsert": allowUpsert, "requests": reqs}, &out)
	return out, err
}

// MetaItemIssue is one item problem Meta reported (batch validation or processing), surfaced as a listing issue.
type MetaItemIssue struct {
	RetailerID string `json:"retailer_id"`
	Severity   string `json:"severity"` // error | warning
	Message    string `json:"message"`
	Line       int    `json:"line,omitempty"`
}

// MetaBatchStatus is check_batch_request_status for one handle.
type MetaBatchStatus struct {
	Handle      string          `json:"handle"`
	Status      string          `json:"status"` // dispatched | in_progress | finished | error
	ErrorsTotal int             `json:"errors_total_count"`
	Issues      []MetaItemIssue `json:"issues,omitempty"`
}

// Finished reports whether Meta is done with the batch.
func (s MetaBatchStatus) Finished() bool { return s.Status == "finished" || s.Status == "error" }

// BatchStatus polls one batch (connect can call it through a type assertion:
// p.(interface{ BatchStatus(ctx, handle) (commerce.MetaBatchStatus, error) })).
func (p *mcProvider) BatchStatus(ctx context.Context, handle string) (MetaBatchStatus, error) {
	var resp struct {
		Data []struct {
			Status      string `json:"status"`
			ErrorsTotal int    `json:"errors_total_count"`
			Errors      []struct {
				Line    int    `json:"line"`
				ID      string `json:"id"`
				Message string `json:"message"`
			} `json:"errors"`
			Warnings []struct {
				Line    int    `json:"line"`
				ID      string `json:"id"`
				Message string `json:"message"`
			} `json:"warnings"`
			Handle string `json:"handle"`
		} `json:"data"`
	}
	if err := p.c.call(ctx, http.MethodGet, url.PathEscape(p.catalog)+"/check_batch_request_status", url.Values{"handle": {handle}}, nil, &resp); err != nil {
		return MetaBatchStatus{}, err
	}
	out := MetaBatchStatus{Handle: handle}
	for _, d := range resp.Data {
		out.Status, out.ErrorsTotal = d.Status, out.ErrorsTotal+d.ErrorsTotal
		for _, e := range d.Errors {
			out.Issues = append(out.Issues, MetaItemIssue{RetailerID: e.ID, Severity: "error", Message: lvClean(e.Message, 300), Line: e.Line})
		}
		for _, w := range d.Warnings {
			out.Issues = append(out.Issues, MetaItemIssue{RetailerID: w.ID, Severity: "warning", Message: lvClean(w.Message, 300), Line: w.Line})
		}
	}
	return out, nil
}

func validationIssues(v []mcValidation) []MetaItemIssue {
	var out []MetaItemIssue
	for _, x := range v {
		for _, e := range x.Errors {
			out = append(out, MetaItemIssue{RetailerID: x.RetailerID, Severity: "error", Message: lvClean(e.Message, 300)})
		}
		for _, w := range x.Warnings {
			out = append(out, MetaItemIssue{RetailerID: x.RetailerID, Severity: "warning", Message: lvClean(w.Message, 300)})
		}
	}
	return out
}

func issueErrorsFor(issues []MetaItemIssue, rid string) []string {
	var out []string
	for _, is := range issues {
		if is.RetailerID == rid && is.Severity == "error" {
			out = append(out, is.Message)
		}
	}
	return out
}

// UpsertListing upserts one item per variant (UPDATE with allow_upsert), grouped by item_group_id. Items Meta
// refuses are reported: all refused → an error with Meta's messages; some refused → the listing without them.
// Processing is asynchronous: one status check right away; still in progress → the listing is a draft.
func (p *mcProvider) UpsertListing(ctx context.Context, in ListingInput) (Listing, error) {
	if err := in.Validate(); err != nil {
		return Listing{}, apperr.Invalid(err.Error())
	}
	link := strings.TrimSpace(in.CheckoutURL)
	if u, err := url.Parse(link); err != nil || u.Scheme != "https" || u.Host == "" {
		return Listing{}, apperr.Invalid("Meta needs the product's https checkout link (Shops send buyers to the seller's own checkout)")
	}
	if len(in.Variants) > mcBatchSize {
		return Listing{}, apperr.Invalid("too many variants for one Meta item group")
	}
	reqs := make([]mcBatchReq, 0, len(in.Variants))
	rids := make([]string, 0, len(in.Variants))
	for _, v := range in.Variants {
		vlink := link
		if u, err := url.Parse(strings.TrimSpace(v.CheckoutURL)); err == nil && u.Scheme == "https" && u.Host != "" {
			vlink = u.String() // the variant's own landing link (the buyer lands on the size they picked)
		}
		d, err := p.itemData(in, v, vlink)
		if err != nil {
			return Listing{}, err
		}
		reqs = append(reqs, mcBatchReq{Method: "UPDATE", Data: d})
		rids = append(rids, d["id"].(string))
	}
	resp, err := p.batch(ctx, reqs, true)
	if err != nil {
		return Listing{}, err
	}
	issues := validationIssues(resp.ValidationStatus)
	status := ListingDraft
	if len(resp.Handles) > 0 {
		if st, err := p.BatchStatus(ctx, resp.Handles[0]); err == nil {
			issues = append(issues, st.Issues...)
			if st.Finished() {
				status = ListingActive
			}
		} else if errors.Is(err, ErrUnauthorized) {
			return Listing{}, err
		}
	}
	out := Listing{Title: in.Title, Description: in.Description, Status: status, Images: in.Images, URL: link, UpdatedAt: p.c.http.now()}
	var kept []string
	var refused []string
	for i, v := range in.Variants {
		if errs := issueErrorsFor(issues, rids[i]); len(errs) > 0 {
			refused = append(refused, rids[i]+": "+strings.Join(errs, "; "))
			continue
		}
		kept = append(kept, rids[i])
		out.Variants = append(out.Variants, Variant{ExternalID: rids[i], SKU: v.SKU, Barcode: v.Barcode, Title: v.Title, Options: v.Options,
			Price: v.Price, CompareAt: v.CompareAt, Available: v.Quantity})
	}
	if len(kept) == 0 {
		return Listing{}, apperr.Unprocessable("meta_catalog_rejected", "Meta refused the product"+lvSuffix(strings.Join(refused, " | ")))
	}
	if in.Status == ListingPaused || in.Status == ListingArchived {
		out.Status = ListingPaused
	}
	out.ExternalID = strings.Join(kept, ",")
	return out, nil
}

// SetListingStatus archives (paused / archived) or re-activates every item of a listing.
func (p *mcProvider) SetListingStatus(ctx context.Context, externalListingID, status string) error {
	st := "active"
	if status == ListingPaused || status == ListingArchived {
		st = "archived"
	}
	var reqs []mcBatchReq
	for _, id := range strings.Split(externalListingID, ",") {
		if id = strings.TrimSpace(id); id != "" {
			reqs = append(reqs, mcBatchReq{Method: "UPDATE", Data: map[string]any{"id": id, "status": st}})
		}
	}
	if len(reqs) == 0 {
		return ErrNotFound
	}
	resp, err := p.batch(ctx, reqs, false)
	if err != nil {
		return err
	}
	if issues := validationIssues(resp.ValidationStatus); len(issues) > 0 {
		for _, is := range issues {
			if is.Severity == "error" {
				return apperr.Unprocessable("channel_rejected", "Meta rejected the status change"+lvSuffix(is.RetailerID+": "+is.Message))
			}
		}
	}
	return nil
}

// SetInventory sets quantity_to_sell_on_facebook and availability per item (one items_batch call per 1,000
// updates). An item Meta does not know is a permanent failure for that variant.
func (p *mcProvider) SetInventory(ctx context.Context, updates []InventoryUpdate) ([]InventoryResult, error) {
	out := make([]InventoryResult, 0, len(updates))
	for start := 0; start < len(updates); start += mcBatchSize {
		chunk := updates[start:min(start+mcBatchSize, len(updates))]
		var reqs []mcBatchReq
		idx := map[string][]int{}
		base := len(out)
		for i, u := range chunk {
			id := strings.TrimSpace(u.ExternalVariantID)
			q := max(u.Available, 0)
			out = append(out, InventoryResult{ExternalVariantID: u.ExternalVariantID, Available: q})
			if id == "" {
				out[base+i].Error, out[base+i].Permanent = "no Meta retailer id", true
				continue
			}
			idx[id] = append(idx[id], base+i)
			reqs = append(reqs, mcBatchReq{Method: "UPDATE", Data: map[string]any{"id": id, "quantity_to_sell_on_facebook": q,
				"availability": mcAvailability(&q)}})
		}
		if len(reqs) == 0 {
			continue
		}
		resp, err := p.batch(ctx, reqs, false)
		if err != nil {
			return nil, err
		}
		for _, is := range validationIssues(resp.ValidationStatus) {
			if is.Severity != "error" {
				continue
			}
			for _, i := range idx[is.RetailerID] {
				out[i].Error, out[i].Permanent = is.Message, true
			}
		}
	}
	return out, nil
}

// ListListings pages the catalog's items (GET /{catalog-id}/products), grouping the variants of an item group
// within the page; a listing's external id is its retailer ids joined by commas.
func (p *mcProvider) ListListings(ctx context.Context, q ListingQuery) (Page[Listing], error) {
	params := url.Values{"fields": {"id,retailer_id,retailer_product_group_id,name,description,availability,price,sale_price,currency,url,image_url,additional_image_urls,inventory,color,size,gtin,visibility"},
		"limit": {strconv.Itoa(lvLimit(q.Limit, 100, 500))}}
	if q.Cursor != "" {
		params.Set("after", string(q.Cursor))
	}
	var resp struct {
		Data []struct {
			ID           string   `json:"id"`
			RetailerID   string   `json:"retailer_id"`
			Group        string   `json:"retailer_product_group_id"`
			Name         string   `json:"name"`
			Description  string   `json:"description"`
			Availability string   `json:"availability"`
			Price        string   `json:"price"`
			SalePrice    string   `json:"sale_price"`
			Currency     string   `json:"currency"`
			URL          string   `json:"url"`
			ImageURL     string   `json:"image_url"`
			MoreImages   []string `json:"additional_image_urls"`
			Inventory    *int64   `json:"inventory"`
			Color        string   `json:"color"`
			Size         string   `json:"size"`
			GTIN         string   `json:"gtin"`
			Visibility   string   `json:"visibility"`
		} `json:"data"`
		Paging struct {
			Cursors struct {
				After string `json:"after"`
			} `json:"cursors"`
			Next string `json:"next"`
		} `json:"paging"`
	}
	if err := p.c.call(ctx, http.MethodGet, url.PathEscape(p.catalog)+"/products", params, nil, &resp); err != nil {
		return Page[Listing]{}, err
	}
	out := Page[Listing]{Next: q.Cursor}
	idx := map[string]int{}
	for _, it := range resp.Data {
		rid := cmp.Or(it.RetailerID, it.ID)
		v := Variant{ExternalID: rid, SKU: it.RetailerID, Barcode: it.GTIN, Price: mcParsePrice(it.Price, it.Currency), Available: it.Inventory}
		if it.SalePrice != "" {
			if sp := mcParsePrice(it.SalePrice, it.Currency); sp.Minor > 0 && sp.Minor < v.Price.Minor {
				compare := v.Price
				v.Price, v.CompareAt = sp, &compare
			}
		}
		opts := map[string]string{}
		if it.Color != "" {
			opts["color"] = it.Color
		}
		if it.Size != "" {
			opts["size"] = it.Size
		}
		if len(opts) > 0 {
			v.Options = opts
		}
		status := ListingActive
		if it.Visibility == "staging" || it.Availability == "out of stock" {
			status = ListingPaused
		}
		key := it.Group
		if key == "" {
			key = "\x00" + rid
		}
		if i, ok := idx[key]; ok {
			l := &out.Items[i]
			l.ExternalID += "," + rid
			l.Variants = append(l.Variants, v)
			if status == ListingActive {
				l.Status = ListingActive
			}
			continue
		}
		l := Listing{ExternalID: rid, Title: lvClean(it.Name, 200), Description: lvClean(it.Description, 5000), Status: status, URL: it.URL,
			Variants: []Variant{v}}
		if it.ImageURL != "" {
			l.Images = append(l.Images, Image{URL: it.ImageURL})
		}
		for _, im := range it.MoreImages {
			l.Images = append(l.Images, Image{URL: im})
		}
		idx[key] = len(out.Items)
		out.Items = append(out.Items, l)
	}
	if resp.Paging.Next != "" && resp.Paging.Cursors.After != "" {
		out.Next, out.HasMore = Cursor(resp.Paging.Cursors.After), true
	}
	return out, nil
}

// --- product sets ------------------------------------------------------------------------------------------------

// MetaProductSet is a product set (a collection Shops and ads show).
type MetaProductSet struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	RetailerIDs []string `json:"retailer_ids"`
}

// UpsertProductSet creates a product set (existingID "") or replaces its filter; the filter matches retailer ids
// ({"retailer_id": {"is_any": [...]}}). connect can call it through a type assertion.
func (p *mcProvider) UpsertProductSet(ctx context.Context, existingID, name string, retailerIDs []string) (MetaProductSet, error) {
	name = lvClean(name, 100)
	ids := make([]string, 0, len(retailerIDs))
	seen := map[string]bool{}
	for _, r := range retailerIDs {
		if r = strings.TrimSpace(r); r != "" && !seen[r] {
			seen[r] = true
			ids = append(ids, r)
		}
	}
	sort.Strings(ids)
	if name == "" || len(ids) == 0 {
		return MetaProductSet{}, apperr.Invalid("a product set needs a name and at least one product")
	}
	filter, _ := json.Marshal(map[string]any{"retailer_id": map[string]any{"is_any": ids}})
	body := map[string]any{"name": name, "filter": string(filter)}
	var got struct {
		ID      string `json:"id"`
		Success *bool  `json:"success"`
	}
	path := url.PathEscape(p.catalog) + "/product_sets"
	if existingID = strings.TrimSpace(existingID); existingID != "" {
		if !metaIDRe.MatchString(existingID) {
			return MetaProductSet{}, apperr.Invalid("invalid product set id")
		}
		path = url.PathEscape(existingID)
	}
	if err := p.c.call(ctx, http.MethodPost, path, nil, body, &got); err != nil {
		return MetaProductSet{}, err
	}
	id := cmp.Or(got.ID, existingID)
	if id == "" {
		return MetaProductSet{}, apperr.Unprocessable("channel_bad_response", "Meta returned no product set id")
	}
	return MetaProductSet{ID: id, Name: name, RetailerIDs: ids}, nil
}
