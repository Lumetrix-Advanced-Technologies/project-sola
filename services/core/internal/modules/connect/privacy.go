package connect

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Privacy requests (ADR-0025 §7; Shopify mandatory compliance webhooks; run 2). A request records ids only — the
// platform's customer id and order ids, never contact details — and is acted on by a job:
//
//	customer_redact        the listed orders' customer data is erased in sales (OrderRedaction) and the crm contacts
//	                       that came only from those orders are erased (ChannelContactErasure)
//	shop_redact            the same for every order of the connection (48 hours after the shop uninstalled owletly)
//	disconnect_erasure     on disconnect: the contacts that came only from this channel are erased (their orders'
//	                       snapshots with them, sales honours crm erasure), and orders without a crm contact are redacted.
//	                       Connecting the same account again before it ran CANCELS it (cancelDisconnectErasure, revive):
//	                       the channel shares those buyers again; once it has run it is never undone
//	customer_data_request  the owner downloads the export package (GET /privacy/{id}/export) and sends it on;
//	                       the download completes the request
//
// Orders, their amounts and books entries always stay (the owner's records). Platforms give 30 days (due_at).

// privacyKind is one of the constants below.
type privacyKind = string

const (
	privacyCustomerRedact privacyKind = "customer_redact"
	privacyShopRedact     privacyKind = "shop_redact"
	privacyDataRequest    privacyKind = "customer_data_request"
	privacyDisconnect     privacyKind = "disconnect_erasure"
)

// PrivacyRequest is the API view of a privacy request.
type PrivacyRequest struct {
	ID                uuid.UUID   `json:"id"`
	ConnectionID      uuid.UUID   `json:"connection_id"`
	Kind              privacyKind `json:"kind"`
	PlatformRequestID string      `json:"platform_request_id,omitempty"`
	CustomerRef       string      `json:"customer_ref,omitempty"`
	ExternalOrderIDs  []string    `json:"external_order_ids"`
	Status            string      `json:"status" ts:"'cancelled' | 'completed' | 'export_ready' | 'failed' | 'received'"` // received | export_ready | completed | failed | cancelled
	OrdersFound       int         `json:"orders_found"`
	OrdersRedacted    int         `json:"orders_redacted"`
	ContactsErased    int         `json:"contacts_erased"`
	ContactsKept      int         `json:"contacts_kept"`
	Error             string      `json:"error,omitempty"`
	DueAt             time.Time   `json:"due_at"`
	ExportedAt        *time.Time  `json:"exported_at,omitempty"`
	CompletedAt       *time.Time  `json:"completed_at,omitempty"`
	// CancelledAt: a disconnect erasure cancelled because the owner connected the same account again before it ran
	// (status cancelled, error says so). Added 2026-12-05.
	CancelledAt *time.Time `json:"cancelled_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

func kindOfTopic(topic string) string {
	switch topic {
	case commerce.TopicCustomerRedact:
		return privacyCustomerRedact
	case commerce.TopicShopRedact:
		return privacyShopRedact
	case commerce.TopicCustomerDataRequest:
		return privacyDataRequest
	}
	return ""
}

// openPrivacyRequest records a request (idempotent per inbox row) and queues its processing.
func (s *service) openPrivacyRequest(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Connection, kind string, inboxID *uuid.UUID,
	req commerce.PrivacyRequest, now time.Time) error {
	ext := []string{}
	for _, e := range req.ExternalOrderIDs {
		if e = cleanText(e, 150); e != "" && len(ext) < 1000 {
			ext = append(ext, e)
		}
	}
	id := ids.New()
	tag, err := tx.Exec(ctx, `INSERT INTO connect.privacy_requests (id, tenant_id, connection_id, kind, inbox_id, platform_request_id,
		customer_ref, external_order_ids, status, due_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,left($6,200),left($7,200),$8,'received',$9,$10,$10) ON CONFLICT DO NOTHING`,
		id, tid, c.ID, kind, inboxID, req.RequestID, req.CustomerExternalID, ext, now.Add(30*24*time.Hour), now)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if err := s.audit(ctx, tx, "connect.privacy.received", "connect.privacy_request", id.String(), nil,
		map[string]any{"connection_id": c.ID, "kind": kind, "orders": len(ext)}); err != nil {
		return err
	}
	return s.enqueue(ctx, tx, tid, JobPrivacy, map[string]any{"request_id": id}, "connect:privacy:"+id.String(), time.Time{})
}

const privacyCols = `id, connection_id, kind, platform_request_id, customer_ref, external_order_ids, status, orders_found, orders_redacted,
	contacts_erased, contacts_kept, error, due_at, exported_at, completed_at, cancelled_at, created_at`

func scanPrivacy(row pgx.Row) (PrivacyRequest, error) {
	var p PrivacyRequest
	err := row.Scan(&p.ID, &p.ConnectionID, &p.Kind, &p.PlatformRequestID, &p.CustomerRef, &p.ExternalOrderIDs, &p.Status, &p.OrdersFound,
		&p.OrdersRedacted, &p.ContactsErased, &p.ContactsKept, &p.Error, &p.DueAt, &p.ExportedAt, &p.CompletedAt, &p.CancelledAt, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, apperr.NotFound("privacy request", nil)
	}
	if p.ExternalOrderIDs == nil {
		p.ExternalOrderIDs = []string{}
	}
	return p, err
}

func getPrivacy(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (PrivacyRequest, error) {
	q := `SELECT ` + privacyCols + ` FROM connect.privacy_requests WHERE id=$1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanPrivacy(tx.QueryRow(ctx, q, id))
}

// privacyOrders resolves a request's owletly orders (sales order ids) from the connection's order links.
func privacyOrders(ctx context.Context, tx pgx.Tx, p PrivacyRequest) ([]uuid.UUID, error) {
	q := `SELECT order_id FROM connect.order_links WHERE connection_id=$1 AND order_id IS NOT NULL`
	args := []any{p.ConnectionID}
	switch p.Kind {
	case privacyCustomerRedact, privacyDataRequest:
		if len(p.ExternalOrderIDs) == 0 {
			return nil, nil
		}
		q += ` AND external_order_id = ANY($2)`
		args = append(args, p.ExternalOrderIDs)
	}
	rows, err := tx.Query(ctx, q+` ORDER BY created_at LIMIT 5000`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// ProcessPrivacy acts on one request (job connect.privacy_request).
func (s *service) ProcessPrivacy(ctx context.Context, tid, id uuid.UUID) error {
	var p PrivacyRequest
	var orderIDs []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if p, err = getPrivacy(ctx, tx, id, false); err != nil {
			return err
		}
		orderIDs, err = privacyOrders(ctx, tx, p)
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if p.Status != "received" {
		return nil
	}
	c, err := s.connFor(ctx, tid, p.ConnectionID)
	if err != nil {
		return err
	}
	now := s.now()
	if p.Kind == privacyDisconnect {
		return s.processDisconnectErasure(ctx, tid, p.ID, c)
	}
	if p.Kind == privacyDataRequest { // the owner sends the export package on (the download completes it)
		return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE connect.privacy_requests SET status='export_ready', orders_found=$2, updated_at=$3 WHERE id=$1`,
				p.ID, len(orderIDs), now)
			return err
		})
	}
	redacted, erased, kept, err := s.erasePrivacy(ctx, tid, p, c, orderIDs)
	if err != nil {
		return s.failPrivacy(ctx, tid, p, err)
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		return s.completePrivacy(ctx, tx, tid, p, c, len(orderIDs), redacted, erased, kept, now)
	})
}

// processDisconnectErasure runs a disconnect erasure in ONE transaction that holds the connection (FOR SHARE) and
// the request (FOR UPDATE), in the lock order of reviveConnection (connection, then its requests), with the crm and
// sales port calls joined to it (2026-12-05 review). Before, the job checked the connection, erased in separate
// transactions and then marked the request completed: a revive committing in between cancelled the request and the
// job still erased the buyers and overwrote "cancelled" with "completed". Now a revive waits for a running erasure
// (which then stays done) or the erasure waits for the revive (and is cancelled); a failure rolls the erasure back
// and is recorded on the request for the job's retry.
func (s *service) processDisconnectErasure(ctx context.Context, tid, id uuid.UUID, c Connection) error {
	var (
		p     PrivacyRequest
		cause error
	)
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		var status string
		if err := tx.QueryRow(tctx, `SELECT status FROM connect.connections WHERE id=$1 FOR SHARE`, c.ID).Scan(&status); err != nil {
			return err
		}
		var err error
		if p, err = getPrivacy(tctx, tx, id, true); err != nil {
			return err
		}
		if p.Status != "received" { // cancelled by a revive that committed first, or done by another run
			return nil
		}
		now := s.now()
		if status != StatusDisconnected {
			// the owner connected the same account again before the erasure ran (revive cancels it in its own
			// transaction; this covers a request it did not see): nothing is erased
			_, err := cancelDisconnectErasure(tctx, tx, s, c.ID, now)
			return err
		}
		orderIDs, err := privacyOrders(tctx, tx, p)
		if err != nil {
			return err
		}
		redacted, erased, kept, err := s.erasePrivacy(tctx, tid, p, c, orderIDs)
		if err != nil {
			cause = err
			return err
		}
		return s.completePrivacy(tctx, tx, tid, p, c, len(orderIDs), redacted, erased, kept, now)
	})
	if cause != nil { // rolled back: record the error (outside the rolled back transaction) for the retry
		return s.failPrivacy(ctx, tid, p, cause)
	}
	if apperr.IsNotFound(err) {
		return nil
	}
	return err
}

// erasePrivacy erases the crm contacts that came only from the request's orders and redacts its orders (a disconnect
// erasure: only the orders without a crm contact). ctx may carry the caller's transaction (db.WithTx).
func (s *service) erasePrivacy(ctx context.Context, tid uuid.UUID, p PrivacyRequest, c Connection, orderIDs []uuid.UUID) (redacted, erased, kept int, err error) {
	if len(orderIDs) == 0 {
		return 0, 0, 0, nil
	}
	reason := c.Platform + " " + p.Kind
	if er, err := ports.Get[contracts.ChannelContactErasure](s.d.Ports); err == nil {
		res, err := er.EraseChannelContacts(ctx, tid, contracts.EraseChannelContactsInput{OrderIDs: orderIDs, Reason: reason})
		if err != nil {
			return 0, 0, 0, err
		}
		erased, kept = len(res.Erased), res.Kept
	}
	red, err := ports.Get[contracts.OrderRedaction](s.d.Ports)
	if err != nil {
		return 0, erased, kept, nil
	}
	targets := orderIDs
	if p.Kind == privacyDisconnect { // only what came from the channel alone: orders without a crm contact
		targets = s.ordersWithoutContact(ctx, tid, orderIDs)
	}
	for start := 0; start < len(targets); start += 1000 {
		end := min(start+1000, len(targets))
		e, sch, err := red.RedactOrders(ctx, tid, targets[start:end], reason)
		if err != nil {
			return 0, 0, 0, err
		}
		redacted += e + sch
	}
	return redacted, erased, kept, nil
}

// completePrivacy marks an erasure request completed in tx (audited, ids and counts only) and publishes it.
func (s *service) completePrivacy(ctx context.Context, tx pgx.Tx, tid uuid.UUID, p PrivacyRequest, c Connection, found, redacted, erased, kept int, now time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE connect.privacy_requests SET status='completed', orders_found=$2, orders_redacted=$3,
		contacts_erased=$4, contacts_kept=$5, error='', completed_at=$6, updated_at=$6 WHERE id=$1`,
		p.ID, found, redacted, erased, kept, now); err != nil {
		return err
	}
	if err := s.audit(ctx, tx, "connect.privacy.completed", "connect.privacy_request", p.ID.String(), nil,
		map[string]any{"kind": p.Kind, "orders": found, "orders_redacted": redacted, "contacts_erased": erased, "contacts_kept": kept}); err != nil {
		return err
	}
	return s.publish(ctx, tx, tid, contracts.EventConnectPrivacy, p.ID.String(), contracts.PrivacyEvent{RequestID: p.ID,
		ConnectionID: c.ID, Platform: c.Platform, Kind: p.Kind, OrdersRedacted: redacted, ContactsErased: erased, ContactsKept: kept})
}

// cancelDisconnectErasure cancels the disconnect erasures of a connection that have not run yet (status received),
// in tx: the owner connected the same account again (revive.go) — the channel shares those buyers again, so they are
// not erased. Audited per request (ids and counts only). Returns how many were cancelled. An erasure that already ran
// stays done (what the owner was told when disconnecting: "buyers who came only from it are erased").
func cancelDisconnectErasure(ctx context.Context, tx pgx.Tx, s *service, connID uuid.UUID, now time.Time) (int, error) {
	rows, err := tx.Query(ctx, `UPDATE connect.privacy_requests SET status='cancelled', cancelled_at=$3,
		error='cancelled: the account was connected again before the erasure ran', updated_at=$3
		WHERE connection_id=$1 AND kind=$2 AND status='received' RETURNING id`, connID, privacyDisconnect, now)
	if err != nil {
		return 0, err
	}
	cancelled, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, err
	}
	for _, id := range cancelled {
		if err := s.audit(ctx, tx, "connect.privacy.cancelled", "connect.privacy_request", id.String(), map[string]any{"status": "received"},
			map[string]any{"connection_id": connID, "kind": privacyDisconnect, "reason": "connected again"}); err != nil {
			return 0, err
		}
	}
	return len(cancelled), nil
}

// ordersWithoutContact keeps the orders that have no crm contact (masked buyers): nobody else holds their data.
func (s *service) ordersWithoutContact(ctx context.Context, tid uuid.UUID, orderIDs []uuid.UUID) []uuid.UUID {
	orders, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return nil
	}
	var out []uuid.UUID
	for _, id := range orderIDs {
		if o, err := orders.GetOrder(ctx, tid, id); err == nil && o.ContactID == nil {
			out = append(out, id)
		}
	}
	return out
}

func (s *service) failPrivacy(ctx context.Context, tid uuid.UUID, p PrivacyRequest, cause error) error {
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE connect.privacy_requests SET error=left($2,300), updated_at=$3 WHERE id=$1`, p.ID,
			apperr.From(cause).Code+": "+apperr.From(cause).Message, s.now())
		return err
	})
	return cause // retried by the job
}

// privacyFromWebhook turns a verified privacy webhook into a request (its body is still in the inbox).
func (s *service) privacyFromWebhook(ctx context.Context, tid uuid.UUID, c Connection, w WebhookRow) error {
	kind := kindOfTopic(w.Topic)
	if kind == "" {
		return nil
	}
	req := commerce.PrivacyRequest{Topic: w.Topic}
	var body []byte
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT body FROM connect.webhook_inbox WHERE id=$1`, w.ID).Scan(&body)
	}); err != nil {
		return err
	}
	if v, ok := s.d.Integr.CommerceVerifier(c.Platform); ok && len(body) > 0 {
		if s.d.Integr.Simulated() {
			v = s.d.Integr.CommerceSimulator()
		}
		if dec, ok := v.(commerce.PrivacyDecoder); ok {
			r, err := dec.DecodePrivacy(w.Topic, body)
			if err != nil {
				return apperr.Unprocessable("privacy_undecodable", "the privacy request body cannot be read")
			}
			req = r
		}
	} else if len(body) == 0 && kind != privacyShopRedact {
		return apperr.Unprocessable("privacy_body_gone", "the privacy request body was already deleted; ask the platform to send it again")
	}
	wid := w.ID
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.openPrivacyRequest(ctx, tx, tid, c, kind, &wid, req, s.now()) })
}

// PrivacyExport is the export package of a customer data request: what owletly holds about the listed orders.
type PrivacyExport struct {
	Request PrivacyRequest            `json:"request"`
	Orders  []contracts.OrderSnapshot `json:"orders"`
	Note    string                    `json:"note"`
}

// ExportPrivacy builds the export package for the owner and completes the request (audited without PII).
func (s *service) ExportPrivacy(ctx context.Context, tid, id uuid.UUID, actor string) (PrivacyExport, error) {
	var p PrivacyRequest
	var orderIDs []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if p, err = getPrivacy(ctx, tx, id, false); err != nil {
			return err
		}
		orderIDs, err = privacyOrders(ctx, tx, p)
		return err
	}); err != nil {
		return PrivacyExport{}, err
	}
	if p.Kind != privacyDataRequest {
		return PrivacyExport{}, apperr.Unprocessable("not_a_data_request", "only customer data requests have an export package")
	}
	orders, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return PrivacyExport{}, err
	}
	out := PrivacyExport{Request: p, Orders: []contracts.OrderSnapshot{},
		Note: "Customer data Owletly holds for these channel orders. Send it to the store owner / customer through the platform; Owletly keeps no other copy of the channel's customer data."}
	for _, oid := range orderIDs {
		o, err := orders.GetOrder(ctx, tid, oid)
		if err != nil {
			if apperr.IsNotFound(err) {
				continue
			}
			return PrivacyExport{}, err
		}
		out.Orders = append(out.Orders, o)
	}
	now := s.now()
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE connect.privacy_requests SET status='completed', exported_at=coalesce(exported_at,$2),
			exported_by=left($3,200), completed_at=coalesce(completed_at,$2), orders_found=$4, updated_at=$2 WHERE id=$1`,
			p.ID, now, actor, len(out.Orders)); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "connect.privacy.exported", "connect.privacy_request", p.ID.String(), nil,
			map[string]any{"orders": len(out.Orders)}); err != nil {
			return err
		}
		if p.Status == "completed" {
			return nil
		}
		c, err := getConn(ctx, tx, p.ConnectionID, false)
		if err != nil {
			return err
		}
		return s.publish(ctx, tx, tid, contracts.EventConnectPrivacy, p.ID.String(), contracts.PrivacyEvent{RequestID: p.ID,
			ConnectionID: c.ID, Platform: c.Platform, Kind: p.Kind})
	}); err != nil {
		return PrivacyExport{}, err
	}
	out.Request.Status, out.Request.ExportedAt = "completed", &now
	return out, nil
}

// --- routes -----------------------------------------------------------------------------------------------------

func (m *Module) listPrivacy(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	cid, err := optUUID(r, "connection_id")
	if err != nil {
		return err
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	switch status {
	case "", "received", "export_ready", "completed", "failed", "cancelled":
	default:
		return apperr.Invalid("invalid filter", apperr.Field("status", "invalid", "received, export_ready, completed, failed or cancelled"))
	}
	out := []PrivacyRequest{}
	if err := m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT `+privacyCols+` FROM connect.privacy_requests WHERE ($1::uuid IS NULL OR connection_id=$1)
			AND ($2 = '' OR status = $2) ORDER BY created_at DESC, id DESC LIMIT 100`, cid, status)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanPrivacy(rows)
			if err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) exportPrivacy(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	out, err := m.svc.ExportPrivacy(r.Context(), tid, id, audit.ActorFrom(r.Context()).String())
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	return httpx.OK(w, out)
}
