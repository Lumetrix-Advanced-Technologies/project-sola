package commerce

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// --- catalog ----------------------------------------------------------------------------------------------------

type darazSku struct {
	SkuID        flexString `json:"SkuId"`
	SellerSku    string     `json:"SellerSku"`
	ShopSku      string     `json:"ShopSku"`
	Status       string     `json:"Status"`
	Quantity     *int64     `json:"quantity"`
	Available    *int64     `json:"Available"`
	Price        flexString `json:"price"`
	SpecialPrice flexString `json:"special_price"`
	URL          string     `json:"Url"`
	Barcode      string     `json:"barcode_ean"`
	ColorFamily  string     `json:"color_family"`
	Size         string     `json:"size"`
}

type darazProduct struct {
	ItemID      flexString      `json:"item_id"`
	Status      string          `json:"status"`
	UpdatedTime flexString      `json:"updated_time"`
	Images      json.RawMessage `json:"images"`
	Attributes  struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"attributes"`
	Skus []darazSku `json:"skus"`
}

// darazImages accepts ["url", ...] and "[\"url\", ...]" (GetProductItem returns the list as a JSON string).
func darazImages(raw json.RawMessage) []Image {
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			_ = json.Unmarshal([]byte(s), &list)
		}
	}
	var out []Image
	for _, u := range list {
		if u = strings.TrimSpace(u); u != "" {
			out = append(out, Image{URL: u})
		}
	}
	return out
}

func darazListingStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "active", "live":
		return ListingActive
	case "deleted":
		return ListingArchived
	case "pending", "rejected":
		return ListingDraft
	}
	return ListingPaused // inactive, sold-out, suspended
}

// darazVariantID is "<item_id>:<sku_id>" (UpdatePriceQuantity wants both).
func darazVariantID(itemID, skuID string) string {
	itemID, skuID = strings.TrimSpace(itemID), strings.TrimSpace(skuID)
	if itemID == "" {
		return skuID
	}
	return itemID + ":" + skuID
}

func (p *darazProvider) listing(d darazProduct) Listing {
	cur := p.venture.currency
	l := Listing{ExternalID: d.ItemID.String(), Title: d.Attributes.Name, Description: d.Attributes.Description,
		Status: darazListingStatus(d.Status), Images: darazImages(d.Images), UpdatedAt: p.darazTime(d.UpdatedTime.String())}
	for _, s := range d.Skus {
		price := mustMinor(s.Price.String(), cur)
		v := Variant{ExternalID: darazVariantID(d.ItemID.String(), s.SkuID.String()), InventoryItemID: d.ItemID.String(), SKU: s.SellerSku,
			Barcode: s.Barcode, Title: s.ShopSku, Price: price}
		if sp := mustMinor(s.SpecialPrice.String(), cur); sp.Minor > 0 && sp.Minor < price.Minor {
			c := price
			v.Price, v.CompareAt = sp, &c
		}
		if s.Quantity != nil {
			v.Available = s.Quantity
		} else if s.Available != nil {
			v.Available = s.Available
		}
		if s.ColorFamily != "" || s.Size != "" {
			v.Options = map[string]string{}
			if s.ColorFamily != "" {
				v.Options["color_family"] = s.ColorFamily
			}
			if s.Size != "" {
				v.Options["size"] = s.Size
			}
		}
		if l.URL == "" {
			l.URL = s.URL
		}
		l.Variants = append(l.Variants, v)
	}
	return l
}

// ListListings pages through products (GetProducts, filter=all, offset paging).
func (p *darazProvider) ListListings(ctx context.Context, q ListingQuery) (Page[Listing], error) {
	limit := q.Limit
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	offset, _ := strconv.Atoi(string(q.Cursor))
	params := map[string]string{"filter": "all", "limit": strconv.Itoa(limit), "offset": strconv.Itoa(max(offset, 0))}
	if q.UpdatedSince != nil {
		params["update_after"] = darazISO(*q.UpdatedSince)
	}
	var d struct {
		TotalProducts flexString     `json:"total_products"`
		Products      []darazProduct `json:"products"`
	}
	if err := p.get(ctx, "/products/get", params, &d); err != nil {
		return Page[Listing]{}, err
	}
	out := Page[Listing]{Next: q.Cursor}
	for _, pr := range d.Products {
		out.Items = append(out.Items, p.listing(pr))
	}
	next := offset + len(d.Products)
	total, _ := strconv.Atoi(d.TotalProducts.String())
	if len(d.Products) > 0 && (next < total || (total == 0 && len(d.Products) == limit)) {
		out.HasMore = true
	}
	out.Next = Cursor(strconv.Itoa(next))
	return out, nil
}

func (p *darazProvider) productItem(ctx context.Context, itemID, sellerSKU string) (darazProduct, error) {
	params := map[string]string{}
	if itemID != "" {
		params["item_id"] = itemID
	} else {
		params["seller_sku"] = sellerSKU
	}
	var d darazProduct
	if err := p.get(ctx, "/product/item/get", params, &d); err != nil {
		return darazProduct{}, err
	}
	if d.ItemID == "" {
		return darazProduct{}, ErrNotFound.WithMessage("the Daraz product does not exist")
	}
	return d, nil
}

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// post sends a write call and returns its envelope.
func (p *darazProvider) post(ctx context.Context, apiPath string, params map[string]string) (darazEnvelope, error) {
	return p.c.call(ctx, http.MethodPost, apiPath, params, true)
}

// UpsertListing updates an existing Daraz product (title, description, prices; quantities through
// UpdatePriceQuantity). A product that does not exist on Daraz yet is created (/product/create) when the input
// names its Daraz category (ListingInput.Category) — with brand and category attributes from ListingInput.Attributes
// and SKU attributes (package dimensions, sale properties) from VariantInput.Attributes, images migrated to Daraz
// first (/image/migrate). Without a category it answers daraz_category_required (create it in Seller Center, or set
// the category). A retried publish finds the product by seller SKU.
func (p *darazProvider) UpsertListing(ctx context.Context, in ListingInput) (Listing, error) {
	if err := in.Validate(); err != nil {
		return Listing{}, unprocessable("invalid_listing", err.Error())
	}
	itemID, _, _ := strings.Cut(strings.TrimSpace(in.ExternalID), ":")
	var cur darazProduct
	var err error
	if itemID != "" {
		cur, err = p.productItem(ctx, itemID, "")
	} else {
		for _, v := range in.Variants {
			if strings.TrimSpace(v.SKU) == "" {
				continue
			}
			if cur, err = p.productItem(ctx, "", strings.TrimSpace(v.SKU)); err == nil || !apperr.IsNotFound(err) {
				break
			}
		}
		if err == nil && cur.ItemID == "" {
			err = ErrNotFound
		}
	}
	if err != nil {
		if apperr.IsNotFound(err) {
			if strings.TrimSpace(in.Category) != "" {
				return p.createProduct(ctx, in)
			}
			return Listing{}, apperr.Unprocessable("daraz_category_required",
				"set the product's Daraz category (and brand) to create it, or create it in Daraz Seller Center first; Owletly then links it by seller SKU")
		}
		return Listing{}, err
	}
	bySKU := map[string]darazSku{}
	for _, s := range cur.Skus {
		bySKU[s.SellerSku] = s
	}
	var skus strings.Builder
	var qty []InventoryUpdate
	for _, v := range in.Variants {
		if v.Price.Currency != "" && !strings.EqualFold(v.Price.Currency, p.venture.currency) {
			return Listing{}, unprocessable("currency_mismatch", "Daraz "+p.region+" sells in "+p.venture.currency+", the price is in "+v.Price.Currency)
		}
		s, ok := bySKU[strings.TrimSpace(v.SKU)]
		if !ok && v.ExternalID != "" {
			_, sid, _ := strings.Cut(v.ExternalID, ":")
			for _, x := range cur.Skus {
				if x.SkuID.String() == sid {
					s, ok = x, true
				}
			}
		}
		if !ok {
			return Listing{}, apperr.Unprocessable("daraz_variation_missing",
				"add the variation "+platformMessage(v.SKU)+" in Daraz Seller Center first (Daraz needs its sale properties)")
		}
		price := v.Price
		fmt.Fprintf(&skus, "<Sku><SkuId>%s</SkuId><SellerSku>%s</SellerSku>", xmlText(s.SkuID.String()), xmlText(s.SellerSku))
		if v.CompareAt != nil && v.CompareAt.Minor > price.Minor {
			fmt.Fprintf(&skus, "<price>%s</price><special_price>%s</special_price>", minorDecimal(*v.CompareAt), minorDecimal(price))
		} else {
			fmt.Fprintf(&skus, "<price>%s</price>", minorDecimal(price))
		}
		skus.WriteString("</Sku>")
		if v.Quantity != nil {
			qty = append(qty, InventoryUpdate{ExternalVariantID: darazVariantID(cur.ItemID.String(), s.SkuID.String()), Available: max(*v.Quantity, 0)})
		}
	}
	attrs := "<name>" + xmlText(strings.TrimSpace(in.Title)) + "</name>"
	if strings.TrimSpace(in.Description) != "" {
		attrs += "<description>" + xmlText(in.Description) + "</description>"
	}
	payload := `<?xml version="1.0" encoding="UTF-8"?><Request><Product><ItemId>` + xmlText(cur.ItemID.String()) + `</ItemId><Attributes>` +
		attrs + `</Attributes><Skus>` + skus.String() + `</Skus></Product></Request>`
	if _, err := p.post(ctx, "/product/update", map[string]string{"payload": payload}); err != nil {
		return Listing{}, err
	}
	if len(qty) > 0 {
		res, err := p.SetInventory(ctx, qty)
		if err != nil {
			return Listing{}, err
		}
		for _, r := range res {
			if r.Error != "" {
				return Listing{}, unprocessable("daraz_inventory_refused", "Daraz refused the quantity: "+r.Error)
			}
		}
	}
	fresh, err := p.productItem(ctx, cur.ItemID.String(), "")
	if err != nil {
		return Listing{}, err
	}
	return p.listing(fresh), nil
}

// darazAttrKeyRe: Daraz attribute names (category attributes and SKU attributes are snake_case identifiers).
var darazAttrKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)

// darazCategoryRe: Daraz category ids are numeric.
var darazCategoryRe = regexp.MustCompile(`^[0-9]{1,12}$`)

// darazAttrXML renders attributes as <key>value</key> in a stable order (unknown-looking keys are dropped).
func darazAttrXML(b *strings.Builder, attrs map[string]string, skip ...string) {
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		if darazAttrKeyRe.MatchString(k) && !containsString(skip, k) && strings.TrimSpace(attrs[k]) != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(b, "<%s>%s</%s>", k, xmlText(strings.TrimSpace(attrs[k])), k)
	}
}

// migrateImage copies a public image into Daraz's image space (/image/migrate) and returns the Daraz URL.
func (p *darazProvider) migrateImage(ctx context.Context, src string) (string, error) {
	payload := `<?xml version="1.0" encoding="UTF-8" ?><Request><Image><Url>` + xmlText(src) + `</Url></Image></Request>`
	env, err := p.post(ctx, "/image/migrate", map[string]string{"payload": payload})
	if err != nil {
		return "", err
	}
	var d struct {
		Image struct {
			URL      string `json:"url"`
			HashCode string `json:"hash_code"`
		} `json:"image"`
	}
	if err := json.Unmarshal(orRaw(env.Data, env.Result), &d); err != nil || d.Image.URL == "" {
		return "", unprocessable("daraz_image_refused", "Daraz did not accept the product image")
	}
	return d.Image.URL, nil
}

func orRaw(a, b json.RawMessage) json.RawMessage {
	if len(a) > 0 && string(a) != "null" {
		return a
	}
	return b
}

// createProduct creates a Daraz product in ListingInput.Category (CreateProduct XML payload: PrimaryCategory,
// Images, Attributes {name, description, brand, …}, Skus {SellerSku, quantity, price, package_*, sale props}).
func (p *darazProvider) createProduct(ctx context.Context, in ListingInput) (Listing, error) {
	cat := strings.TrimSpace(in.Category)
	if !darazCategoryRe.MatchString(cat) {
		return Listing{}, unprocessable("daraz_category_invalid", "the Daraz category must be a numeric category id")
	}
	var imgs []string
	for _, im := range in.Images {
		if len(imgs) >= 8 {
			break
		}
		if !strings.HasPrefix(im.URL, "https://") {
			continue
		}
		u, err := p.migrateImage(ctx, im.URL)
		if err != nil {
			return Listing{}, err
		}
		imgs = append(imgs, u)
	}
	if len(imgs) == 0 {
		return Listing{}, unprocessable("daraz_image_required", "Daraz needs at least one https product image to create a product")
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" ?><Request><Product><PrimaryCategory>` + xmlText(cat) + `</PrimaryCategory><Images>`)
	for _, u := range imgs {
		b.WriteString("<Image>" + xmlText(u) + "</Image>")
	}
	b.WriteString("</Images><Attributes><name>" + xmlText(strings.TrimSpace(in.Title)) + "</name>")
	if d := strings.TrimSpace(in.Description); d != "" {
		b.WriteString("<description>" + xmlText(d) + "</description>")
	}
	b.WriteString("<brand>" + xmlText(cmp.Or(strings.TrimSpace(in.Attributes["brand"]), "No Brand")) + "</brand>")
	darazAttrXML(&b, in.Attributes, "name", "description", "brand")
	b.WriteString("</Attributes><Skus>")
	for _, v := range in.Variants {
		if v.Price.Currency != "" && !strings.EqualFold(v.Price.Currency, p.venture.currency) {
			return Listing{}, unprocessable("currency_mismatch", "Daraz "+p.region+" sells in "+p.venture.currency+", the price is in "+v.Price.Currency)
		}
		sku := strings.TrimSpace(v.SKU)
		if sku == "" {
			return Listing{}, unprocessable("invalid_listing", "every Daraz SKU needs a seller SKU")
		}
		q := int64(0)
		if v.Quantity != nil {
			q = max(*v.Quantity, 0)
		}
		fmt.Fprintf(&b, "<Sku><SellerSku>%s</SellerSku><quantity>%d</quantity>", xmlText(sku), q)
		if v.CompareAt != nil && v.CompareAt.Minor > v.Price.Minor {
			fmt.Fprintf(&b, "<price>%s</price><special_price>%s</special_price>", minorDecimal(*v.CompareAt), minorDecimal(v.Price))
		} else {
			fmt.Fprintf(&b, "<price>%s</price>", minorDecimal(v.Price))
		}
		darazAttrXML(&b, v.Attributes, "sellersku", "quantity", "price", "special_price")
		b.WriteString("</Sku>")
	}
	b.WriteString("</Skus></Product></Request>")
	env, err := p.post(ctx, "/product/create", map[string]string{"payload": b.String()})
	if err != nil {
		return Listing{}, err
	}
	var d struct {
		ItemID flexString `json:"item_id"`
	}
	if err := json.Unmarshal(orRaw(env.Data, env.Result), &d); err != nil || d.ItemID == "" {
		return Listing{}, unprocessable("daraz_bad_response", "Daraz created the product but returned no item id")
	}
	fresh, err := p.productItem(ctx, d.ItemID.String(), "")
	if err != nil {
		return Listing{}, err
	}
	return p.listing(fresh), nil
}

// SetListingStatus deactivates a product (DeactivateProduct) or re-activates its SKUs (UpdateProduct Status).
func (p *darazProvider) SetListingStatus(ctx context.Context, externalListingID, status string) error {
	itemID, _, _ := strings.Cut(strings.TrimSpace(externalListingID), ":")
	if itemID == "" {
		return ErrNotFound.WithMessage("no Daraz item id")
	}
	switch status {
	case ListingPaused, ListingDraft, ListingArchived:
		_, err := p.post(ctx, "/product/deactivate", map[string]string{"apiRequestBody": `<Request><Product><ItemId>` + xmlText(itemID) +
			`</ItemId></Product></Request>`})
		if err != nil && strings.Contains(strings.ToLower(apperr.From(err).Message), "not online") {
			return nil // already inactive
		}
		return err
	case ListingActive:
		cur, err := p.productItem(ctx, itemID, "")
		if err != nil {
			return err
		}
		var skus strings.Builder
		for _, s := range cur.Skus {
			fmt.Fprintf(&skus, "<Sku><SkuId>%s</SkuId><SellerSku>%s</SellerSku><Status>active</Status></Sku>", xmlText(s.SkuID.String()), xmlText(s.SellerSku))
		}
		_, err = p.post(ctx, "/product/update", map[string]string{"payload": `<?xml version="1.0" encoding="UTF-8"?><Request><Product><ItemId>` +
			xmlText(itemID) + `</ItemId><Skus>` + skus.String() + `</Skus></Product></Request>`})
		return err
	}
	return unprocessable("invalid_status", "unknown listing status "+status)
}

// SetInventory sets sellable quantities (UpdatePriceQuantity, 20 SKUs per call). LocationID is a Daraz warehouse
// code (multi-warehouse sellers); "" sets the SKU's single quantity.
func (p *darazProvider) SetInventory(ctx context.Context, updates []InventoryUpdate) ([]InventoryResult, error) {
	results := make([]InventoryResult, len(updates))
	for i, u := range updates {
		results[i] = InventoryResult{ExternalVariantID: u.ExternalVariantID, Available: max(u.Available, 0)}
	}
	for start := 0; start < len(updates); start += darazInventoryBatch {
		end := min(start+darazInventoryBatch, len(updates))
		var b strings.Builder
		b.WriteString(`<Request><Product><Skus>`)
		for i := start; i < end; i++ {
			u := updates[i]
			itemID, skuID, ok := strings.Cut(u.ExternalVariantID, ":")
			if !ok {
				itemID, skuID = strings.TrimSpace(u.InventoryItemID), u.ExternalVariantID
			}
			b.WriteString("<Sku>")
			if itemID != "" {
				fmt.Fprintf(&b, "<ItemId>%s</ItemId>", xmlText(itemID))
			}
			fmt.Fprintf(&b, "<SkuId>%s</SkuId>", xmlText(skuID))
			if loc := strings.TrimSpace(u.LocationID); loc != "" {
				fmt.Fprintf(&b, "<MultiWarehouseInventories><MultiWarehouseInventory><WarehouseCode>%s</WarehouseCode><Quantity>%d</Quantity></MultiWarehouseInventory></MultiWarehouseInventories>",
					xmlText(loc), results[i].Available)
			} else {
				fmt.Fprintf(&b, "<Quantity>%d</Quantity>", results[i].Available)
			}
			b.WriteString("</Sku>")
		}
		b.WriteString(`</Skus></Product></Request>`)
		env, err := p.post(ctx, "/product/price_quantity/update", map[string]string{"payload": b.String()})
		if err == nil {
			continue
		}
		if IsRetryable(err) || apperr.HasCode(err, ErrUnauthorized.Code) {
			return nil, err
		}
		msg := apperr.From(err).Message
		matched := false
		for _, d := range env.Detail {
			for i := start; i < end; i++ {
				_, skuID, _ := strings.Cut(updates[i].ExternalVariantID, ":")
				if d.SkuID.String() != "" && (d.SkuID.String() == skuID || d.SkuID.String() == updates[i].ExternalVariantID) {
					results[i].Error, results[i].Permanent, matched = platformMessage(d.Message), true, true
				}
			}
		}
		for i := start; i < end; i++ {
			if results[i].Error == "" {
				results[i].Error = msg
				if !matched {
					results[i].Permanent = apperr.HasCode(err, ErrNotFound.Code)
				}
			}
		}
	}
	return results, nil
}
