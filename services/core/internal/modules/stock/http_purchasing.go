package stock

import (
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// --- purchasing ---------------------------------------------------------------------

func (m *Module) listReorderRules(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	pid, err := httpx.QueryUUID(r, "product_id")
	if err != nil {
		return err
	}
	wid, err := httpx.QueryUUID(r, "warehouse_id")
	if err != nil {
		return err
	}
	rs, err := m.svc.ListReorderRules(r.Context(), tid, pid, wid)
	return httpx.Reply(w, httpx.Page[ReorderRule]{Data: rs}, err)
}

func (m *Module) createReorderRule(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateReorderRule)
}

func (m *Module) updateReorderRule(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateReorderRule)
}

func (m *Module) deleteReorderRule(w http.ResponseWriter, r *http.Request) error {
	return httpx.DoID(w, r, m.svc.DeleteReorderRule)
}

// lowStock is GET /low-stock[?warehouse_id=]: products below their reorder point plus the tenant's
// low_stock_threshold (read-only; RunReorder is the action that raises events and POs).
func (m *Module) lowStock(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	wid, err := httpx.QueryUUID(r, "warehouse_id")
	if err != nil {
		return err
	}
	res, err := m.svc.LowStock(r.Context(), tid, wid)
	return httpx.Reply(w, res, err)
}

func (m *Module) runReorder(w http.ResponseWriter, r *http.Request) error {
	return httpx.Call(w, r, m.svc.RunReorder)
}

func (m *Module) listPOs(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	f := POFilter{State: strings.TrimSpace(r.URL.Query().Get("state"))}
	if f.WarehouseID, err = httpx.QueryUUID(r, "warehouse_id"); err != nil {
		return err
	}
	if f.VendorID, err = httpx.QueryUUID(r, "vendor_contact_id"); err != nil {
		return err
	}
	after, err := httpx.After[opCursor](cursor)
	if err != nil {
		return err
	}
	pos, err := m.svc.ListPOs(r.Context(), tid, f, after, limit+1)
	return httpx.ReplyPage(w, pos, limit, err, func(p PurchaseOrder) any { return opCursor{At: p.CreatedAt, ID: p.ID} })
}

func (m *Module) createPO(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreatePO)
}

func (m *Module) getPO(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetPO)
}

func (m *Module) updatePO(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdatePO)
}

func (m *Module) sendPO(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.SendPO)
}

func (m *Module) receivePO(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in POReceiveInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	po, err := m.svc.ReceivePO(r.Context(), tid, id, in)
	return httpx.Reply(w, po, err)
}

func (m *Module) cancelPO(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.CancelPO)
}

// --- branch prices (B7) -------------------------------------------------------------------------------------------------

func branchAndProduct(r *http.Request) (uuid.UUID, uuid.UUID, uuid.UUID, error) {
	tid, bid, err := httpx.TenantAndID(r)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, err
	}
	pid, err := httpx.URLParamUUID(r, "product_id")
	return tid, bid, pid, err
}

func (m *Module) listBranchPrices(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var f BranchPriceFilter
	if f.BranchID, err = httpx.QueryUUID(r, "branch_id"); err != nil {
		return err
	}
	if f.ProductID, err = httpx.QueryUUID(r, "product_id"); err != nil {
		return err
	}
	ps, err := m.svc.ListBranchPrices(r.Context(), tid, f)
	return httpx.Reply(w, httpx.Page[BranchPrice]{Data: ps}, err)
}

func (m *Module) setBranchPrice(w http.ResponseWriter, r *http.Request) error {
	tid, bid, pid, err := branchAndProduct(r)
	if err != nil {
		return err
	}
	var in BranchPriceInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	bp, err := m.svc.SetBranchPrice(r.Context(), tid, bid, pid, in)
	return httpx.Reply(w, bp, err)
}

func (m *Module) deleteBranchPrice(w http.ResponseWriter, r *http.Request) error {
	tid, bid, pid, err := branchAndProduct(r)
	if err != nil {
		return err
	}
	return httpx.Done(w, m.svc.DeleteBranchPrice(r.Context(), tid, bid, pid))
}

// --- transfers (B6) ---------------------------------------------------------------------------------------------------

func (m *Module) listTransfers(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	f := TransferFilter{State: strings.TrimSpace(r.URL.Query().Get("state"))}
	switch f.State {
	case "", TransferRequested, TransferDispatched, TransferReceived, TransferCancelled:
	default:
		return apperr.Invalid("invalid filter", apperr.Field("state", "invalid", "requested, dispatched, received or cancelled"))
	}
	if f.BranchID, err = httpx.QueryUUID(r, "branch_id"); err != nil {
		return err
	}
	after, err := httpx.After[opCursor](cursor)
	if err != nil {
		return err
	}
	ts, err := m.svc.ListTransfers(r.Context(), tid, f, after, limit+1)
	return httpx.ReplyPage(w, ts, limit, err, func(t Transfer) any { return opCursor{At: t.CreatedAt, ID: t.ID} })
}

func (m *Module) createTransfer(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateTransfer)
}

func (m *Module) getTransfer(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetTransfer)
}

func (m *Module) dispatchTransfer(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in TransferDispatchInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	t, err := m.svc.DispatchTransfer(r.Context(), tid, id, in)
	return httpx.Reply(w, t, err)
}

func (m *Module) receiveTransfer(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in TransferReceiveInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	t, err := m.svc.ReceiveTransfer(r.Context(), tid, id, in)
	return httpx.Reply(w, t, err)
}

func (m *Module) cancelTransfer(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in TransferCancelInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	t, err := m.svc.CancelTransfer(r.Context(), tid, id, in)
	return httpx.Reply(w, t, err)
}
