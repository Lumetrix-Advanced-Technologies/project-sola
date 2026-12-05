package connect

import (
	"net/http"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Tenant API of outbound webhooks (/v1/connect, tenant from the credential): reads need connect.webhook.read,
// changes connect.webhook.manage (an API key also needs its webhooks:manage scope). Secrets are returned once, on
// create and rotate (Cache-Control: no-store), and never again.

func (m *Module) opReady() error {
	if m.op == nil {
		return apperr.Unavailable("open_platform_unavailable", "the open platform is not initialised")
	}
	return nil
}

func (m *Module) listWebhookEventTypes(w http.ResponseWriter, r *http.Request) error {
	return httpx.OK(w, map[string]any{"data": webhookCatalog, "api_version": WebhookAPIVersion,
		"signature": map[string]any{"header": WebhookSignatureHeader, "scheme": "t=<unix>,v1=<hex HMAC-SHA256(secret, \"<t>.<raw body>\")>",
			"event_id_header": WebhookEventIDHeader}})
}

func (m *Module) listWebhookEndpoints(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	if err := m.opReady(); err != nil {
		return err
	}
	v, err := m.op.ListEndpoints(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": v, "enabled": m.d.Flags.Enabled(r.Context(), tid, FlagOpenWebhooks)})
}

func (m *Module) createWebhookEndpoint(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	if err := m.opReady(); err != nil {
		return err
	}
	var in EndpointInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.op.CreateEndpoint(r.Context(), tid, in, audit.ActorFrom(r.Context()).String())
	if err != nil {
		return err
	}
	httpx.NoReplay(w, r) // the signing secret is shown once and never stored, not even for an idempotent replay
	return httpx.Created(w, out)
}

func (m *Module) getWebhookEndpoint(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if err := m.opReady(); err != nil {
		return err
	}
	v, err := m.op.GetEndpoint(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) patchWebhookEndpoint(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if err := m.opReady(); err != nil {
		return err
	}
	var in EndpointInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.op.UpdateEndpoint(r.Context(), tid, id, in, audit.ActorFrom(r.Context()).String())
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) deleteWebhookEndpoint(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if err := m.opReady(); err != nil {
		return err
	}
	if err := m.op.DeleteEndpoint(r.Context(), tid, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) rotateWebhookSecret(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if err := m.opReady(); err != nil {
		return err
	}
	out, err := m.op.RotateSecret(r.Context(), tid, id)
	if err != nil {
		return err
	}
	httpx.NoReplay(w, r) // the signing secret is shown once and never stored, not even for an idempotent replay
	return httpx.OK(w, out)
}

func (m *Module) testWebhookEndpoint(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if err := m.opReady(); err != nil {
		return err
	}
	d, err := m.op.SendTest(r.Context(), tid, id, audit.ActorFrom(r.Context()).String())
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusAccepted, d)
}

func (m *Module) listWebhookDeliveries(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if err := m.opReady(); err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	switch status {
	case "", deliveryPending, deliverySucceeded, deliveryFailed, deliveryCancelled:
	default:
		return apperr.Invalid("invalid filter", apperr.Field("status", "invalid", "pending, succeeded, failed or cancelled"))
	}
	var after deliveryCursor
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	var ap *deliveryCursor
	if has {
		ap = &after
	}
	rows, err := m.op.ListDeliveries(r.Context(), tid, id, status, limit+1, ap)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(d WebhookDelivery) any { return deliveryCursor{At: d.CreatedAt, ID: d.ID} }))
}

func (m *Module) getWebhookDelivery(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if err := m.opReady(); err != nil {
		return err
	}
	d, err := m.op.GetDelivery(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, d)
}

func (m *Module) replayWebhookDelivery(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if err := m.opReady(); err != nil {
		return err
	}
	d, err := m.op.Replay(r.Context(), tid, id, audit.ActorFrom(r.Context()).String())
	if err != nil {
		return err
	}
	return httpx.Created(w, d)
}
