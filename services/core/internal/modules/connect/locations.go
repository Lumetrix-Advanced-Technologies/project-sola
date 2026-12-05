package connect

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Channel locations (run 4, 2026-12-05): GET /v1/connect/connections/{id}/locations lists the merchant's stock
// locations on the channel (Shopify; the simulator plays two) with the owletly warehouse each is mapped to in the
// connection's location_map (PATCH /connections/{id} {"location_map": {<location id>: <warehouse id>}}). Platforms
// without locations answer supported false and no rows. A stopped connection (disconnected, killed) answers 409 /
// 503 like every live read; a platform error passes through (401 reconnect_required, 429, 502).

// LocationView is a channel location and its mapping.
type LocationView struct {
	commerce.Location
	WarehouseID *uuid.UUID `json:"warehouse_id,omitempty"` // location_map; nil = not mapped (stock of the default warehouse)
}

// LocationsResult answers GET /connections/{id}/locations.
type LocationsResult struct {
	Supported bool           `json:"supported"`
	Data      []LocationView `json:"data"`
	// DefaultWarehouseID is the connection's warehouse_id setting (unmapped locations push its stock).
	DefaultWarehouseID *uuid.UUID `json:"default_warehouse_id,omitempty"`
}

// Locations lists a connection's channel locations.
func (s *service) Locations(ctx context.Context, tid, id uuid.UUID) (LocationsResult, error) {
	out := LocationsResult{Data: []LocationView{}}
	c, err := s.getConnection(ctx, tid, id)
	if err != nil {
		return out, err
	}
	out.DefaultWarehouseID = c.Settings.WarehouseID
	if err := s.liveRead(ctx, tid, c); err != nil {
		return out, err
	}
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return out, err
	}
	ll, ok := p.(commerce.LocationLister)
	if !ok {
		return out, nil
	}
	locs, err := ll.ListLocations(ctx)
	if errors.Is(err, commerce.ErrUnsupported) {
		return out, nil // the platform keeps no stock per location
	}
	if err != nil {
		return out, err
	}
	out.Supported = true
	for _, l := range locs {
		v := LocationView{Location: l}
		if w, ok := c.Settings.LocationMap[l.ExternalID]; ok {
			w := w
			v.WarehouseID = &w
		}
		out.Data = append(out.Data, v)
	}
	return out, nil
}

func (m *Module) listLocations(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	res, err := m.svc.Locations(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

// liveRead refuses a live platform call for a connection that cannot make one.
func (s *service) liveRead(ctx context.Context, tid uuid.UUID, c Connection) error {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return err
	}
	switch {
	case c.Status == StatusDisconnected:
		return apperr.Conflict("connection_disconnected", "this connection was disconnected")
	case c.OpsKilled:
		return apperr.Unavailable("connection_killed", "this connection is stopped by operations")
	case !s.platformEnabled(ctx, tid, c.Platform):
		return apperr.Unavailable("platform_disabled", "this platform is switched off by operations").WithMeta("platform", c.Platform)
	}
	return nil
}
