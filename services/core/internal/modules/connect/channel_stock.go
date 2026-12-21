package connect

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Channel-held stock (P2l; NEW-23, D-1079; 2026-12-07). Stock that Amazon (FBA) or Daraz (FBD) holds in its own
// warehouses is not the merchant's shelf stock: owletly keeps a separate count per channel-held listing (the
// connection's "channel location"), and orders the channel ships from it never reserve or move the merchant's own
// stock (contracts.ImportLine.ChannelHeld: sales records such lines untracked). The count comes from the channel
// (catalog pulls, POST …/channel-stock/refresh reading the channel's inventory), goes down with each imported order,
// and the owner corrects it by hand with a reason (PUT /links/{id}/channel-stock; audited, history kept). owletly
// never pushes a quantity to a channel-held listing (the channel's count is the truth there).

// ChannelLocation is one connection's channel-held stock, presented as a stock location.
type ChannelLocation struct {
	ConnectionID uuid.UUID          `json:"connection_id"`
	Platform     string             `json:"platform"`
	Name         string             `json:"name"` // "Amazon fulfilment (FBA)"
	Lines        []ChannelStockLine `json:"lines"`
}

// ChannelStockLine is one channel-held listing's count.
type ChannelStockLine struct {
	LinkID            uuid.UUID  `json:"link_id"`
	ProductID         *uuid.UUID `json:"product_id,omitempty"`
	ExternalVariantID string     `json:"external_variant_id"`
	ExternalSKU       string     `json:"external_sku,omitempty"`
	Title             string     `json:"title,omitempty"`
	Qty               *qty.Qty   `json:"qty,omitempty"` // nil: not known yet
	Source            string     `json:"source,omitempty"`
	UpdatedAt         *time.Time `json:"updated_at,omitempty"`
}

// ChannelStockCorrection is one hand correction.
type ChannelStockCorrection struct {
	ID        uuid.UUID `json:"id"`
	LinkID    uuid.UUID `json:"link_id"`
	BeforeQty *qty.Qty  `json:"before_qty,omitempty"`
	AfterQty  qty.Qty   `json:"after_qty"`
	Reason    string    `json:"reason"`
	Actor     string    `json:"actor"`
	CreatedAt time.Time `json:"created_at"`
}

func channelLocationName(platform string) string {
	switch platform {
	case commerce.PlatformAmazon:
		return "Amazon fulfilment (FBA)"
	case commerce.PlatformDaraz:
		return "Daraz fulfilment (FBD)"
	}
	return platformName(platform) + " fulfilment"
}

// ChannelStock lists a connection's channel-held listings and their counts.
func (s *service) ChannelStock(ctx context.Context, tid, connID uuid.UUID) (ChannelLocation, error) {
	c, err := s.getConnection(ctx, tid, connID)
	if err != nil {
		return ChannelLocation{}, err
	}
	out := ChannelLocation{ConnectionID: c.ID, Platform: c.Platform, Name: channelLocationName(c.Platform), Lines: []ChannelStockLine{}}
	err = s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		links, err := collectLinks(tx.Query(ctx, `SELECT `+linkCols+` FROM connect.listing_links WHERE connection_id=$1 AND channel_held
			ORDER BY external_title, id LIMIT 500`, connID))
		if err != nil {
			return err
		}
		for _, l := range links {
			out.Lines = append(out.Lines, ChannelStockLine{LinkID: l.ID, ProductID: l.ProductID, ExternalVariantID: l.ExternalVariantID,
				ExternalSKU: l.ExternalSKU, Title: l.ExternalTitle, Qty: l.ChannelQty, Source: l.ChannelQtySource, UpdatedAt: l.ChannelQtyAt})
		}
		return nil
	})
	return out, err
}

// RefreshChannelStock reads the channel's own counts of its channel-held listings (inventory.read).
func (s *service) RefreshChannelStock(ctx context.Context, tid, connID uuid.UUID) (ChannelLocation, error) {
	c, err := s.connFor(ctx, tid, connID)
	if err != nil {
		return ChannelLocation{}, err
	}
	if err := s.liveRead(ctx, tid, c); err != nil {
		return ChannelLocation{}, err
	}
	var links []Link
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		links, err = collectLinks(tx.Query(ctx, `SELECT `+linkCols+` FROM connect.listing_links WHERE connection_id=$1 AND channel_held
			ORDER BY id LIMIT 500`, connID))
		return err
	}); err != nil {
		return ChannelLocation{}, err
	}
	if len(links) > 0 {
		p, err := s.provider(ctx, tid, c)
		if err != nil {
			return ChannelLocation{}, err
		}
		vids := make([]string, len(links))
		for i, l := range links {
			vids[i] = l.ExternalVariantID
		}
		levels, err := p.GetInventory(ctx, vids)
		if err != nil && !errors.Is(err, commerce.ErrUnsupported) {
			return ChannelLocation{}, err
		}
		byVariant := map[string]int64{}
		for _, lv := range levels {
			byVariant[lv.ExternalVariantID] += lv.Available
		}
		now := s.now()
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			for _, l := range links {
				if n, ok := byVariant[l.ExternalVariantID]; ok {
					n := n
					if err := setLinkMeta(ctx, tx, l.ID, linkMeta{ChannelQty: &n}, now); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			return ChannelLocation{}, err
		}
	}
	return s.ChannelStock(ctx, tid, connID)
}

// CorrectChannelStock is the owner's hand correction of a channel-held count (audited, with history).
func (s *service) CorrectChannelStock(ctx context.Context, tid, linkID uuid.UUID, n int64, reason string) (Link, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return Link{}, err
	}
	reason = cleanText(reason, 300)
	var fes []apperr.FieldError
	if n < 0 || n > 10_000_000 {
		fes = append(fes, apperr.Field("qty", "out_of_range", "0 or more whole units"))
	}
	if len([]rune(reason)) < 3 {
		fes = append(fes, apperr.Field("reason", "required", "why the count changes (e.g. the FBA stock report of 7 Dec)"))
	}
	if len(fes) > 0 {
		return Link{}, apperr.Invalid("invalid correction", fes...)
	}
	var out Link
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		l, err := getLinkForUpdate(ctx, tx, linkID)
		if err != nil {
			return err
		}
		if !l.ChannelHeld {
			return apperr.Conflict("not_channel_held", "this listing's stock is the shop's own: correct it in stock")
		}
		now := s.now()
		actor := audit.ActorFrom(ctx).String()
		if _, err := tx.Exec(ctx, `UPDATE connect.listing_links SET channel_qty=$2, channel_qty_at=$3, channel_qty_source='owner', updated_at=$3
			WHERE id=$1`, l.ID, n, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO connect.channel_stock_corrections (id, tenant_id, link_id, before_qty, after_qty, reason, actor,
			created_at) VALUES ($1,$2,$3,$4,$5,$6,left($7,200),$8)`, ids.New(), tid, l.ID, l.ChannelQty, n, reason, actor, now); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "connect.channel_stock.corrected", "connect.listing_link", l.ID.String(),
			map[string]any{"qty": l.ChannelQty, "source": l.ChannelQtySource}, map[string]any{"qty": n, "reason": reason}); err != nil {
			return err
		}
		out, err = getLink(ctx, tx, l.ID)
		return err
	})
	return out, err
}

// ChannelStockHistory lists a link's hand corrections (newest first).
func (s *service) ChannelStockHistory(ctx context.Context, tid, linkID uuid.UUID) ([]ChannelStockCorrection, error) {
	out := []ChannelStockCorrection{}
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := getLink(ctx, tx, linkID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id, link_id, before_qty, after_qty, reason, actor, created_at FROM connect.channel_stock_corrections
			WHERE link_id=$1 ORDER BY created_at DESC, id DESC LIMIT 200`, linkID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c ChannelStockCorrection
			if err := rows.Scan(&c.ID, &c.LinkID, &c.BeforeQty, &c.AfterQty, &c.Reason, &c.Actor, &c.CreatedAt); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// takeChannelStock lowers the channel-held counts by an imported order's lines (never below 0).
func (s *service) takeChannelStock(ctx context.Context, tid uuid.UUID, c Connection, o commerce.ExternalOrder) error {
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		for _, l := range o.Lines {
			if l.ExternalVariantID == "" || l.Quantity <= 0 {
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE connect.listing_links SET channel_qty = greatest(channel_qty - $3, 0), channel_qty_at=$4,
				channel_qty_source='order', updated_at=$4 WHERE connection_id=$1 AND external_variant_id=$2 AND channel_held
				AND channel_qty IS NOT NULL`, c.ID, l.ExternalVariantID, l.Quantity, s.now()); err != nil {
				return err
			}
		}
		return nil
	})
}

func getLinkForUpdate(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Link, error) {
	return scanLink(tx.QueryRow(ctx, `SELECT `+linkCols+` FROM connect.listing_links WHERE id=$1 FOR UPDATE`, id))
}

// --- HTTP ---------------------------------------------------------------------------------------------------------

func (m *Module) getChannelStock(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	v, err := m.svc.ChannelStock(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) refreshChannelStock(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	v, err := m.svc.RefreshChannelStock(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) putChannelStock(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Qty    int64  `json:"qty"`
		Reason string `json:"reason"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.CorrectChannelStock(r.Context(), tid, id, in.Qty, in.Reason)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) channelStockHistory(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	v, err := m.svc.ChannelStockHistory(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": v})
}
