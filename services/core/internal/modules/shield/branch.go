package shield

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// Branch scope on shield's own lists (public beta B2 follow-up, BUG-1460; migration 0047). Every assessment and
// verification is written with its order's branch (orderBranch, rowBranch); voice calls and advance payments are
// listed under their verification's. GET /v1/shield/assessments, /verifications, /voice-calls and /advance-payments
// narrow a branch-scoped caller to their branches (httpx.BranchScope, http.go branches), and the single reads (an
// assessment, a call, an advance payment, an order's shield view) refuse another branch's order with 403
// branch_forbidden (checkOrderBranch). A row without a branch is never listed for a scoped caller: rows written before
// 0047 wait for labelBranches, which the hourly shield.network_provenance pass runs (and once at start-up, continued
// by shield.label_branches while a backlog is left), reading each order's branch through sales' contracts.Orders port.
// A single read whose order has no labelled shield row asks sales for the branch as the caller instead, so an order
// shield never assessed (a prepaid one booked through dispatch) or not yet labelled opens for its own branch's manager
// and stays refused to the others. A "port" assessment (contracts.Risk.Assess, which requires an order id) is written
// with its order's branch when sales hands the order over (portBranch) and is otherwise labelled like the others
// (migration 0048). The workspace-wide figures (GET /stats, /calibration) have no branch form and are refused to a
// scoped caller (BUG-1502); shield's dispatch (shipments) is not yet branch-aware, and the customer reports
// (GET /blacklist) are workspace-wide by design: one active report per phone number for the whole workspace, weighing
// on every branch's orders from it (identity.md §8).

// labelBranchBatch bounds the orders one page reads; labelBranchPages the pages one run reads per workspace and
// labelBranchBudget the wall time of one run (sales is read one order at a time, inside the job's 10-minute timeout).
// A workspace a run leaves unfinished is carried in the follow-up job shield.label_branches with the order id it
// stopped at (BUG-1460 review), so a large backlog is labelled in minutes, not over days of hourly passes. Each sweep
// starts at the hourly pass and walks every workspace's unlabelled rows once in order id order: an order sales does
// not find stays unlabelled and is read again only by the next hour's sweep, so it can never keep the follow-up
// running. Variables so the tests can shrink them.
var (
	labelBranchBatch  = 200
	labelBranchPages  = 25
	labelBranchBudget = 4 * time.Minute
)

// JobLabelBranches continues a labelling sweep the hourly pass could not finish (payload labelSweep).
const JobLabelBranches = "shield.label_branches"

// labelSweep is the follow-up's payload: the workspaces still to label, each keyed by its id at the top level, and
// the order id each one stopped at. Top-level keys let the coalesced requests merge workspace by workspace
// (jobs.Job.MergePayload): the hourly pass's new sweep and a running follow-up's continuation both survive, whichever
// lands last (BUG-1460 review); for a workspace both name, the later cursor wins, and the walk still reaches its end.
type labelSweep map[uuid.UUID]uuid.UUID

// labelBranches labels the rows without a branch (BUG-1460): every workspace that has some when from is nil (the
// hourly pass), else the workspaces in from, each from the order id it stopped at. It returns the orders labelled and
// the workspaces left for a follow-up (empty when the sweep is done).
func (s *service) labelBranches(ctx context.Context, from map[uuid.UUID]uuid.UUID) (int, map[uuid.UUID]uuid.UUID, error) {
	left := map[uuid.UUID]uuid.UUID{}
	if from == nil {
		var tenants []uuid.UUID
		if err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT tenant_id FROM shield.branch_due()`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var t uuid.UUID
				if err := rows.Scan(&t); err != nil {
					return err
				}
				tenants = append(tenants, t)
			}
			return rows.Err()
		}); err != nil || len(tenants) == 0 {
			return 0, left, err
		}
		from = make(map[uuid.UUID]uuid.UUID, len(tenants))
		for _, t := range tenants {
			from[t] = uuid.Nil
		}
	}
	if len(from) == 0 {
		return 0, left, nil
	}
	op, err := s.orders()
	if err != nil {
		return 0, left, nil // no sales in this process: nothing to read the branches from
	}
	tenants := make([]uuid.UUID, 0, len(from))
	for t := range from {
		tenants = append(tenants, t)
	}
	slices.SortFunc(tenants, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	deadline := time.Now().Add(labelBranchBudget)
	total := 0
	for i, tid := range tenants {
		if !time.Now().Before(deadline) { // the rest wait for the follow-up, where they were
			for _, t := range tenants[i:] {
				left[t] = from[t]
			}
			break
		}
		n, next, done, err := s.labelTenantBranches(sysCtx(ctx), tid, op, from[tid], deadline)
		total += n
		if err != nil {
			return total, left, fmt.Errorf("shield: label branches: %w", err)
		}
		if !done {
			left[tid] = next
		}
	}
	return total, left, nil
}

// continueLabelling queues the follow-up for the workspaces a run left (one at a time: coalesced by its key, so a
// request while one runs becomes exactly one more run, and merged workspace by workspace into what is queued).
func (s *service) continueLabelling(ctx context.Context, left map[uuid.UUID]uuid.UUID) error {
	if len(left) == 0 {
		return nil
	}
	_, err := s.d.Jobs.Enqueue(ctx, jobs.Job{Kind: JobLabelBranches, RunAt: s.now(), Payload: jobs.MustJSON(labelSweep(left)),
		UniqueKey: JobLabelBranches, Coalesce: true, MergePayload: true})
	return err
}

// runLabelBranches is the follow-up job: it continues the sweep and queues itself again while work is left.
func (s *service) runLabelBranches(ctx context.Context, j jobs.Job) error {
	var p labelSweep
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		return jobs.Permanent(fmt.Errorf("shield: label branches payload: %w", err))
	}
	if len(p) == 0 {
		return nil
	}
	n, left, err := s.labelBranches(ctx, p)
	if n > 0 {
		s.d.Log.Info("shield: rows labelled with their order's branch", "orders", n, "workspaces_left", len(left))
	}
	if err != nil {
		return err
	}
	return s.continueLabelling(ctx, left)
}

// labelTenantBranches labels one workspace's unlabelled rows after order id `after`, page by page in order id order,
// until the pages or the deadline run out. It returns the orders labelled, the order id it stopped at and whether the
// workspace's walk reached the end.
func (s *service) labelTenantBranches(ctx context.Context, tenantID uuid.UUID, op contracts.Orders, after uuid.UUID,
	deadline time.Time) (labelled int, next uuid.UUID, done bool, err error) {
	for range labelBranchPages {
		if !time.Now().Before(deadline) {
			return labelled, after, false, nil
		}
		var orderIDs []uuid.UUID
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			// every assessment of an order, a "port" one included (contracts.Risk.Assess requires its order_id)
			rows, err := tx.Query(ctx, `SELECT order_id FROM (
					SELECT order_id FROM shield.verifications WHERE branch_id IS NULL
					UNION
					SELECT order_id FROM shield.assessments WHERE branch_id IS NULL
				) t WHERE order_id > $1 ORDER BY order_id LIMIT $2`, after, labelBranchBatch)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id uuid.UUID
				if err := rows.Scan(&id); err != nil {
					return err
				}
				orderIDs = append(orderIDs, id)
			}
			return rows.Err()
		}); err != nil {
			return labelled, after, false, err
		}
		if len(orderIDs) == 0 {
			return labelled, after, true, nil
		}
		found := make(map[uuid.UUID]uuid.UUID, len(orderIDs))
		for _, id := range orderIDs { // sales reads outside shield's transaction
			o, err := op.GetOrder(ctx, tenantID, id)
			switch {
			case apperr.IsNotFound(err):
				continue // not an order sales holds: never shown to a branch-scoped caller
			case err != nil:
				return labelled, after, false, err // retried: sales will be back
			}
			found[id] = *rowBranch(tenantID, &o.BranchID)
		}
		if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			for id, b := range found {
				if _, err := tx.Exec(ctx, `UPDATE shield.verifications SET branch_id = $2 WHERE order_id = $1 AND branch_id IS NULL`, id, b); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE shield.assessments SET branch_id = $2 WHERE order_id = $1 AND branch_id IS NULL`, id, b); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return labelled, after, false, err
		}
		labelled += len(found)
		after = orderIDs[len(orderIDs)-1]
		if len(orderIDs) < labelBranchBatch {
			return labelled, after, true, nil
		}
	}
	return labelled, after, false, nil
}
