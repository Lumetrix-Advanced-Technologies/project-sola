package commerce

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Amazon listings (Listings Items API 2021-08-01) and stock (merchant-fulfilled quantity through
// fulfillment_availability; FBA stock read through the FBA Inventory API v1). See amazon.go.
//
// owletly never creates a new Amazon catalog item (that needs the full product-type schema and brand approval):
// it lists an OFFER on an existing ASIN, matched by the variant's GTIN (barcode) or an ASIN the owner gives in
// the variant options ("asin"). Each variant is its own seller SKU on Amazon; a multi-variant listing's external
// id is its SKUs joined by commas.

// amzProductType is the product type of offer-only submissions and offer patches (the Listings Items API accepts
// the generic PRODUCT type for offer attributes on an existing ASIN).
const amzProductType = "PRODUCT"

type amzListingItem struct {
	SKU       string `json:"sku"`
	Summaries []struct {
		MarketplaceID   string   `json:"marketplaceId"`
		ASIN            string   `json:"asin"`
		ProductType     string   `json:"productType"`
		Status          []string `json:"status"`
		FnSku           string   `json:"fnSku"`
		ItemName        string   `json:"itemName"`
		LastUpdatedDate string   `json:"lastUpdatedDate"`
		MainImage       *struct {
			Link string `json:"link"`
		} `json:"mainImage"`
	} `json:"summaries"`
	Offers []struct {
		MarketplaceID string   `json:"marketplaceId"`
		OfferType     string   `json:"offerType"`
		Price         amzMoney `json:"price"`
	} `json:"offers"`
	FulfillmentAvailability []struct {
		FulfillmentChannelCode string `json:"fulfillmentChannelCode"`
		Quantity               *int64 `json:"quantity"`
	} `json:"fulfillmentAvailability"`
}

func (p *amzProvider) mapListing(it amzListingItem) Listing {
	l := Listing{ExternalID: it.SKU, Status: ListingDraft}
	v := Variant{ExternalID: it.SKU, SKU: it.SKU}
	for _, s := range it.Summaries {
		if s.MarketplaceID != "" && s.MarketplaceID != p.primary.ID && len(it.Summaries) > 1 {
			continue
		}
		l.Title = lvClean(s.ItemName, 300)
		v.InventoryItemID = s.FnSku
		buyable, discoverable := false, false
		for _, st := range s.Status {
			switch strings.ToUpper(st) {
			case "BUYABLE":
				buyable = true
			case "DISCOVERABLE":
				discoverable = true
			}
		}
		switch {
		case buyable:
			l.Status = ListingActive
		case discoverable:
			l.Status = ListingPaused // visible but not purchasable (no quantity / no offer)
		}
		if s.MainImage != nil && s.MainImage.Link != "" {
			l.Images = []Image{{URL: s.MainImage.Link}}
		}
		if s.ASIN != "" {
			domain := p.primary.Domain
			if mp, ok := amzMarketplaceFor(s.MarketplaceID); ok {
				domain = mp.Domain
			}
			if domain != "" {
				l.URL = "https://www." + domain + "/dp/" + s.ASIN
			}
		}
		l.UpdatedAt = lvTime(s.LastUpdatedDate)
		break
	}
	cur := p.primary.Currency
	for _, o := range it.Offers {
		if o.MarketplaceID == p.primary.ID || len(it.Offers) == 1 {
			if o.Price.CurrencyCode != "" {
				cur = o.Price.CurrencyCode
			}
			v.Price = money.New(o.Price.minor(cur), cur)
			break
		}
	}
	if v.Price.Currency == "" {
		v.Price = money.New(0, cur)
	}
	merchant, amazon := false, false
	for _, fa := range it.FulfillmentAvailability {
		if strings.EqualFold(fa.FulfillmentChannelCode, "DEFAULT") {
			merchant = true
			if fa.Quantity != nil {
				q := *fa.Quantity
				v.Available = &q
			}
		} else if fa.FulfillmentChannelCode != "" {
			amazon = true // AMAZON_NA, AMAZON_EU, ...: FBA
		}
	}
	v.ChannelHeld = amazon && !merchant // Amazon holds the stock (FBA): connect never pushes a quantity to it
	l.Variants = []Variant{v}
	if l.Title == "" {
		l.Title = it.SKU
	}
	return l
}

// ListListings pages the seller's listings in the primary marketplace (searchListingsItems, 20 per page).
func (p *amzProvider) ListListings(ctx context.Context, q ListingQuery) (Page[Listing], error) {
	params := url.Values{"marketplaceIds": {p.primary.ID}, "includedData": {"summaries,offers,fulfillmentAvailability"},
		"pageSize": {strconv.Itoa(lvLimit(q.Limit, 20, 20))}}
	if q.Cursor != "" {
		params.Set("pageToken", string(q.Cursor))
	}
	if q.UpdatedSince != nil {
		params.Set("lastUpdatedAfter", q.UpdatedSince.UTC().Format(time.RFC3339))
	}
	var resp struct {
		Items      []amzListingItem `json:"items"`
		Pagination *struct {
			NextToken string `json:"nextToken"`
		} `json:"pagination"`
	}
	if err := p.call(ctx, http.MethodGet, "/listings/"+amzListingsVersion+"/items/"+url.PathEscape(p.sellerID), params, nil, &resp); err != nil {
		return Page[Listing]{}, err
	}
	out := Page[Listing]{Items: make([]Listing, 0, len(resp.Items)), Next: q.Cursor}
	for _, it := range resp.Items {
		out.Items = append(out.Items, p.mapListing(it))
	}
	if resp.Pagination != nil && resp.Pagination.NextToken != "" {
		out.Next, out.HasMore = Cursor(resp.Pagination.NextToken), true
	}
	return out, nil
}

// amzSubmission is the Listings Items submission response.
type amzSubmission struct {
	SKU          string `json:"sku"`
	Status       string `json:"status"`
	SubmissionID string `json:"submissionId"`
	Issues       []struct {
		Code     string `json:"code"`
		Message  string `json:"message"`
		Severity string `json:"severity"`
	} `json:"issues"`
}

// err turns an INVALID submission (or ERROR issues) into an owner-facing error.
func (s amzSubmission) err() error {
	msg := ""
	for _, is := range s.Issues {
		if strings.EqualFold(is.Severity, "ERROR") {
			msg = is.Message
			break
		}
	}
	if strings.EqualFold(s.Status, "INVALID") || msg != "" {
		if msg == "" {
			msg = "Amazon refused the listing"
		}
		return apperr.Unprocessable("listing_invalid", "Amazon: "+lvClean(msg, 300))
	}
	return nil
}

// amzNumber renders minor units as a JSON number for Amazon attribute values (exact decimal, no float).
func amzNumber(minor int64, cur string) json.Number { return json.Number(lvDecimal(minor, cur)) }

func (p *amzProvider) offerAttrs(v VariantInput, cur string) map[string]any {
	price := map[string]any{"schedule": []any{map[string]any{"value_with_tax": amzNumber(v.Price.Minor, cur)}}}
	attrs := map[string]any{
		"purchasable_offer": []any{map[string]any{"marketplace_id": p.primary.ID, "currency": cur, "our_price": []any{price}}},
	}
	if v.Quantity != nil {
		attrs["fulfillment_availability"] = []any{map[string]any{"fulfillment_channel_code": "DEFAULT", "quantity": max(*v.Quantity, 0)}}
	}
	return attrs
}

// UpsertListing creates offer-only listings (one seller SKU per variant) or patches the price (and quantity) of
// existing ones. A variant without an ExternalID is created with PUT; one with an ExternalID is patched.
func (p *amzProvider) UpsertListing(ctx context.Context, in ListingInput) (Listing, error) {
	if err := in.Validate(); err != nil {
		return Listing{}, apperr.Invalid(err.Error())
	}
	cur := p.primary.Currency
	out := Listing{Title: in.Title, Description: in.Description, Status: ListingActive, Images: in.Images, UpdatedAt: p.http.now()}
	var skus []string
	for _, v := range in.Variants {
		if v.Price.Currency != "" && cur != "" && !strings.EqualFold(v.Price.Currency, cur) {
			return Listing{}, apperr.Unprocessable("currency_mismatch", "Amazon "+p.primary.Country+" sells in "+cur+", the price is in "+v.Price.Currency)
		}
		sku := strings.TrimSpace(v.ExternalID)
		create := sku == ""
		if create {
			sku = strings.TrimSpace(v.SKU)
		}
		if sku == "" || strings.Contains(sku, ",") {
			return Listing{}, apperr.Invalid("Amazon needs a seller SKU without commas for every variant")
		}
		params := url.Values{"marketplaceIds": {p.primary.ID}, "includedData": {"issues"}}
		var sub amzSubmission
		if create {
			attrs := p.offerAttrs(v, cur)
			attrs["condition_type"] = []any{map[string]any{"value": "new_new", "marketplace_id": p.primary.ID}}
			switch asin, gtin := strings.TrimSpace(v.Options["asin"]), strings.TrimSpace(v.Barcode); {
			case asin != "":
				attrs["merchant_suggested_asin"] = []any{map[string]any{"value": asin, "marketplace_id": p.primary.ID}}
			case gtin != "":
				attrs["externally_assigned_product_identifier"] = []any{map[string]any{"type": amzGTINType(gtin), "value": gtin,
					"marketplace_id": p.primary.ID}}
			default:
				return Listing{}, apperr.Unprocessable("amazon_needs_asin",
					"Amazon lists offers on existing products: give the variant its barcode (GTIN/EAN/UPC) or its ASIN")
			}
			body := map[string]any{"productType": amzProductType, "requirements": "LISTING_OFFER_ONLY", "attributes": attrs}
			if err := p.call(ctx, http.MethodPut, "/listings/"+amzListingsVersion+"/items/"+url.PathEscape(p.sellerID)+"/"+url.PathEscape(sku),
				params, body, &sub); err != nil {
				return Listing{}, err
			}
		} else {
			attrs := p.offerAttrs(v, cur)
			if _, ok := attrs["fulfillment_availability"]; ok {
				afn, err := p.amzIsAFN(ctx, sku)
				if err != nil {
					return Listing{}, err
				}
				if afn {
					delete(attrs, "fulfillment_availability") // FBA: Amazon's stock, never converted to merchant-fulfilled
				}
			}
			keys := make([]string, 0, len(attrs))
			for k := range attrs {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			patches := make([]any, 0, len(keys))
			for _, k := range keys {
				patches = append(patches, map[string]any{"op": "replace", "path": "/attributes/" + k, "value": attrs[k]})
			}
			body := map[string]any{"productType": amzProductType, "patches": patches}
			if err := p.call(ctx, http.MethodPatch, "/listings/"+amzListingsVersion+"/items/"+url.PathEscape(p.sellerID)+"/"+url.PathEscape(sku),
				params, body, &sub); err != nil {
				return Listing{}, err
			}
		}
		if err := sub.err(); err != nil {
			return Listing{}, err
		}
		skus = append(skus, sku)
		out.Variants = append(out.Variants, Variant{ExternalID: sku, SKU: sku, Barcode: v.Barcode, Title: v.Title, Options: v.Options,
			Price: money.New(v.Price.Minor, cur), Available: v.Quantity})
	}
	out.ExternalID = strings.Join(skus, ",")
	if in.Status == ListingPaused {
		if err := p.SetListingStatus(ctx, out.ExternalID, ListingPaused); err != nil {
			return Listing{}, err
		}
		out.Status = ListingPaused
	}
	return out, nil
}

// amzGTINType names a barcode for externally_assigned_product_identifier (12 digits UPC, 13 EAN, 14 GTIN).
func amzGTINType(code string) string {
	switch len(code) {
	case 12:
		return "upc"
	case 13:
		return "ean"
	default:
		return "gtin"
	}
}

// SetListingStatus pauses a listing by setting its merchant-fulfilled quantity to 0 on every SKU (Amazon has no
// pause switch for an offer; FBA SKUs are left to Amazon). Re-activating is the next inventory push (connect marks
// the links dirty).
func (p *amzProvider) SetListingStatus(ctx context.Context, externalListingID, status string) error {
	if status != ListingPaused {
		return nil
	}
	for _, sku := range strings.Split(externalListingID, ",") {
		if sku = strings.TrimSpace(sku); sku == "" {
			continue
		}
		if _, err := p.patchQuantity(ctx, sku, 0); err != nil {
			return err
		}
	}
	return nil
}

// amzIsAFN reports whether Amazon fulfils the SKU (FBA): its fulfillment availability names an Amazon channel
// (AMAZON_NA, AMAZON_EU, …) and no DEFAULT (merchant) channel. Writing a DEFAULT quantity to such a SKU would turn
// the FBA offer into a merchant-fulfilled one, so owletly never does.
func (p *amzProvider) amzIsAFN(ctx context.Context, sku string) (bool, error) {
	var it amzListingItem
	if err := p.call(ctx, http.MethodGet, "/listings/"+amzListingsVersion+"/items/"+url.PathEscape(p.sellerID)+"/"+url.PathEscape(sku),
		url.Values{"marketplaceIds": {p.primary.ID}, "includedData": {"fulfillmentAvailability"}}, nil, &it); err != nil {
		return false, err
	}
	afn, mfn := false, false
	for _, fa := range it.FulfillmentAvailability {
		if strings.EqualFold(fa.FulfillmentChannelCode, "DEFAULT") {
			mfn = true
		} else if fa.FulfillmentChannelCode != "" {
			afn = true
		}
	}
	return afn && !mfn, nil
}

// patchQuantity sets the merchant-fulfilled quantity of a SKU; an FBA SKU is left alone (Amazon holds that stock)
// and reported as such (held = true).
func (p *amzProvider) patchQuantity(ctx context.Context, sku string, qty int64) (held bool, err error) {
	if afn, err := p.amzIsAFN(ctx, sku); err != nil || afn {
		return afn && err == nil, err
	}
	body := map[string]any{"productType": amzProductType, "patches": []any{map[string]any{"op": "replace",
		"path": "/attributes/fulfillment_availability", "value": []any{map[string]any{"fulfillment_channel_code": "DEFAULT", "quantity": qty}}}}}
	var sub amzSubmission
	if err := p.call(ctx, http.MethodPatch, "/listings/"+amzListingsVersion+"/items/"+url.PathEscape(p.sellerID)+"/"+url.PathEscape(sku),
		url.Values{"marketplaceIds": {p.primary.ID}, "includedData": {"issues"}}, body, &sub); err != nil {
		return false, err
	}
	return false, sub.err()
}

// SetInventory sets the merchant-fulfilled quantity of each SKU (a listing read, then one PATCH per SKU; 5
// requests/s each). FBA SKUs are not written: they are reported with ChannelHeld (Amazon holds that stock; connect
// marks the link and stops pushing to it). A throttled call stops the batch with *RateLimitError (connect
// retries the job; the links stay dirty).
func (p *amzProvider) SetInventory(ctx context.Context, updates []InventoryUpdate) ([]InventoryResult, error) {
	out := make([]InventoryResult, 0, len(updates))
	for _, u := range updates {
		sku := strings.TrimSpace(u.ExternalVariantID)
		res := InventoryResult{ExternalVariantID: u.ExternalVariantID, Available: max(u.Available, 0)}
		if sku == "" {
			res.Error, res.Permanent = "no seller SKU", true
			out = append(out, res)
			continue
		}
		held, err := p.patchQuantity(ctx, sku, res.Available)
		res.ChannelHeld = held
		if err != nil {
			if IsRetryable(err) || ctx.Err() != nil {
				return nil, err
			}
			if apperr.HasCode(err, ErrUnauthorized.Code) {
				return nil, err
			}
			res.Error = apperr.From(err).Message
			res.Permanent = apperr.IsNotFound(err) || apperr.HasCode(err, "listing_invalid")
		}
		out = append(out, res)
	}
	return out, nil
}

// GetInventory reads FBA stock (fulfillable units) for seller SKUs in the primary marketplace, 50 SKUs per call.
func (p *amzProvider) GetInventory(ctx context.Context, skus []string) ([]InventoryLevel, error) {
	var out []InventoryLevel
	for start := 0; start < len(skus); start += 50 {
		end := min(start+50, len(skus))
		token := ""
		for page := 0; page < 20; page++ {
			params := url.Values{"details": {"true"}, "granularityType": {"Marketplace"}, "granularityId": {p.primary.ID},
				"marketplaceIds": {p.primary.ID}, "sellerSkus": {strings.Join(skus[start:end], ",")}}
			if token != "" {
				params.Set("nextToken", token)
			}
			var resp struct {
				Payload struct {
					InventorySummaries []struct {
						SellerSku        string `json:"sellerSku"`
						FnSku            string `json:"fnSku"`
						TotalQuantity    *int64 `json:"totalQuantity"`
						LastUpdatedTime  string `json:"lastUpdatedTime"`
						InventoryDetails *struct {
							FulfillableQuantity *int64 `json:"fulfillableQuantity"`
						} `json:"inventoryDetails"`
					} `json:"inventorySummaries"`
				} `json:"payload"`
				Pagination *struct {
					NextToken string `json:"nextToken"`
				} `json:"pagination"`
			}
			if err := p.call(ctx, http.MethodGet, "/fba/inventory/v1/summaries", params, nil, &resp); err != nil {
				return nil, err
			}
			for _, s := range resp.Payload.InventorySummaries {
				var q int64
				switch {
				case s.InventoryDetails != nil && s.InventoryDetails.FulfillableQuantity != nil:
					q = *s.InventoryDetails.FulfillableQuantity
				case s.TotalQuantity != nil:
					q = *s.TotalQuantity
				}
				at := lvTime(s.LastUpdatedTime)
				if at.IsZero() {
					at = p.http.now()
				}
				out = append(out, InventoryLevel{ExternalVariantID: s.SellerSku, LocationID: "FBA:" + p.primary.ID, Available: max(q, 0), UpdatedAt: at})
			}
			if resp.Pagination == nil || resp.Pagination.NextToken == "" {
				break
			}
			token = resp.Pagination.NextToken
		}
	}
	return out, nil
}
