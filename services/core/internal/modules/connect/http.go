package connect

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Tenant API /v1/connect (the tenant always comes from the credential). Tokens and secrets are never returned:
// a connection shows its token hint ("••••abcd") and the vault key id only.

// Routes implements module.Router.
func (m *Module) Routes(r chi.Router) {
	read, manage := httpx.Require(PermRead), httpx.Require(PermManage)
	r.With(read).Get("/platforms", httpx.H(m.listPlatforms))
	r.With(read).Get("/connections", httpx.H(m.listConnections))
	r.With(manage).Post("/connections", httpx.H(m.startConnect))
	r.With(manage).Post("/connections/api-key", httpx.H(m.connectAPIKey))
	r.With(read).Get("/connections/{id}", httpx.H(m.getConnection))
	r.With(manage).Patch("/connections/{id}", httpx.H(m.patchConnection))
	r.With(manage).Delete("/connections/{id}", httpx.H(m.disconnect))
	r.With(manage).Post("/connections/{id}/pause", httpx.H(m.pause(true)))
	r.With(manage).Post("/connections/{id}/resume", httpx.H(m.pause(false)))
	r.With(manage).Post("/connections/{id}/reconnect", httpx.H(m.reconnect)) // reconnect.go
	r.With(manage).Post("/connections/{id}/sync", httpx.H(m.syncNow))
	r.With(read).Get("/connections/{id}/health", httpx.H(m.health))
	r.With(read).Get("/connections/{id}/runs", httpx.H(m.listRuns))
	r.With(read).Get("/connections/{id}/webhooks", httpx.H(m.listWebhooks))
	r.With(read).Get("/connections/{id}/links", httpx.H(m.listLinks))
	r.With(read).Get("/connections/{id}/locations", httpx.H(m.listLocations)) // locations.go
	r.With(manage).Post("/connections/{id}/publish", httpx.H(m.publish))
	r.With(manage).Post("/connections/{id}/simulate", httpx.H(m.simulate))
	r.With(read).Get("/connections/{id}/listings/{product_id}", httpx.H(m.getChannelListing))
	r.With(manage).Put("/connections/{id}/listings/{product_id}", httpx.H(m.putChannelListing))
	r.With(manage).Post("/connections/{id}/clearing/settle", httpx.H(m.settleClearing))
	r.With(manage).Patch("/links/{id}", httpx.H(m.patchLink))
	r.With(manage).Post("/links/{id}/confirm", httpx.H(m.confirmLink))
	r.With(manage).Post("/links/{id}/reject", httpx.H(m.rejectLink))
	r.With(read).Get("/orders", httpx.H(m.listOrders))
	r.With(manage).Post("/order-links/{id}/dismiss", httpx.H(m.dismissImport)) // dismiss.go
	r.With(read).Get("/payouts", httpx.H(m.listPayouts))
	r.With(read).Get("/payouts/{id}", httpx.H(m.getPayout))
	r.With(read).Get("/clearing", httpx.H(m.clearing))
	r.With(manage).Post("/orders/{order_id}/ready-to-ship", httpx.H(m.readyToShip))
	r.With(manage).Get("/privacy", httpx.H(m.listPrivacy))
	r.With(manage).Get("/privacy/{id}/export", httpx.H(m.exportPrivacy))
	r.With(read).Get("/alerts", httpx.H(m.listAlerts))
	r.With(manage).Post("/alerts/{id}/resolve", httpx.H(m.resolveAlert))
	r.With(manage).Get("/sourcing/offers", httpx.H(m.searchOffers))
	r.With(manage).Post("/sourcing/import", httpx.H(m.importOffer))
	r.With(manage).Post("/sourcing/orders", httpx.H(m.draftSourcing))
	r.With(read).Get("/sourcing/orders", httpx.H(m.listSourcingOrders))
	r.With(manage).Post("/sourcing/orders/{id}/confirm", httpx.H(m.confirmSourcing))
	r.With(manage).Post("/sourcing/orders/{id}/cancel", httpx.H(m.cancelSourcing))
	m.phase2Routes(r)       // phase2.go: last unit, settlements, assist, channel stock (alpha Phase 2)
	m.consentRoutes(r)      // consent.go: confirm a connect request that came back without its binding cookie
	m.metaRoutes(r)         // meta.go (owned by the Meta engineer)
	m.openPlatformRoutes(r) // open_platform.go (outbound webhooks, MCP)
}

func tenant(r *http.Request) (uuid.UUID, error) { return httpx.TenantID(r.Context()) }

func idParam(r *http.Request) (uuid.UUID, error) { return httpx.URLParamUUID(r, "id") }

func (m *Module) listPlatforms(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	v, err := m.svc.Platforms(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": v, "mode": m.svc.mode()})
}

func (m *Module) listConnections(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	all, err := httpx.QueryBool(r, "include_disconnected", false)
	if err != nil {
		return err
	}
	v, err := m.svc.List(r.Context(), tid, all)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": v})
}

func (m *Module) startConnect(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	var in StartInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	res, err := m.svc.Start(r.Context(), tid, in, audit.ActorFrom(r.Context()).String())
	if err != nil {
		return err
	}
	setBindCookie(w, r, res)
	return httpx.Created(w, res)
}

func (m *Module) getConnection(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	c, err := m.svc.Detail(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) patchConnection(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var p SettingsPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	if _, err := m.svc.UpdateSettings(r.Context(), tid, id, p); err != nil {
		return err
	}
	c, err := m.svc.Detail(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) disconnect(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	c, err := m.svc.Disconnect(r.Context(), tid, id, "disconnected by the owner")
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) pause(paused bool) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		tid, err := tenant(r)
		if err != nil {
			return err
		}
		id, err := idParam(r)
		if err != nil {
			return err
		}
		var in struct {
			Reason string `json:"reason"`
		}
		if r.ContentLength > 0 {
			if err := httpx.Decode(r, &in); err != nil {
				return err
			}
		}
		if _, err := m.svc.SetPaused(r.Context(), tid, id, paused, in.Reason); err != nil {
			return err
		}
		c, err := m.svc.Detail(r.Context(), tid, id)
		if err != nil {
			return err
		}
		return httpx.OK(w, c)
	}
}

// syncNow queues the streams now ("Sync now"); body {"streams": ["orders","inventory","catalog","payouts","fulfillment","sourcing"],
// "retry_failed": true}.
func (m *Module) syncNow(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Streams     []string `json:"streams"`
		Full        bool     `json:"full"`
		RetryFailed bool     `json:"retry_failed"`
	}
	if r.ContentLength > 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	queued, err := m.svc.Resync(r.Context(), tid, id, in.Streams, in.Full, in.RetryFailed, TriggerManual)
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusAccepted, map[string]any{"queued": queued})
}

func (m *Module) health(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	c, err := m.svc.Detail(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, c.Health)
}

func (m *Module) listRuns(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var before *time.Time
	if cursor != "" {
		var t time.Time
		if ok, err := httpx.DecodeCursor(cursor, &t); err != nil || !ok {
			return apperr.BadRequest("invalid_cursor", "invalid cursor")
		}
		before = &t
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	switch status { // ?status= (2026-12-05 review): e.g. only the failed runs
	case "", "running", "succeeded", "partial", "failed", "rate_limited", "skipped":
	default:
		return apperr.Invalid("invalid status", apperr.Field("status", "invalid", "running, succeeded, partial, failed, rate_limited or skipped"))
	}
	var runs []SyncRun
	if err := m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		if _, err := getConn(r.Context(), tx, id, false); err != nil {
			return err
		}
		runs, err = listRuns(r.Context(), tx, id, r.URL.Query().Get("kind"), status, before, limit+1)
		return err
	}); err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(runs, limit, func(s SyncRun) any { return s.StartedAt }))
}

func (m *Module) listWebhooks(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var out []WebhookRow
	if err := m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		// like every other sub-resource: an unknown connection (or another workspace's) is 404, not an empty list
		if _, err := getConn(r.Context(), tx, id, false); err != nil {
			return err
		}
		var err error
		out, err = listInbox(r.Context(), tx, id, 100)
		return err
	}); err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) listLinks(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	status := r.URL.Query().Get("status")
	switch status {
	case "", LinkLinked, LinkProposed, LinkUnmatched, LinkIgnored:
	default:
		return apperr.Invalid("invalid filter", apperr.Field("status", "invalid", "linked, proposed, unmatched or ignored"))
	}
	var out []Link
	if err := m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		if _, err := getConn(r.Context(), tx, id, false); err != nil {
			return err
		}
		var err error
		out, err = listLinks(r.Context(), tx, id, status, 500)
		return err
	}); err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) publish(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		ProductIDs []uuid.UUID `json:"product_ids"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if len(in.ProductIDs) == 0 || len(in.ProductIDs) > 50 {
		return apperr.Invalid("invalid products", apperr.Field("product_ids", "invalid", "1 to 50 product ids"))
	}
	if err := m.svc.d.RefuseIfKilled(r.Context(), tid); err != nil {
		return err
	}
	n, err := m.svc.Publish(r.Context(), tid, id, in.ProductIDs, TriggerManual)
	if err != nil {
		return err
	}
	var links []Link
	_ = m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		links, err = listLinks(r.Context(), tx, id, LinkLinked, 500)
		return err
	})
	return httpx.OK(w, map[string]any{"published": n, "links": links})
}

func (m *Module) patchLink(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var p LinkPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	l, err := m.svc.UpdateLink(r.Context(), tid, id, p)
	if err != nil {
		return err
	}
	return httpx.OK(w, l)
}

func (m *Module) confirmLink(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		ProductID *uuid.UUID `json:"product_id"`
	}
	if r.ContentLength > 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	l, err := m.svc.ConfirmLink(r.Context(), tid, id, in.ProductID)
	if err != nil {
		return err
	}
	return httpx.OK(w, l)
}

func (m *Module) rejectLink(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	l, err := m.svc.UpdateLink(r.Context(), tid, id, LinkPatch{Unlink: true})
	if err != nil {
		return err
	}
	return httpx.OK(w, l)
}

func optUUID(r *http.Request, name string) (*uuid.UUID, error) { return httpx.QueryUUID(r, name) }

func (m *Module) listOrders(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	cid, err := optUUID(r, "connection_id")
	if err != nil {
		return err
	}
	oid, err := optUUID(r, "order_id")
	if err != nil {
		return err
	}
	q := orderLinkQuery{ConnID: cid, OrderID: oid, State: r.URL.Query().Get("state")}
	switch q.State {
	case "", "imported", "failed", "skipped":
	default:
		return apperr.Invalid("invalid state", apperr.Field("state", "invalid", "imported, failed or skipped"))
	}
	// keyset paging: ?limit= (1..200, default 100) & ?cursor= (next_cursor of the previous page)
	limit := 100
	if r.URL.Query().Get("limit") != "" {
		if limit, _, err = httpx.PageParams(r); err != nil {
			return err
		}
	}
	var c orderLinkCursor
	if ok, err := httpx.DecodeCursor(strings.TrimSpace(r.URL.Query().Get("cursor")), &c); err != nil {
		return err
	} else if ok {
		q.After = &c
	}
	q.Limit = limit + 1
	var out []OrderLink
	if err := m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		out, err = queryOrderLinks(r.Context(), tx, q)
		return err
	}); err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(out, limit, func(o OrderLink) any { return orderLinkCursor{At: o.CreatedAt, ID: o.ID} }))
}

func (m *Module) listPayouts(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	cid, err := optUUID(r, "connection_id")
	if err != nil {
		return err
	}
	var out []Payout
	if err := m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		out, err = listPayouts(r.Context(), tx, cid, 100)
		return err
	}); err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) getPayout(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var p Payout
	if err := m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		if p, err = getPayout(r.Context(), tx, id); err != nil {
			return err
		}
		p.Lines, err = payoutLines(r.Context(), tx, id)
		return err
	}); err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) clearing(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	cid, err := optUUID(r, "connection_id")
	if err != nil {
		return err
	}
	v, err := m.svc.Clearing(r.Context(), tid, cid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": v})
}

func (m *Module) settleClearing(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in SettleInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	res, err := m.svc.SettleClearing(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) listAlerts(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	status := r.URL.Query().Get("status")
	if status != "" && status != "open" && status != "resolved" {
		return apperr.Invalid("invalid filter", apperr.Field("status", "invalid", "open or resolved"))
	}
	var out []Alert
	if err := m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		out, err = listAlerts(r.Context(), tx, status, 100)
		return err
	}); err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) resolveAlert(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var a Alert
	if err := m.svc.d.DB.InTenantTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		if a, err = resolveAlert(r.Context(), tx, id, audit.ActorFrom(r.Context()).String(), m.svc.now()); err != nil {
			return err
		}
		return m.svc.audit(r.Context(), tx, "connect.alert.resolved", "connect.oversell_alert", id.String(), nil, a)
	}); err != nil {
		return err
	}
	return httpx.OK(w, a)
}

// simulate drives a simulated connection (simulator mode only): body {"action": "order" | "status" | "refund" |
// "cancel_line" | "payout" | "payout_status" | "inventory" | "auto_orders", "order": SimOrderSpec, "external_order_id":
// "...", "status": "delivered", "amount_minor": 500, "external_variant_id": "...", "every_minutes": 5,
// "external_payout_id": "...", "external_variant_ids": [...]}.
//
//   - refund: the channel pays amount_minor of a collected order back to the buyer (partial refunds add up)
//   - cancel_line: the channel cancels one line (external_variant_id) while the rest still ships
//   - payout: the channel pays out every collected order; "status" (scheduled | in_transit | paid, default paid) is
//     the payout's first status, so a payout that is not final yet can be followed to paid (or failed)
//   - payout_status: the channel moves a payout (scheduled | in_transit | paid | failed); like a real payout status
//     change it sends no webhook: the payouts poll ("Sync now") reads it
//   - inventory: the quantity the channel shows for each variant (read only; the TEST seller centre's stock view)
func (m *Module) simulate(w http.ResponseWriter, r *http.Request) error {
	s := m.svc
	if !s.d.Integr.Simulated() {
		return apperr.NotFound("route", nil)
	}
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Action          string                `json:"action"`
		Order           commerce.SimOrderSpec `json:"order"`
		ExternalOrderID string                `json:"external_order_id"`
		Status          string                `json:"status"`
		EveryMinutes    int                   `json:"every_minutes"`
		ExternalPayout  string                `json:"external_payout_id"`
		VariantIDs      []string              `json:"external_variant_ids"`
		VariantID       string                `json:"external_variant_id"`
		AmountMinor     int64                 `json:"amount_minor"`
		// settlement (P2h): a gateway settlement report the simulated gateway pays (lines as given)
		SettlementID string                    `json:"settlement_id"`
		Lines        []commerce.SettlementLine `json:"lines"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.Action == "inventory" && (len(in.VariantIDs) == 0 || len(in.VariantIDs) > 100) {
		return apperr.Invalid("invalid variants", apperr.Field("external_variant_ids", "invalid", "1 to 100 external variant ids"))
	}
	c, err := s.getConnection(r.Context(), tid, id)
	if err != nil {
		return err
	}
	if c.Mode != "simulator" {
		return apperr.Unprocessable("not_simulated", "only simulated connections can be driven")
	}
	p, err := s.provider(r.Context(), tid, c)
	if err != nil {
		return err
	}
	ctl, ok := commerce.AsSimControl(p)
	if !ok {
		return apperr.Unprocessable("not_simulated", "only simulated connections can be driven")
	}
	ctx := r.Context()
	switch in.Action {
	case "order":
		o, err := ctl.SimulateOrder(ctx, in.Order)
		if err != nil {
			return err
		}
		return httpx.OK(w, map[string]any{"order": redactSim(o)})
	case "status":
		o, err := ctl.SimulateOrderStatus(ctx, in.ExternalOrderID, in.Status)
		if err != nil {
			return err
		}
		return httpx.OK(w, map[string]any{"order": redactSim(o)})
	case "refund": // a partial (or the last) refund on the channel
		o, err := ctl.SimulateRefund(ctx, in.ExternalOrderID, in.AmountMinor)
		if err != nil {
			return err
		}
		return httpx.OK(w, map[string]any{"order": redactSim(o)})
	case "cancel_line": // the channel cancels one line while the rest still ships
		o, err := ctl.SimulateCancelLine(ctx, in.ExternalOrderID, in.VariantID)
		if err != nil {
			return err
		}
		return httpx.OK(w, map[string]any{"order": redactSim(o)})
	case "payout":
		po, err := ctl.SimulatePayoutWith(ctx, in.Status)
		if err != nil {
			return err
		}
		return httpx.OK(w, map[string]any{"payout": po})
	case "payout_status":
		if strings.TrimSpace(in.ExternalPayout) == "" {
			return apperr.Invalid("payout required", apperr.Field("external_payout_id", "required", "the channel's payout id"))
		}
		po, err := ctl.SetPayoutStatus(ctx, in.ExternalPayout, in.Status)
		if err != nil {
			return err
		}
		return httpx.OK(w, map[string]any{"payout": po})
	case "inventory":
		out := make([]map[string]any, 0, len(in.VariantIDs))
		for _, v := range in.VariantIDs {
			q, ok := ctl.ChannelAvailable(v)
			row := map[string]any{"external_variant_id": v, "known": ok}
			if ok {
				row["available"] = q
			}
			out = append(out, row)
		}
		return httpx.OK(w, map[string]any{"data": out})
	case "settlement": // P2h: the simulated gateway settles orders (reported to connect on the next orders poll)
		st, ok := p.(commerce.SimGatewaySettler)
		if !ok || len(in.Lines) == 0 || len(in.Lines) > 500 {
			return apperr.Invalid("invalid settlement", apperr.Field("lines", "invalid", "1 to 500 settlement lines"))
		}
		rep, err := st.SimulateGatewaySettlement(cleanText(in.SettlementID, 100), in.Lines)
		if err != nil {
			return err
		}
		return httpx.OK(w, map[string]any{"settlement": rep})
	case "auto_orders":
		if in.EveryMinutes < 0 || in.EveryMinutes > 1440 {
			return apperr.Invalid("invalid interval", apperr.Field("every_minutes", "out_of_range", "0 to 1440"))
		}
		ctl.SetAutoOrders(time.Duration(in.EveryMinutes) * time.Minute)
		return httpx.OK(w, map[string]any{"every_minutes": in.EveryMinutes})
	}
	return apperr.Invalid("invalid action", apperr.Field("action", "invalid", "order, status, refund, cancel_line, payout, payout_status, inventory or auto_orders"))
}

// redactSim drops the simulated buyer's contact details from API answers (they reach sales through the import).
func redactSim(o commerce.ExternalOrder) commerce.ExternalOrder {
	o.Customer.Phone, o.Customer.Email, o.ShippingAddress.Phone = "", "", ""
	return o
}

// --- sourcing (AliExpress dropshipping) -------------------------------------------------------------------------

func (m *Module) sourcingConn(ctx context.Context, tid uuid.UUID, r *http.Request) (Connection, commerce.Provider, error) {
	cid, err := optUUID(r, "connection_id")
	if err != nil {
		return Connection{}, nil, err
	}
	if cid == nil {
		return Connection{}, nil, apperr.Invalid("connection required", apperr.Field("connection_id", "required", "a sourcing connection"))
	}
	c, err := m.svc.getConnection(ctx, tid, *cid)
	if err != nil {
		return c, nil, err
	}
	if err := m.svc.gate(ctx, tid, c, commerce.CapSourcing, true); err != nil {
		return c, nil, apperr.Unprocessable("sourcing_unavailable", "this connection cannot source products now")
	}
	p, err := m.svc.provider(ctx, tid, c)
	return c, p, err
}

func (m *Module) searchOffers(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	_, p, err := m.sourcingConn(r.Context(), tid, r)
	if err != nil {
		return err
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > 200 {
		return apperr.Invalid("query required", apperr.Field("q", "required", "what to search for"))
	}
	page, err := p.SearchOffers(r.Context(), commerce.OfferQuery{Text: q, Limit: 10})
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": page.Items})
}

// importOffer creates an owletly product from a supplier offer (body {"offer_id", "sku", "price_minor"}): the owner
// sets the selling price; the supplier cost is recorded as an attribute.
func (m *Module) importOffer(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	c, p, err := m.sourcingConn(r.Context(), tid, r)
	if err != nil {
		return err
	}
	var in struct {
		OfferID    string `json:"offer_id"`
		SKU        string `json:"sku"`
		PriceMinor int64  `json:"price_minor"`
		Currency   string `json:"currency"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.OfferID == "" || strings.TrimSpace(in.SKU) == "" || in.PriceMinor <= 0 {
		return apperr.Invalid("invalid import", apperr.Field("offer_id", "required", "offer_id, sku and a positive price_minor are required"))
	}
	off, err := p.GetOffer(r.Context(), in.OfferID)
	if err != nil {
		return err
	}
	cat, err := ports.Get[contracts.Catalog](m.svc.d.Ports)
	if err != nil {
		return err
	}
	imgs := []string{}
	for _, im := range off.Images {
		if strings.HasPrefix(im.URL, "https://") {
			imgs = append(imgs, im.URL)
		}
	}
	// the selling price is what the owner's buyers pay: in the currency the owner names, else the workspace's (the
	// catalog's default). Never the connection's currency, which for a supplier is the one its offers are quoted in
	// (AliExpress: USD by default), nor an assumed BDT (BUG-0490).
	prod, err := cat.CreateProduct(r.Context(), tid, contracts.NewProduct{SKU: strings.TrimSpace(in.SKU), Name: cleanText(off.Title, 200),
		Description: cleanText(off.Description, 2000), Images: imgs, BasePrice: priceIn(in.PriceMinor, in.Currency),
		Attributes: map[string]string{"supplier": cleanText(off.Supplier, 80), "supplier_offer": off.ExternalID,
			"supplier_cost": off.Price.Format(), "source": c.Platform}})
	if err != nil {
		return err
	}
	return httpx.Created(w, map[string]any{"product": prod, "offer": off})
}

var _ = qty.Int
