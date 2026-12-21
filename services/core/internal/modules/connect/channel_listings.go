package connect

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Per-channel listing data (ADR-0025 §2 catalog, run 2): what a channel needs beyond owletly's product — its category,
// product attributes (Daraz brand / warranty, Google condition, …) and per-variant SKU attributes (Daraz package
// dimensions, sale properties). The owner sets them per (connection, product); the AI listing writer may fill them
// (it receives ListingInput.Category / Attributes in Draft). Publish passes them to the adapter.

// ChannelListing is the per-channel data of one product on one connection.
type ChannelListing struct {
	ConnectionID      uuid.UUID                    `json:"connection_id"`
	ProductID         uuid.UUID                    `json:"product_id"`
	Category          string                       `json:"category"`
	Attributes        map[string]string            `json:"attributes"`
	VariantAttributes map[string]map[string]string `json:"variant_attributes"` // owletly variant id → SKU attributes
	UpdatedBy         string                       `json:"updated_by,omitempty"`
	UpdatedAt         *time.Time                   `json:"updated_at,omitempty"`
}

var attrKeyRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,60}$`)

// validAttrs checks an attribute map (keys are the channel's own names).
func validAttrs(field string, m map[string]string) []apperr.FieldError {
	var fes []apperr.FieldError
	if len(m) > 60 {
		fes = append(fes, apperr.Field(field, "too_many", "at most 60 attributes"))
	}
	for k, v := range m {
		if !attrKeyRe.MatchString(k) {
			fes = append(fes, apperr.Field(field+"."+cleanCode(k), "invalid", "an attribute name of letters, digits, '_', '.', ':' or '-'"))
		}
		if len(v) > 5000 {
			fes = append(fes, apperr.Field(field+"."+cleanCode(k), "too_long", "at most 5000 characters"))
		}
	}
	return fes
}

// channelListing returns the stored data (empty when none).
func (s *service) channelListing(ctx context.Context, tid, connID, productID uuid.UUID) (ChannelListing, error) {
	out := ChannelListing{ConnectionID: connID, ProductID: productID, Attributes: map[string]string{}, VariantAttributes: map[string]map[string]string{}}
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var attrs, vattrs []byte
		var at time.Time
		err := tx.QueryRow(ctx, `SELECT category, attributes, variant_attributes, updated_by, updated_at FROM connect.channel_listings
			WHERE connection_id=$1 AND product_id=$2`, connID, productID).Scan(&out.Category, &attrs, &vattrs, &out.UpdatedBy, &at)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out.UpdatedAt = &at
		if err := json.Unmarshal(attrs, &out.Attributes); err != nil {
			return err
		}
		return json.Unmarshal(vattrs, &out.VariantAttributes)
	})
	return out, err
}

// SetChannelListing stores a product's per-channel data on a connection (replaces it).
func (s *service) SetChannelListing(ctx context.Context, tid, connID, productID uuid.UUID, in ChannelListing, actor string) (ChannelListing, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return ChannelListing{}, err
	}
	in.Category = strings.TrimSpace(in.Category)
	var fes []apperr.FieldError
	if len(in.Category) > 250 {
		fes = append(fes, apperr.Field("category", "too_long", "at most 250 characters"))
	}
	fes = append(fes, validAttrs("attributes", in.Attributes)...)
	if len(in.VariantAttributes) > 200 {
		fes = append(fes, apperr.Field("variant_attributes", "too_many", "at most 200 variants"))
	}
	for vid, m := range in.VariantAttributes {
		if _, err := uuid.Parse(vid); err != nil {
			fes = append(fes, apperr.Field("variant_attributes", "invalid", "keys are owletly variant ids"))
			continue
		}
		fes = append(fes, validAttrs("variant_attributes."+vid, m)...)
	}
	if len(fes) > 0 {
		return ChannelListing{}, apperr.Invalid("invalid channel listing", fes...)
	}
	if in.Attributes == nil {
		in.Attributes = map[string]string{}
	}
	if in.VariantAttributes == nil {
		in.VariantAttributes = map[string]map[string]string{}
	}
	c, err := s.getConnection(ctx, tid, connID)
	if err != nil {
		return ChannelListing{}, err
	}
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return ChannelListing{}, err
	}
	prod, err := cat.GetProduct(ctx, tid, productID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return ChannelListing{}, apperr.Invalid("unknown product", apperr.Field("product_id", "not_found", "product not found"))
		}
		return ChannelListing{}, err
	}
	if prod.ParentID != nil { // stored on the template (one channel listing per template)
		productID = *prod.ParentID
	}
	attrs, _ := json.Marshal(in.Attributes)
	vattrs, _ := json.Marshal(in.VariantAttributes)
	now := s.now()
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO connect.channel_listings (id, tenant_id, connection_id, product_id, category, attributes,
			variant_attributes, updated_by, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,left($8,200),$9,$9)
			ON CONFLICT (tenant_id, connection_id, product_id) DO UPDATE SET category=EXCLUDED.category, attributes=EXCLUDED.attributes,
			  variant_attributes=EXCLUDED.variant_attributes, updated_by=EXCLUDED.updated_by, updated_at=EXCLUDED.updated_at`,
			ids.New(), tid, c.ID, productID, in.Category, attrs, vattrs, actor, now); err != nil {
			return err
		}
		return s.audit(ctx, tx, "connect.channel_listing.updated", "connect.channel_listing", productID.String(), nil,
			map[string]any{"connection_id": c.ID, "category": in.Category, "attributes": len(in.Attributes), "variants": len(in.VariantAttributes)})
	}); err != nil {
		return ChannelListing{}, err
	}
	return s.channelListing(ctx, tid, c.ID, productID)
}

// --- routes -----------------------------------------------------------------------------------------------------

func (m *Module) getChannelListing(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	pid, err := httpx.URLParamUUID(r, "product_id")
	if err != nil {
		return err
	}
	if _, err := m.svc.getConnection(r.Context(), tid, id); err != nil {
		return err
	}
	cl, err := m.svc.channelListing(r.Context(), tid, id, pid)
	if err != nil {
		return err
	}
	return httpx.OK(w, cl)
}

func (m *Module) putChannelListing(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	pid, err := httpx.URLParamUUID(r, "product_id")
	if err != nil {
		return err
	}
	var in ChannelListing
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	cl, err := m.svc.SetChannelListing(r.Context(), tid, id, pid, in, audit.ActorFrom(r.Context()).String())
	if err != nil {
		return err
	}
	return httpx.OK(w, cl)
}

var qtyOne = qty.Int(1)
