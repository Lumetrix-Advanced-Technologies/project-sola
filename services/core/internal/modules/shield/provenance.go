package shield

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// Network provenance (P2v, 2026-12-07; D-746, NEW-13).
//
// The Owletly network learns only from orders taken on Owletly's own surfaces — closer conversations, checkout links,
// live sessions, POS, manual and web orders — and, when the merchant says it shows the network notice there
// (setting network_share_woocommerce), from its own WooCommerce shop. Orders imported from Shopify, Daraz, Amazon,
// the Meta catalog, Whop, Google or any other platform channel stay merchant-local: their outcomes still count in
// the merchant's own history (Dl, Rl) and the merchant still receives network signals for them (give-to-get is about
// what it contributes), but nothing about them reaches other merchants. The platforms' terms let their data serve
// that merchant only (Shopify API terms 2026-02-27, Amazon's data-protection policy, Meta's platform terms).
//
// shield.order_origins records each order's provenance when shield first learns from it (an outcome or an assessment
// that records a placement). Orders recorded before 2026-12-07 are classified by the job shield.network_provenance
// (hourly and at start-up; ops action shield.withdraw_platform_contributions runs it now): it asks sales for each
// order and withdraws the workspace's network rows of every order that may not be there (outcomes and placements;
// shield.net_withdraw_orders). An order sales no longer has is "unknown" and withdrawn too (fail closed).

// OriginOwletly is the provenance of an order taken on one of Owletly's own surfaces.
const OriginOwletly = contracts.ProvenanceOwletly

// originUnknown: sales no longer has the order (or never did); never shared.
const originUnknown = "unknown"

// JobNetworkProvenance classifies unclassified orders and withdraws platform orders' network rows.
const JobNetworkProvenance = "shield.network_provenance"

// ActWithdrawPlatform runs the provenance pass now (all workspaces, or one).
const ActWithdrawPlatform = "shield.withdraw_platform_contributions"

// provenanceBatch bounds one workspace's pass (the job runs again while work is left).
const provenanceBatch = 500

// networkOrigin is where an order was taken: OriginOwletly or the platform id of the channel it was imported from.
// The rule is contracts.OrderOrigin, which the training-data programme derives its provenance from too (beta D5).
func networkOrigin(o contracts.OrderSnapshot) string {
	return contracts.OrderOrigin(o.Channel, o.Source)
}

// originOfInput is the provenance of a port assessment (no order snapshot): a marketplace channel is never shared.
func originOfInput(ch contracts.Channel) string {
	if ch == contracts.ChannelMarketplace {
		return string(contracts.ChannelMarketplace)
	}
	return OriginOwletly
}

// networkEligible reports whether an order of that provenance, taken under that shopper notice version, may reach
// the network: an Owletly-native order (or one from the merchant's own WooCommerce shop showing the notice) whose
// shopper was shown the fraud-check notice in the version recorded as current (D-1686, notice.go).
func networkEligible(origin, notice string, cfg Settings) bool {
	if !noticeCurrent(notice, cfg) {
		return false
	}
	switch origin {
	case OriginOwletly:
		return true
	case originWooCommerce: // the merchant's own shop, with the network notice shown on it
		return cfg.NetworkShareWooCommerce
	}
	return false
}

// originWooCommerce is the provenance of an order imported from the merchant's own WooCommerce shop.
const originWooCommerce = "woocommerce"

// originOf resolves an order's provenance from the event snapshot, or from sales when the event has none.
// An order sales cannot find is originUnknown (never shared).
func (s *service) originOf(ctx context.Context, tenantID uuid.UUID, p salesOrderEvent) (string, contracts.OrderSnapshot, error) {
	if p.Snapshot.ID != uuid.Nil {
		return networkOrigin(p.Snapshot), p.Snapshot, nil
	}
	op, err := s.orders()
	if err != nil {
		return "", contracts.OrderSnapshot{}, err // retried: sales will be back
	}
	o, err := op.GetOrder(sysCtx(ctx), tenantID, p.OrderID)
	if apperr.IsNotFound(err) {
		return originUnknown, contracts.OrderSnapshot{}, nil
	}
	if err != nil {
		return "", contracts.OrderSnapshot{}, err
	}
	return networkOrigin(o), o, nil
}

// putOrigin records an order's provenance and the shopper notice it was taken under (first writer wins; returns the
// stored row's network flag).
func (store) putOrigin(ctx context.Context, tx pgx.Tx, tenantID, orderID uuid.UUID, origin, notice string, network bool, by string, now time.Time) (bool, error) {
	var stored bool
	err := tx.QueryRow(ctx, `INSERT INTO shield.order_origins (tenant_id, order_id, origin, notice_version, network, classified_by, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (tenant_id, order_id) DO UPDATE SET origin = shield.order_origins.origin
		RETURNING network`, tenantID, orderID, origin, notice, network, by, now).Scan(&stored)
	return stored, err
}

// originRow is one classified order.
type originRow struct {
	Origin  string
	Notice  string // the shopper notice version it was taken under ("" none)
	Network bool
}

func (store) origins(ctx context.Context, tx pgx.Tx, orderIDs []uuid.UUID) (map[uuid.UUID]originRow, error) {
	out := make(map[uuid.UUID]originRow, len(orderIDs))
	if len(orderIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT order_id, origin, notice_version, network FROM shield.order_origins WHERE order_id = ANY($1)`, orderIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var r originRow
		if err := rows.Scan(&id, &r.Origin, &r.Notice, &r.Network); err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rows.Err()
}

// unclassifiedOrders lists orders shield learned from (outcomes, network-recorded assessments) without provenance.
func (store) unclassifiedOrders(ctx context.Context, tx pgx.Tx, limit int) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT order_id FROM (
			SELECT o.order_id FROM shield.local_outcomes o
			 WHERE NOT EXISTS (SELECT 1 FROM shield.order_origins g WHERE g.tenant_id = o.tenant_id AND g.order_id = o.order_id)
			UNION
			SELECT a.order_id FROM shield.assessments a
			 WHERE a.trigger IN ('order','port')
			   AND NOT EXISTS (SELECT 1 FROM shield.order_origins g WHERE g.tenant_id = a.tenant_id AND g.order_id = a.order_id)
		) t ORDER BY order_id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (store) netWithdrawOrders(ctx context.Context, tx pgx.Tx, contributor string, orderKeys []string) (int64, error) {
	if len(orderKeys) == 0 {
		return 0, nil
	}
	var n int64
	err := tx.QueryRow(ctx, `SELECT shield.net_withdraw_orders($1, $2)`, contributor, orderKeys).Scan(&n)
	return n, err
}

// provenanceDue lists the workspaces with unclassified orders (SECURITY DEFINER, ids and counts only).
func (s *service) provenanceDue(ctx context.Context) (map[uuid.UUID]int64, error) {
	out := map[uuid.UUID]int64{}
	err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id, pending FROM shield.provenance_due()`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t uuid.UUID
			var n int64
			if err := rows.Scan(&t, &n); err != nil {
				return err
			}
			out[t] = n
		}
		return rows.Err()
	})
	return out, err
}

// ProvenanceResult is what one provenance pass did.
type ProvenanceResult struct {
	Workspaces int   `json:"workspaces"`
	Classified int   `json:"classified"`
	Platform   int   `json:"platform_orders"` // classified as not shareable
	Withdrawn  int64 `json:"withdrawn_network_rows"`
	Pending    int64 `json:"pending"` // unclassified orders seen (dry run) or left for the next pass
	DryRun     bool  `json:"dry_run"`
}

// runNetworkProvenance is the job: every workspace with unclassified orders, one batch each; re-queued while work is left.
// The same pass labels shield's rows written before migration 0047 with their order's branch (labelBranches,
// BUG-1460) and queues shield.label_branches for what one run could not finish.
func (s *service) runNetworkProvenance(ctx context.Context, _ jobs.Job) error {
	r, err := s.provenancePass(ctx, nil, false)
	if err == nil && (r.Withdrawn > 0 || r.Classified > 0) {
		s.d.Log.Info("shield: network provenance", "workspaces", r.Workspaces, "classified", r.Classified,
			"platform_orders", r.Platform, "withdrawn", r.Withdrawn, "pending", r.Pending)
	}
	if err != nil {
		return err
	}
	n, left, err := s.labelBranches(ctx, nil)
	if n > 0 {
		s.d.Log.Info("shield: rows labelled with their order's branch", "orders", n, "workspaces_left", len(left))
	}
	if err != nil {
		return err
	}
	return s.continueLabelling(ctx, left) // a backlog is finished by shield.label_branches, not by the next hour
}

// provenancePass classifies up to provenanceBatch orders per workspace (one workspace when tenantID is set).
func (s *service) provenancePass(ctx context.Context, tenantID *uuid.UUID, dryRun bool) (ProvenanceResult, error) {
	res := ProvenanceResult{DryRun: dryRun}
	due, err := s.provenanceDue(ctx)
	if err != nil {
		return res, fmt.Errorf("shield: provenance due: %w", err)
	}
	for tid, n := range due {
		if tenantID != nil && tid != *tenantID {
			continue
		}
		res.Workspaces++
		if dryRun {
			res.Pending += n
			continue
		}
		c, p, w, err := s.classifyTenant(sysCtx(ctx), tid)
		if err != nil {
			return res, err
		}
		res.Classified += c
		res.Platform += p
		res.Withdrawn += w
		if int64(c) < n {
			res.Pending += n - int64(c)
		}
	}
	return res, nil
}

// classifyTenant classifies one batch of a workspace's unclassified orders and withdraws the network rows of those
// that may not be there. The withdrawal runs whatever the workspace's participation today: it may have contributed
// them while it participated.
func (s *service) classifyTenant(ctx context.Context, tenantID uuid.UUID) (classified, platform int, withdrawn int64, err error) {
	var orderIDs []uuid.UUID
	if err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var e error
		orderIDs, e = s.st.unclassifiedOrders(ctx, tx, provenanceBatch)
		return e
	}); err != nil || len(orderIDs) == 0 {
		return 0, 0, 0, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return 0, 0, 0, err
	}
	op, err := s.orders()
	if err != nil {
		return 0, 0, 0, err
	}
	origins := make(map[uuid.UUID]string, len(orderIDs))
	notices := make(map[uuid.UUID]string, len(orderIDs))
	for _, id := range orderIDs { // sales and checkout read outside shield's transaction
		o, gerr := op.GetOrder(ctx, tenantID, id)
		switch {
		case apperr.IsNotFound(gerr):
			origins[id] = originUnknown
		case gerr != nil:
			return 0, 0, 0, gerr
		default:
			origins[id] = networkOrigin(o)
		}
		if notices[id], err = s.noticeOf(ctx, tenantID, id, origins[id], cfg); err != nil {
			return 0, 0, 0, err
		}
	}
	contributor := contributorKey(s.d.Config.PIIPepper, tenantID)
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		for _, id := range orderIDs {
			origin, notice := origins[id], notices[id]
			ok := networkEligible(origin, notice, cfg)
			var n int64
			if !ok {
				platform++
				var e error
				if n, e = s.st.netWithdrawOrders(ctx, tx, contributor, []string{orderKey(s.d.Config.PIIPepper, id)}); e != nil {
					return e
				}
				withdrawn += n
			}
			if _, e := tx.Exec(ctx, `INSERT INTO shield.order_origins (tenant_id, order_id, origin, notice_version, network, classified_by, withdrawn, created_at)
				VALUES ($1,$2,$3,$4,$5,'provenance',$6,$7) ON CONFLICT (tenant_id, order_id) DO NOTHING`, tenantID, id, origin, notice, ok, n, s.now()); e != nil {
				return e
			}
			classified++
		}
		return nil
	})
	return classified, platform, withdrawn, err
}
