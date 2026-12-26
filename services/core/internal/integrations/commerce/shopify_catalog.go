package commerce

import (
	"cmp"
	"context"
	"html"
	"sort"
	"strconv"
	"strings"
	"time"
)

// --- catalog ----------------------------------------------------------------------------------------------------

const shopifyProductFields = `id title descriptionHtml status updatedAt onlineStoreUrl
	media(first: 10) { nodes { ... on MediaImage { image { url altText } } } }
	variants(first: 100) { nodes { id sku barcode title price compareAtPrice inventoryQuantity
		selectedOptions { name value } inventoryItem { id } } }`

type shopifyProductNode struct {
	ID              string    `json:"id"`
	Title           string    `json:"title"`
	DescriptionHTML string    `json:"descriptionHtml"`
	Status          string    `json:"status"`
	UpdatedAt       time.Time `json:"updatedAt"`
	OnlineStoreURL  string    `json:"onlineStoreUrl"`
	Media           struct {
		Nodes []struct {
			Image *struct {
				URL     string `json:"url"`
				AltText string `json:"altText"`
			} `json:"image"`
		} `json:"nodes"`
	} `json:"media"`
	Variants struct {
		Nodes []shopifyVariantNode `json:"nodes"`
	} `json:"variants"`
}

type shopifyVariantNode struct {
	ID                string  `json:"id"`
	SKU               string  `json:"sku"`
	Barcode           string  `json:"barcode"`
	Title             string  `json:"title"`
	Price             string  `json:"price"`
	CompareAtPrice    *string `json:"compareAtPrice"`
	InventoryQuantity *int64  `json:"inventoryQuantity"`
	SelectedOptions   []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"selectedOptions"`
	InventoryItem struct {
		ID string `json:"id"`
	} `json:"inventoryItem"`
}

func shopifyListingStatus(s string) string {
	switch strings.ToUpper(s) {
	case "ACTIVE":
		return ListingActive
	case "DRAFT":
		return ListingDraft
	case "ARCHIVED":
		return ListingArchived
	}
	return ListingPaused // UNLISTED and anything new: not purchasable through the store
}

func shopifyProductStatus(s string) string {
	switch s {
	case "", ListingActive:
		return "ACTIVE"
	case ListingArchived:
		return "ARCHIVED"
	}
	return "DRAFT"
}

func (n shopifyProductNode) listing(cur string) Listing {
	l := Listing{ExternalID: n.ID, Title: n.Title, Description: n.DescriptionHTML, Status: shopifyListingStatus(n.Status),
		URL: n.OnlineStoreURL, UpdatedAt: n.UpdatedAt}
	for _, m := range n.Media.Nodes {
		if m.Image != nil && m.Image.URL != "" {
			l.Images = append(l.Images, Image{URL: m.Image.URL, Alt: m.Image.AltText})
		}
	}
	for _, v := range n.Variants.Nodes {
		vv := Variant{ExternalID: v.ID, InventoryItemID: v.InventoryItem.ID, SKU: v.SKU, Barcode: v.Barcode, Title: v.Title,
			Price: mustMinor(v.Price, cur), Available: v.InventoryQuantity}
		if v.CompareAtPrice != nil && *v.CompareAtPrice != "" {
			c := mustMinor(*v.CompareAtPrice, cur)
			vv.CompareAt = &c
		}
		if len(v.SelectedOptions) > 0 && !(len(v.SelectedOptions) == 1 && v.SelectedOptions[0].Name == "Title") {
			vv.Options = map[string]string{}
			for _, o := range v.SelectedOptions {
				vv.Options[o.Name] = o.Value
			}
		}
		l.Variants = append(l.Variants, vv)
	}
	return l
}

func shopifyDate(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// ListListings pages through products (most recently updated last), with variants and images.
func (p *shopifyProvider) ListListings(ctx context.Context, q ListingQuery) (Page[Listing], error) {
	limit := q.Limit
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	vars := map[string]any{"first": limit}
	if q.Cursor != "" {
		vars["after"] = string(q.Cursor)
	}
	if q.UpdatedSince != nil {
		vars["query"] = "updated_at:>='" + shopifyDate(*q.UpdatedSince) + "'"
	}
	var d struct {
		Shop struct {
			CurrencyCode string `json:"currencyCode"`
		} `json:"shop"`
		Products struct {
			PageInfo struct {
				HasNextPage bool   `json:"hasNextPage"`
				EndCursor   string `json:"endCursor"`
			} `json:"pageInfo"`
			Nodes []shopifyProductNode `json:"nodes"`
		} `json:"products"`
	}
	if err := p.gql(ctx, `query owletlyProducts($first: Int!, $after: String, $query: String) {
	shop { currencyCode }
	products(first: $first, after: $after, query: $query, sortKey: ID) {
		pageInfo { hasNextPage endCursor }
		nodes { `+shopifyProductFields+` }
	}
}`, vars, &d); err != nil {
		return Page[Listing]{}, err
	}
	out := Page[Listing]{HasMore: d.Products.PageInfo.HasNextPage, Next: q.Cursor}
	if d.Products.PageInfo.EndCursor != "" {
		out.Next = Cursor(d.Products.PageInfo.EndCursor)
	}
	for _, n := range d.Products.Nodes {
		out.Items = append(out.Items, n.listing(d.Shop.CurrencyCode))
	}
	return out, nil
}

func (p *shopifyProvider) getProduct(ctx context.Context, id string) (Listing, []shopifyVariantNode, error) {
	var d struct {
		Shop struct {
			CurrencyCode string `json:"currencyCode"`
		} `json:"shop"`
		Product *shopifyProductNode `json:"product"`
	}
	if err := p.gql(ctx, `query owletlyProduct($id: ID!) { shop { currencyCode } product(id: $id) { `+shopifyProductFields+` } }`,
		map[string]any{"id": shopifyGID("Product", id)}, &d); err != nil {
		return Listing{}, nil, err
	}
	if d.Product == nil {
		return Listing{}, nil, ErrNotFound.WithMessage("the Shopify product does not exist")
	}
	return d.Product.listing(d.Shop.CurrencyCode), d.Product.Variants.Nodes, nil
}

// shopifyOptions derives Shopify product options (at most 3) from the variants' option maps; a listing without
// options uses Shopify's default "Title" option.
func shopifyOptions(vs []VariantInput) ([]string, error) {
	seen := map[string]bool{}
	var names []string
	for _, v := range vs {
		for k := range v.Options {
			if k = strings.TrimSpace(k); k != "" && !seen[k] {
				seen[k] = true
				names = append(names, k)
			}
		}
	}
	sort.Strings(names)
	if len(names) > 3 {
		return nil, unprocessable("shopify_too_many_options", "Shopify allows at most 3 options (size, colour, ...) per product")
	}
	if len(names) == 0 && len(vs) > 1 {
		return []string{"Variant"}, nil
	}
	return names, nil
}

func shopifyOptionValues(names []string, v VariantInput, i int) []map[string]any {
	if len(names) == 0 {
		return []map[string]any{{"optionName": "Title", "name": "Default Title"}}
	}
	out := make([]map[string]any, 0, len(names))
	for _, n := range names {
		val := strings.TrimSpace(v.Options[n])
		if val == "" {
			if n == "Variant" {
				val = cmp.Or(strings.TrimSpace(v.Title), cmp.Or(v.SKU, "Option "+strconv.Itoa(i+1)))
			} else {
				val = "Default"
			}
		}
		out = append(out, map[string]any{"optionName": n, "name": val})
	}
	return out
}

func shopifyDescriptionHTML(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return strings.ReplaceAll(html.EscapeString(s), "\n", "<br>")
}

// UpsertListing creates a product (productSet) or updates one (productUpdate + productVariantsBulkUpdate/Create;
// never deletes a variant the merchant added on Shopify), then sets the variants' initial quantities.
func (p *shopifyProvider) UpsertListing(ctx context.Context, in ListingInput) (Listing, error) {
	if err := in.Validate(); err != nil {
		return Listing{}, unprocessable("invalid_listing", err.Error())
	}
	cur, err := p.shopCurrency(ctx)
	if err != nil {
		return Listing{}, err
	}
	for _, v := range in.Variants {
		if v.Price.Currency != "" && !strings.EqualFold(v.Price.Currency, cur) {
			return Listing{}, unprocessable("currency_mismatch", "the Shopify shop sells in "+cur+", the price is in "+v.Price.Currency)
		}
	}
	id := strings.TrimSpace(in.ExternalID)
	if id == "" { // a retried create finds the product by the first SKU
		if id, err = p.productBySKU(ctx, in.Variants); err != nil {
			return Listing{}, err
		}
	}
	if id == "" {
		if id, err = p.createProduct(ctx, in); err != nil {
			return Listing{}, err
		}
	} else if err := p.updateProduct(ctx, id, in); err != nil {
		return Listing{}, err
	}
	l, nodes, err := p.getProduct(ctx, id)
	if err != nil {
		return Listing{}, err
	}
	var ups []InventoryUpdate
	for _, v := range in.Variants {
		if v.Quantity == nil {
			continue
		}
		for _, n := range nodes {
			if (v.ExternalID != "" && n.ID == shopifyGID("ProductVariant", v.ExternalID)) || (v.SKU != "" && n.SKU == v.SKU) {
				ups = append(ups, InventoryUpdate{ExternalVariantID: n.ID, InventoryItemID: n.InventoryItem.ID, Available: max(*v.Quantity, 0)})
				break
			}
		}
	}
	if len(ups) > 0 {
		res, err := p.SetInventory(ctx, ups)
		if err != nil {
			return l, err
		}
		for _, r := range res {
			if r.Error != "" {
				return l, unprocessable("shopify_inventory_refused", "Shopify refused the initial quantity: "+r.Error)
			}
		}
	}
	return l, nil
}

func (p *shopifyProvider) productBySKU(ctx context.Context, vs []VariantInput) (string, error) {
	sku := ""
	for _, v := range vs {
		if strings.TrimSpace(v.SKU) != "" {
			sku = strings.TrimSpace(v.SKU)
			break
		}
	}
	if sku == "" {
		return "", nil
	}
	var d struct {
		ProductVariants struct {
			Nodes []struct {
				SKU     string `json:"sku"`
				Product struct {
					ID string `json:"id"`
				} `json:"product"`
			} `json:"nodes"`
		} `json:"productVariants"`
	}
	if err := p.gql(ctx, `query owletlyVariantBySku($query: String!) { productVariants(first: 5, query: $query) { nodes { sku product { id } } } }`,
		map[string]any{"query": "sku:" + strconv.Quote(sku)}, &d); err != nil {
		return "", err
	}
	for _, n := range d.ProductVariants.Nodes {
		if n.SKU == sku {
			return n.Product.ID, nil
		}
	}
	return "", nil
}

func shopifyVariantMoney(v VariantInput) map[string]any {
	m := map[string]any{"price": minorDecimal(v.Price)}
	if v.CompareAt != nil && v.CompareAt.Minor > v.Price.Minor {
		m["compareAtPrice"] = minorDecimal(*v.CompareAt)
	}
	if strings.TrimSpace(v.Barcode) != "" {
		m["barcodes"] = []map[string]any{{"value": strings.TrimSpace(v.Barcode)}}
	}
	return m
}

func (p *shopifyProvider) createProduct(ctx context.Context, in ListingInput) (string, error) {
	names, err := shopifyOptions(in.Variants)
	if err != nil {
		return "", err
	}
	var opts []map[string]any
	if len(names) == 0 {
		opts = []map[string]any{{"name": "Title", "values": []map[string]any{{"name": "Default Title"}}}}
	} else {
		for _, n := range names {
			var vals []map[string]any
			seen := map[string]bool{}
			for i, v := range in.Variants {
				val := shopifyOptionValues([]string{n}, v, i)[0]["name"].(string)
				if !seen[val] {
					seen[val] = true
					vals = append(vals, map[string]any{"name": val})
				}
			}
			opts = append(opts, map[string]any{"name": n, "values": vals})
		}
	}
	var variants []map[string]any
	for i, v := range in.Variants {
		m := shopifyVariantMoney(v)
		m["optionValues"] = shopifyOptionValues(names, v, i)
		m["sku"] = strings.TrimSpace(v.SKU)
		m["inventoryItem"] = map[string]any{"tracked": true}
		m["metafields"] = []map[string]any{{"namespace": "owletly", "key": "ref", "type": "single_line_text_field", "value": cmp.Or(v.Ref, v.SKU)}}
		variants = append(variants, m)
	}
	input := map[string]any{"title": strings.TrimSpace(in.Title), "descriptionHtml": shopifyDescriptionHTML(in.Description),
		"status": shopifyProductStatus(in.Status), "productOptions": opts, "variants": variants,
		"metafields": []map[string]any{{"namespace": "owletly", "key": "ref", "type": "single_line_text_field", "value": cmp.Or(in.Ref, in.Title)}}}
	var files []map[string]any
	for _, im := range in.Images {
		if strings.HasPrefix(im.URL, "https://") {
			files = append(files, map[string]any{"originalSource": im.URL, "contentType": "IMAGE", "alt": im.Alt})
		}
	}
	if len(files) > 0 {
		input["files"] = files
	}
	var d struct {
		ProductSet struct {
			Product *struct {
				ID string `json:"id"`
			} `json:"product"`
			UserErrors []shopifyUserError `json:"userErrors"`
		} `json:"productSet"`
	}
	if err := p.gql(ctx, `mutation owletlyProductSet($input: ProductSetInput!) {
	productSet(synchronous: true, input: $input) { product { id } userErrors { field message code } }
}`, map[string]any{"input": input}, &d); err != nil {
		return "", err
	}
	if err := shopifyUserErrors(d.ProductSet.UserErrors); err != nil {
		return "", err
	}
	if d.ProductSet.Product == nil || d.ProductSet.Product.ID == "" {
		return "", unprocessable("shopify_bad_response", "Shopify did not return the created product")
	}
	return d.ProductSet.Product.ID, nil
}

func (p *shopifyProvider) updateProduct(ctx context.Context, id string, in ListingInput) error {
	id = shopifyGID("Product", id)
	prod := map[string]any{"id": id, "title": strings.TrimSpace(in.Title)}
	if strings.TrimSpace(in.Description) != "" {
		prod["descriptionHtml"] = shopifyDescriptionHTML(in.Description)
	}
	if in.Status != "" {
		prod["status"] = shopifyProductStatus(in.Status)
	}
	var d struct {
		ProductUpdate struct {
			UserErrors []shopifyUserError `json:"userErrors"`
		} `json:"productUpdate"`
	}
	if err := p.gql(ctx, `mutation owletlyProductUpdate($product: ProductUpdateInput!) {
	productUpdate(product: $product) { product { id } userErrors { field message } }
}`, map[string]any{"product": prod}, &d); err != nil {
		return err
	}
	if err := shopifyUserErrors(d.ProductUpdate.UserErrors); err != nil {
		return err
	}
	_, nodes, err := p.getProduct(ctx, id)
	if err != nil {
		return err
	}
	var updates, creates []map[string]any
	names, err := shopifyOptions(in.Variants)
	if err != nil {
		return err
	}
	for i, v := range in.Variants {
		m := shopifyVariantMoney(v)
		matched := ""
		for _, n := range nodes {
			if (v.ExternalID != "" && n.ID == shopifyGID("ProductVariant", v.ExternalID)) || (v.SKU != "" && n.SKU == v.SKU) {
				matched = n.ID
				break
			}
		}
		if matched != "" {
			m["id"] = matched
			if v.SKU != "" {
				m["inventoryItem"] = map[string]any{"sku": strings.TrimSpace(v.SKU), "tracked": true}
			}
			updates = append(updates, m)
			continue
		}
		m["optionValues"] = shopifyOptionValues(names, v, i)
		m["inventoryItem"] = map[string]any{"sku": strings.TrimSpace(v.SKU), "tracked": true}
		creates = append(creates, m)
	}
	if len(updates) > 0 {
		var u struct {
			ProductVariantsBulkUpdate struct {
				UserErrors []shopifyUserError `json:"userErrors"`
			} `json:"productVariantsBulkUpdate"`
		}
		if err := p.gql(ctx, `mutation owletlyVariantsUpdate($productId: ID!, $variants: [ProductVariantsBulkInput!]!) {
	productVariantsBulkUpdate(productId: $productId, variants: $variants) { productVariants { id } userErrors { field message } }
}`, map[string]any{"productId": id, "variants": updates}, &u); err != nil {
			return err
		}
		if err := shopifyUserErrors(u.ProductVariantsBulkUpdate.UserErrors); err != nil {
			return err
		}
	}
	if len(creates) > 0 {
		var c struct {
			ProductVariantsBulkCreate struct {
				UserErrors []shopifyUserError `json:"userErrors"`
			} `json:"productVariantsBulkCreate"`
		}
		if err := p.gql(ctx, `mutation owletlyVariantsCreate($productId: ID!, $variants: [ProductVariantsBulkInput!]!) {
	productVariantsBulkCreate(productId: $productId, variants: $variants, strategy: REMOVE_STANDALONE_VARIANT) { productVariants { id } userErrors { field message } }
}`, map[string]any{"productId": id, "variants": creates}, &c); err != nil {
			return err
		}
		if err := shopifyUserErrors(c.ProductVariantsBulkCreate.UserErrors); err != nil {
			return err
		}
	}
	return nil
}

// SetListingStatus pauses (DRAFT) or re-activates (ACTIVE) a product.
func (p *shopifyProvider) SetListingStatus(ctx context.Context, externalListingID, status string) error {
	var st string
	switch status {
	case ListingActive:
		st = "ACTIVE"
	case ListingPaused, ListingDraft:
		st = "DRAFT"
	case ListingArchived:
		st = "ARCHIVED"
	default:
		return unprocessable("invalid_status", "unknown listing status "+status)
	}
	var d struct {
		ProductUpdate *struct {
			Product *struct {
				ID string `json:"id"`
			} `json:"product"`
			UserErrors []shopifyUserError `json:"userErrors"`
		} `json:"productUpdate"`
	}
	if err := p.gql(ctx, `mutation owletlyProductStatus($product: ProductUpdateInput!) {
	productUpdate(product: $product) { product { id } userErrors { field message } }
}`, map[string]any{"product": map[string]any{"id": shopifyGID("Product", externalListingID), "status": st}}, &d); err != nil {
		return err
	}
	if d.ProductUpdate == nil {
		return unprocessable("shopify_bad_response", "Shopify did not answer the status change")
	}
	if err := shopifyUserErrors(d.ProductUpdate.UserErrors); err != nil {
		return err
	}
	if d.ProductUpdate.Product == nil {
		return ErrNotFound.WithMessage("the Shopify product does not exist")
	}
	return nil
}

// --- inventory --------------------------------------------------------------------------------------------------

// SetInventory sets "available" quantities (inventorySetQuantities, @idempotent, changeFromQuantity null: owletly
// leads stock, so the set is absolute). A quantity Shopify refuses is reported per variant; the rest is applied.
func (p *shopifyProvider) SetInventory(ctx context.Context, updates []InventoryUpdate) ([]InventoryResult, error) {
	if len(updates) == 0 {
		return nil, nil
	}
	results := make([]InventoryResult, len(updates))
	type item struct {
		idx      int
		itemID   string
		location string
	}
	var missing []string
	for i, u := range updates {
		results[i] = InventoryResult{ExternalVariantID: u.ExternalVariantID, Available: max(u.Available, 0)}
		if strings.TrimSpace(u.InventoryItemID) == "" {
			missing = append(missing, shopifyGID("ProductVariant", u.ExternalVariantID))
		}
	}
	itemOf := map[string]string{}
	if len(missing) > 0 {
		var d struct {
			Nodes []*struct {
				ID            string `json:"id"`
				InventoryItem *struct {
					ID string `json:"id"`
				} `json:"inventoryItem"`
			} `json:"nodes"`
		}
		if err := p.gql(ctx, `query owletlyInventoryItems($ids: [ID!]!) { nodes(ids: $ids) { ... on ProductVariant { id inventoryItem { id } } } }`,
			map[string]any{"ids": missing}, &d); err != nil {
			return nil, err
		}
		for _, n := range d.Nodes {
			if n != nil && n.InventoryItem != nil {
				itemOf[n.ID] = n.InventoryItem.ID
			}
		}
	}
	var items []item
	for i, u := range updates {
		it := strings.TrimSpace(u.InventoryItemID)
		if it == "" {
			it = itemOf[shopifyGID("ProductVariant", u.ExternalVariantID)]
		}
		if it == "" {
			results[i].Error, results[i].Permanent = "the variant does not exist on Shopify", true
			continue
		}
		loc := strings.TrimSpace(u.LocationID)
		if loc == "" {
			var err error
			if loc, err = p.primaryLocation(ctx); err != nil {
				return nil, err
			}
		}
		items = append(items, item{idx: i, itemID: shopifyGID("InventoryItem", it), location: shopifyGID("Location", loc)})
	}
	for start := 0; start < len(items); start += 100 {
		chunk := items[start:min(start+100, len(items))]
		for attempt := 0; attempt < 2 && len(chunk) > 0; attempt++ {
			qs := make([]map[string]any, len(chunk))
			for j, it := range chunk {
				qs[j] = map[string]any{"inventoryItemId": it.itemID, "locationId": it.location,
					"quantity": results[it.idx].Available, "changeFromQuantity": nil}
			}
			key := newIdempotencyKey()
			var d struct {
				InventorySetQuantities struct {
					UserErrors []shopifyUserError `json:"userErrors"`
				} `json:"inventorySetQuantities"`
			}
			if err := p.gql(ctx, `mutation owletlySetQuantities($input: InventorySetQuantitiesInput!, $idempotencyKey: String!) {
	inventorySetQuantities(input: $input) @idempotent(key: $idempotencyKey) {
		inventoryAdjustmentGroup { reason }
		userErrors { field message code }
	}
}`, map[string]any{"idempotencyKey": key, "input": map[string]any{"name": "available", "reason": "correction",
				"referenceDocumentUri": "owletly://stock-sync/" + key, "quantities": qs}}, &d); err != nil {
				return nil, err
			}
			ue := d.InventorySetQuantities.UserErrors
			if len(ue) == 0 {
				break
			}
			bad := map[int]shopifyUserError{}
			for _, e := range ue {
				if j, ok := shopifyQuantityIndex(e.Field); ok && j < len(chunk) {
					bad[j] = e
				}
			}
			if len(bad) == 0 { // the whole batch was refused: report it on every item (retryable)
				for _, it := range chunk {
					results[it.idx].Error = platformMessage(ue[0].Message)
				}
				break
			}
			var rest []item
			for j, it := range chunk {
				if e, ok := bad[j]; ok {
					results[it.idx].Error = platformMessage(e.Message)
					results[it.idx].Permanent = true
					continue
				}
				rest = append(rest, it)
			}
			chunk = rest // the batch is atomic: resend the valid quantities once
			if attempt == 1 {
				for _, it := range chunk {
					results[it.idx].Error = "not applied: Shopify refused the batch"
				}
			}
		}
	}
	return results, nil
}

// shopifyQuantityIndex finds i in a userError field path ["input", "quantities", "i", ...].
func shopifyQuantityIndex(field []string) (int, bool) {
	for k := 0; k+1 < len(field); k++ {
		if field[k] == "quantities" {
			if i, err := strconv.Atoi(field[k+1]); err == nil && i >= 0 {
				return i, true
			}
		}
	}
	return 0, false
}
