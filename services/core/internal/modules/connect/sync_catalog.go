package connect

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// --- catalog ------------------------------------------------------------------------------------------------------

// PullCatalog reads the channel's listings and links them: SKU, then barcode, then a proposed title match.
func (s *service) PullCatalog(ctx context.Context, tid, connID uuid.UUID, trigger string) error {
	c, err := s.connFor(ctx, tid, connID)
	if err != nil {
		return err
	}
	if err := s.gate(ctx, tid, c, commerce.CapCatalogRead, c.Settings.Sync.Catalog); err != nil {
		return err
	}
	r := s.startRun(tid, c, RunCatalogPull, trigger)
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return s.finish(ctx, r, err, nil)
	}
	cat, _ := ports.Get[contracts.Catalog](s.d.Ports)
	counts := map[string]int{}
	cursor := commerce.Cursor("")
	for page := 0; page < 20; page++ {
		pg, err := p.ListListings(ctx, commerce.ListingQuery{Cursor: cursor, Limit: 100})
		if err != nil {
			return s.finish(ctx, r, err, map[string]any{"links": counts})
		}
		for _, l := range pg.Items {
			for _, v := range l.Variants {
				status, err := s.linkVariant(ctx, tid, c, cat, l, v)
				if err != nil {
					r.itemFailed(v.ExternalID, err)
					continue
				}
				r.ItemsOK++
				counts[status]++
			}
		}
		if !pg.HasMore || pg.Next == cursor {
			break
		}
		cursor = pg.Next
	}
	if counts[LinkLinked] > 0 {
		_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.schedulePush(ctx, tx, tid, c.ID, 0) })
	}
	return s.finish(ctx, r, nil, map[string]any{"links": counts})
}

// linkVariant records one channel variant and matches it when it is not linked yet.
func (s *service) linkVariant(ctx context.Context, tid uuid.UUID, c Connection, cat contracts.Catalog, l commerce.Listing, v commerce.Variant) (string, error) {
	now := s.now()
	price := v.Price.Minor
	base := Link{ConnectionID: c.ID, ExternalListingID: l.ExternalID, ExternalVariantID: v.ExternalID, InventoryItemID: v.InventoryItemID,
		ExternalSKU: cleanText(v.SKU, 120), ExternalBarcode: cleanText(v.Barcode, 64), ExternalTitle: cleanText(strings.TrimSpace(l.Title+" "+variantTitle(v)), 300),
		ExternalPriceMinor: &price, Currency: strings.ToUpper(v.Price.Currency), ChannelStatus: l.Status, Status: LinkUnmatched}
	var existing Link
	var ok bool
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		existing, ok, err = linkByVariant(ctx, tx, c.ID, v.ExternalID)
		return err
	}); err != nil {
		return "", err
	}
	setLink := !ok || existing.Status == LinkUnmatched
	if setLink && cat != nil {
		switch {
		case base.ExternalSKU != "":
			if p, err := cat.GetProductBySKU(ctx, tid, base.ExternalSKU); err == nil && p.VariantCount == 0 {
				base.ProductID, base.Status, base.MatchMethod, base.PushDirty = &p.ID, LinkLinked, MatchSKU, true
			}
		}
		if base.ProductID == nil && base.ExternalBarcode != "" {
			if p, err := cat.GetProductByCode(ctx, tid, base.ExternalBarcode); err == nil && p.VariantCount == 0 && p.Barcode == base.ExternalBarcode {
				base.ProductID, base.Status, base.MatchMethod, base.PushDirty = &p.ID, LinkLinked, MatchBarcode, true
			}
		}
		if base.ProductID == nil && c.Settings.CatalogSource == CatalogChannel && c.Settings.CreateMissingProducts && base.ExternalSKU != "" {
			imgs := []string{}
			for _, im := range l.Images {
				if strings.HasPrefix(im.URL, "https://") {
					imgs = append(imgs, im.URL)
				}
			}
			if p, err := cat.CreateProduct(ctx, tid, contracts.NewProduct{SKU: base.ExternalSKU, Name: cleanText(base.ExternalTitle, 200),
				Description: cleanText(l.Description, 2000), Barcode: base.ExternalBarcode, Images: imgs,
				BasePrice: priceIn(price, orDefault(base.Currency, c.Currency)), Attributes: v.Options}); err == nil {
				base.ProductID, base.Status, base.MatchMethod, base.PushDirty = &p.ID, LinkLinked, MatchCreated, true
			}
		}
		if base.ProductID == nil && base.ExternalTitle != "" {
			if ps, err := cat.SearchProducts(ctx, tid, l.Title, 1); err == nil && len(ps) == 1 && ps[0].VariantCount == 0 {
				base.ProductID, base.Status, base.MatchMethod = &ps[0].ID, LinkProposed, MatchTitle
			}
		}
	}
	meta := linkMeta{Issues: issuesFor(l, v.ExternalID)}
	prof, _ := commerce.ProfileOf(c.Platform)
	if v.ChannelHeld || prof.Has(commerce.CapInventoryRead) { // platforms that report channel stock set it both ways
		held := v.ChannelHeld
		meta.ChannelHeld = &held
	}
	if v.ChannelHeld && v.Available != nil { // P2l: the channel's own count of the stock it holds
		meta.ChannelQty = v.Available
	}
	var out Link
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if out, err = upsertLink(ctx, tx, tid, base, setLink, now); err != nil {
			return err
		}
		if err := setLinkMeta(ctx, tx, out.ID, meta, now); err != nil {
			return err
		}
		if setLink && out.Status == LinkLinked {
			return s.publish(ctx, tx, tid, contracts.EventConnectListingLink, out.ID.String(), contracts.ListingEvent{LinkID: out.ID,
				ConnectionID: c.ID, Platform: c.Platform, ProductID: out.ProductID, ExternalListingID: out.ExternalListingID,
				ExternalVariantID: out.ExternalVariantID, Reason: out.MatchMethod})
		}
		return nil
	})
	return out.Status, err
}

// issuesFor returns the listing's issues that concern one variant (or the whole listing); never nil.
func issuesFor(l commerce.Listing, variantID string) []commerce.ListingIssue {
	out := []commerce.ListingIssue{}
	for _, is := range l.Issues {
		if is.ExternalVariantID == "" || is.ExternalVariantID == variantID {
			out = append(out, is)
		}
	}
	return out
}

func variantTitle(v commerce.Variant) string {
	if v.Title == "" || strings.EqualFold(v.Title, "default") || strings.EqualFold(v.Title, "default title") {
		return ""
	}
	return "(" + v.Title + ")"
}

// Publish pushes owletly products (templates with their variants, or standalone products) to a channel and links
// the listings it returns (catalog_source owletly; catalog.write).
func (s *service) Publish(ctx context.Context, tid, connID uuid.UUID, productIDs []uuid.UUID, trigger string) (int, error) {
	c, err := s.connFor(ctx, tid, connID)
	if err != nil {
		if errors.Is(err, errSkip) {
			return 0, apperr.NotFound("connection", connID)
		}
		return 0, err
	}
	if err := s.gate(ctx, tid, c, commerce.CapCatalogWrite, c.Settings.Sync.Catalog); err != nil {
		if errors.Is(err, errSkip) {
			return 0, apperr.Unprocessable("publish_unavailable", "this connection cannot publish now (paused, switched off, catalog sync off or no catalog.write)")
		}
		return 0, err
	}
	if c.Settings.CatalogSource == CatalogChannel {
		return 0, apperr.Unprocessable("catalog_led_by_channel", "this connection's catalog is led by the channel (catalog_source channel)")
	}
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return 0, err
	}
	inv, _ := ports.Get[contracts.Inventory](s.d.Ports)
	r := s.startRun(tid, c, RunCatalogPush, trigger)
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return 0, s.finish(ctx, r, err, nil)
	}
	published := 0
	var lastErr error
	for _, pid := range uniqueIDs(productIDs) {
		if err := s.publishOne(ctx, tid, c, p, cat, inv, pid); err != nil {
			r.itemFailed(pid.String(), err)
			lastErr = err
			if commerce.IsRetryable(err) {
				return published, s.finish(ctx, r, err, nil)
			}
			continue
		}
		r.ItemsOK++
		published++
	}
	if err := s.finish(ctx, r, nil, map[string]any{"published": published}); err != nil {
		return published, err
	}
	if published == 0 && lastErr != nil {
		return 0, lastErr
	}
	return published, nil
}

func (s *service) publishOne(ctx context.Context, tid uuid.UUID, c Connection, p commerce.Provider, cat contracts.Catalog, inv contracts.Inventory, pid uuid.UUID) error {
	prod, err := cat.GetProduct(ctx, tid, pid)
	if err != nil {
		return err
	}
	if prod.ParentID != nil { // a variant: publish its template
		if prod, err = cat.GetProduct(ctx, tid, *prod.ParentID); err != nil {
			return err
		}
	}
	vars := []contracts.Product{prod}
	if prod.VariantCount > 0 {
		if vars, err = cat.ListVariants(ctx, tid, prod.ID); err != nil {
			return err
		}
	}
	if len(vars) == 0 {
		return apperr.Unprocessable("nothing_to_publish", prod.SKU+" has no active variant")
	}
	ids := make([]uuid.UUID, len(vars))
	for i, v := range vars {
		ids[i] = v.ID
	}
	var avail map[uuid.UUID]qty.Qty
	if inv != nil {
		avail, _ = inv.AvailableMany(ctx, tid, ids, c.Settings.WarehouseID)
	}
	existing := map[uuid.UUID]Link{}
	listingID := ""
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		ls, err := linksForProducts(ctx, tx, ids)
		for _, l := range ls {
			if l.ConnectionID == c.ID {
				existing[*l.ProductID] = l
				listingID = l.ExternalListingID
			}
		}
		return err
	}); err != nil {
		return err
	}
	in := commerce.ListingInput{ExternalID: listingID, Ref: prod.ID.String(), Title: prod.Name, Description: prod.Description}
	cl, err := s.channelListing(ctx, tid, c.ID, prod.ID)
	if err != nil {
		return err
	}
	in.Category, in.Attributes = cl.Category, cl.Attributes
	for _, im := range prod.Images {
		if strings.HasPrefix(im, "https://") {
			in.Images = append(in.Images, commerce.Image{URL: im})
		}
	}
	for _, v := range vars {
		q, err := cat.QuotePrice(ctx, tid, v.ID, s.now())
		price := v.BasePrice
		if err == nil {
			price = q.Price
		}
		l := existing[v.ID]
		n := pushQty(avail[v.ID], s.bufferOf(l, c), l.MaxQty, l.Paused)
		vi := commerce.VariantInput{ExternalID: l.ExternalVariantID, Ref: v.ID.String(), SKU: v.SKU, Barcode: v.Barcode,
			Title: variantLabel(v), Options: v.Attributes, Price: price, Quantity: &n, Attributes: cl.VariantAttributes[v.ID.String()]}
		in.Variants = append(in.Variants, vi)
	}
	var landing landingRow
	if prof, _ := commerce.ProfileOf(c.Platform); prof.LandingLink { // stable landing links (landing.go)
		landing, _ = s.landingURLs(ctx, tid, c, prod.ID, &in)
	}
	if w := s.listingWriter(); w != nil { // owletly AI listing writer (listing_ai.go), reviewed by the owner
		if d, err := w.Draft(ctx, tid, c.Platform, in); err == nil {
			in = d
		}
	}
	listing, err := p.UpsertListing(ctx, in)
	if err != nil {
		return err
	}
	s.landingPublished(ctx, tid, landing, listing.ExternalID)
	bySKU := map[string]commerce.Variant{}
	for _, v := range listing.Variants {
		bySKU[v.SKU] = v
	}
	now := s.now()
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		for i, v := range vars {
			ev, ok := bySKU[v.SKU]
			if !ok && i < len(listing.Variants) {
				ev = listing.Variants[i]
			}
			if ev.ExternalID == "" {
				continue
			}
			pid := v.ID
			price := ev.Price.Minor
			pushed := qty.Int(*in.Variants[i].Quantity)
			nl, err := upsertLink(ctx, tx, tid, Link{ConnectionID: c.ID, ExternalListingID: listing.ExternalID, ExternalVariantID: ev.ExternalID,
				InventoryItemID: ev.InventoryItemID, ExternalSKU: ev.SKU, ExternalBarcode: ev.Barcode, ExternalTitle: cleanText(listing.Title+" "+variantTitle(ev), 300),
				ExternalPriceMinor: &price, Currency: strings.ToUpper(ev.Price.Currency), ChannelStatus: listing.Status, ProductID: &pid,
				Status: LinkLinked, MatchMethod: MatchPublished, LastPushedQty: &pushed, LastPushedAt: &now}, true, now)
			if err != nil {
				return err
			}
			meta := linkMeta{Issues: issuesFor(listing, ev.ExternalID)}
			if ev.ChannelHeld {
				held := true
				meta.ChannelHeld = &held
			}
			if err := setLinkMeta(ctx, tx, nl.ID, meta, now); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, tid, contracts.EventConnectListingLink, nl.ID.String(), contracts.ListingEvent{LinkID: nl.ID,
				ConnectionID: c.ID, Platform: c.Platform, ProductID: &pid, ExternalListingID: nl.ExternalListingID,
				ExternalVariantID: nl.ExternalVariantID, Reason: MatchPublished}); err != nil {
				return err
			}
		}
		return nil
	})
}

func variantLabel(p contracts.Product) string {
	if len(p.Attributes) == 0 {
		return "Default"
	}
	keys := make([]string, 0, len(p.Attributes))
	for k := range p.Attributes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, p.Attributes[k])
	}
	return strings.Join(parts, " / ")
}
