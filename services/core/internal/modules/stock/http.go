package stock

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// routes mounts the REST API at /v1/stock. Every route is behind httpx.Require(<permission>), the price-event writes
// behind either of two (requireEither).
func (m *Module) routes(r chi.Router) {
	read := r.With(httpx.Require(PermRead))
	prod := r.With(httpx.Require(PermProductManage))
	// price events: stock.pricing.manage writes every one; stock.branch_price.manage (a branch manager, B7) only the
	// promotions of their branches, which the service checks per event (checkEventWriter)
	price := r.With(requireEither(PermPricingManage, PermBranchPrice))
	move := r.With(httpx.Require(PermMoveManage))
	buy := r.With(httpx.Require(PermPurchase))
	branchPrice := r.With(httpx.Require(PermBranchPrice))

	// catalog
	read.Get("/categories", httpx.H(m.listCategories))
	prod.Post("/categories", httpx.H(m.createCategory))
	prod.Patch("/categories/{id}", httpx.H(m.updateCategory))

	read.Get("/products", httpx.H(m.listProducts))
	prod.Post("/products", httpx.H(m.createProduct))
	prod.Post("/products/import", httpx.H(m.importProducts))
	read.Get("/products/{id}", httpx.H(m.getProduct))
	prod.Patch("/products/{id}", httpx.H(m.updateProduct))
	prod.Delete("/products/{id}", httpx.H(m.archiveProduct))
	prod.Post("/products/{id}/restore", httpx.H(m.restoreProduct))
	read.Get("/products/{id}/variants", httpx.H(m.listVariants))
	prod.Post("/products/{id}/variants", httpx.H(m.addVariant))
	prod.Put("/products/{id}/codes", httpx.H(m.setCodes))
	read.Get("/products/{id}/quote", httpx.H(m.productQuote))
	read.Get("/products/{id}/stock", httpx.H(m.productStock))
	read.Get("/lookup", httpx.H(m.lookup))
	read.Get("/barcodes/{barcode}", httpx.H(m.byBarcode))
	read.Get("/search", httpx.H(m.search))
	read.Get("/quote", httpx.H(m.quote))

	// pricing
	read.Get("/price-events", httpx.H(m.listPriceEvents))
	price.Post("/price-events", httpx.H(m.createPriceEvent))
	read.Get("/price-events/{id}", httpx.H(m.getPriceEvent))
	price.Patch("/price-events/{id}", httpx.H(m.updatePriceEvent))
	price.Delete("/price-events/{id}", httpx.H(m.deletePriceEvent))
	read.Get("/branch-prices", httpx.H(m.listBranchPrices)) // B7 (flag stock.branch_pricing)
	branchPrice.Put("/branches/{id}/prices/{product_id}", httpx.H(m.setBranchPrice))
	branchPrice.Delete("/branches/{id}/prices/{product_id}", httpx.H(m.deleteBranchPrice))

	// inventory
	read.Get("/branches", httpx.H(m.listBranches))
	move.Post("/branches", httpx.H(m.createBranch))
	read.Get("/branches/{id}", httpx.H(m.getBranch))
	move.Patch("/branches/{id}", httpx.H(m.updateBranch))
	read.Get("/warehouses", httpx.H(m.listWarehouses))
	move.Post("/warehouses", httpx.H(m.createWarehouse))
	read.Get("/warehouses/{id}", httpx.H(m.getWarehouse))
	move.Patch("/warehouses/{id}", httpx.H(m.updateWarehouse))
	read.Get("/locations", httpx.H(m.listLocations))
	move.Post("/locations", httpx.H(m.createLocation))
	read.Get("/quants", httpx.H(m.listQuants))
	read.Get("/stock-levels", httpx.H(m.stockLevels))
	read.Get("/low-stock", httpx.H(m.lowStock))
	read.Get("/available", httpx.H(m.available))
	read.Get("/moves", httpx.H(m.listMoves))
	move.Post("/moves", httpx.H(m.createOperation))
	read.Get("/operations", httpx.H(m.listOperations))
	read.Get("/operations/{id}", httpx.H(m.getOperation))
	read.Get("/reservations", httpx.H(m.listReservations))
	move.Post("/reservations", httpx.H(m.createReservation))
	read.Get("/reservations/{id}", httpx.H(m.getReservation))
	move.Post("/reservations/{id}/release", httpx.H(m.releaseReservation))
	move.Post("/reservations/{id}/commit", httpx.H(m.commitReservation))
	read.Get("/lots", httpx.H(m.listLots))
	move.Post("/lots", httpx.H(m.createLot))
	read.Get("/transfers", httpx.H(m.listTransfers)) // B6 (flag stock.branch_transfers)
	move.Post("/transfers", httpx.H(m.createTransfer))
	read.Get("/transfers/{id}", httpx.H(m.getTransfer))
	move.Post("/transfers/{id}/dispatch", httpx.H(m.dispatchTransfer))
	move.Post("/transfers/{id}/receive", httpx.H(m.receiveTransfer))
	move.Post("/transfers/{id}/cancel", httpx.H(m.cancelTransfer))

	// purchasing
	read.Get("/reorder-rules", httpx.H(m.listReorderRules))
	buy.Post("/reorder-rules", httpx.H(m.createReorderRule))
	buy.Post("/reorder-rules/run", httpx.H(m.runReorder))
	buy.Patch("/reorder-rules/{id}", httpx.H(m.updateReorderRule))
	buy.Delete("/reorder-rules/{id}", httpx.H(m.deleteReorderRule))
	read.Get("/purchase-orders", httpx.H(m.listPOs))
	buy.Post("/purchase-orders", httpx.H(m.createPO))
	read.Get("/purchase-orders/{id}", httpx.H(m.getPO))
	buy.Patch("/purchase-orders/{id}", httpx.H(m.updatePO))
	buy.Post("/purchase-orders/{id}/send", httpx.H(m.sendPO))
	buy.Post("/purchase-orders/{id}/receive", httpx.H(m.receivePO))
	buy.Post("/purchase-orders/{id}/cancel", httpx.H(m.cancelPO))
}

// --- helpers ------------------------------------------------------------------------

func queryTime(r *http.Request, name string, loc *time.Location) (*time.Time, error) {
	v := strings.TrimSpace(r.URL.Query().Get(name))
	if v == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return &t, nil
	}
	if d, err := time.ParseInLocation("2006-01-02", v, loc); err == nil {
		return &d, nil
	}
	return nil, apperr.Invalid("invalid time", apperr.Field(name, "invalid_time", "RFC 3339 timestamp or YYYY-MM-DD"))
}

// decodeOptional decodes an OPTIONAL JSON body: no body (or only whitespace) leaves dst untouched. It reads the body
// whatever r.ContentLength says — a body sent without a Content-Length (chunked: -1) was skipped by a
// "ContentLength > 0" check, which turned a partial PO receipt into a receipt of everything outstanding.
func decodeOptional(r *http.Request, dst any) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, httpx.MaxBodyBytes+1))
	if err != nil {
		return apperr.BadRequest("invalid_json", "could not read the request body")
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	return httpx.DecodeBytes(b, dst)
}

func queryBoolPtr(r *http.Request, name string) (*bool, error) {
	if strings.TrimSpace(r.URL.Query().Get(name)) == "" {
		return nil, nil
	}
	b, err := httpx.QueryBool(r, name, false)
	return &b, err
}

// --- catalog ------------------------------------------------------------------------

func (m *Module) listCategories(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	arch, err := httpx.QueryBool(r, "include_archived", false)
	if err != nil {
		return err
	}
	cs, err := m.svc.ListCategories(r.Context(), tid, arch)
	return httpx.Reply(w, httpx.Page[Category]{Data: cs}, err)
}

func (m *Module) createCategory(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateCategory)
}

func (m *Module) updateCategory(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateCategory)
}

func (m *Module) listProducts(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var f ProductFilter
	f.Q = r.URL.Query().Get("q")
	f.Type = strings.TrimSpace(r.URL.Query().Get("type"))
	if f.CategoryID, err = httpx.QueryUUID(r, "category_id"); err != nil {
		return err
	}
	if f.ParentID, err = httpx.QueryUUID(r, "parent_id"); err != nil {
		return err
	}
	if f.IncludeVariants, err = httpx.QueryBool(r, "include_variants", false); err != nil {
		return err
	}
	if f.IncludeArchived, err = httpx.QueryBool(r, "include_archived", false); err != nil {
		return err
	}
	if f.Seasonal, err = queryBoolPtr(r, "seasonal"); err != nil {
		return err
	}
	after, err := httpx.After[productCursor](cursor)
	if err != nil {
		return err
	}
	ps, err := m.svc.ListProducts(r.Context(), tid, f, after, limit+1)
	return httpx.ReplyPage(w, ps, limit, err, func(p Product) any { return productCursor{Name: p.Name, ID: p.ID} })
}

func (m *Module) createProduct(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateProduct)
}

func (m *Module) importProducts(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusOK, m.svc.ImportProducts)
}

func (m *Module) getProduct(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.ProductDetail)
}

func (m *Module) updateProduct(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateProduct)
}

func (m *Module) archiveProduct(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	p, err := m.svc.ArchiveProduct(r.Context(), tid, id, true)
	return httpx.Reply(w, p, err)
}

func (m *Module) restoreProduct(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	p, err := m.svc.ArchiveProduct(r.Context(), tid, id, false)
	return httpx.Reply(w, p, err)
}

func (m *Module) listVariants(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	arch, err := httpx.QueryBool(r, "include_archived", false)
	if err != nil {
		return err
	}
	vs, err := m.svc.ListVariants(r.Context(), tid, id, arch)
	return httpx.Reply(w, httpx.Page[Product]{Data: vs}, err)
}

func (m *Module) addVariant(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusCreated, m.svc.AddVariant)
}

func (m *Module) setCodes(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in struct {
		Codes []string `json:"codes"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	p, err := m.svc.SetCodes(r.Context(), tid, id, in.Codes)
	return httpx.Reply(w, p, err)
}

func (m *Module) quoteAt(r *http.Request, tid uuid.UUID) (time.Time, error) {
	cfg, err := m.svc.settings(r.Context(), tid)
	if err != nil {
		return time.Time{}, err
	}
	at, err := queryTime(r, "at", cfg.location())
	if err != nil || at == nil {
		return m.svc.now(), err
	}
	return *at, nil
}

// quoteBranch reads ?branch_id (B7: price at that branch), checked like any branch read (404 unknown, 403 outside the
// caller's branches).
func (m *Module) quoteBranch(r *http.Request, tid uuid.UUID) (*uuid.UUID, error) {
	id, err := httpx.QueryUUID(r, "branch_id")
	if err != nil || id == nil {
		return nil, err
	}
	if _, err := m.svc.GetBranch(r.Context(), tid, *id); err != nil {
		return nil, err
	}
	return id, nil
}

func (m *Module) productQuote(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	at, err := m.quoteAt(r, tid)
	if err != nil {
		return err
	}
	branch, err := m.quoteBranch(r, tid)
	if err != nil {
		return err
	}
	q, err := m.svc.QuotePrice(r.Context(), tid, id, branch, at)
	return httpx.Reply(w, q, err)
}

func (m *Module) quote(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	pid, err := httpx.QueryUUID(r, "product_id")
	if err != nil {
		return err
	}
	if pid == nil {
		return apperr.Invalid("invalid quote", apperr.Field("product_id", "required", "product_id is required"))
	}
	at, err := m.quoteAt(r, tid)
	if err != nil {
		return err
	}
	branch, err := m.quoteBranch(r, tid)
	if err != nil {
		return err
	}
	q, err := m.svc.QuotePrice(r.Context(), tid, *pid, branch, at)
	return httpx.Reply(w, q, err)
}

func (m *Module) productStock(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	d, err := m.svc.ProductDetail(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"product_id": id, "stock": d.Stock, "variant_stock": d.Variant})
}

func (m *Module) lookup(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	p, err := m.svc.Lookup(r.Context(), tid, r.URL.Query().Get("code"))
	return httpx.Reply(w, p, err)
}

func (m *Module) byBarcode(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	p, err := m.svc.ByBarcode(r.Context(), tid, chi.URLParam(r, "barcode"))
	return httpx.Reply(w, p, err)
}

func (m *Module) search(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 20)
	if err != nil {
		return err
	}
	if limit < 1 || limit > 100 {
		return apperr.Invalid("invalid limit", apperr.Field("limit", "out_of_range", "limit must be between 1 and 100"))
	}
	res, err := m.svc.Search(r.Context(), tid, r.URL.Query().Get("q"), limit)
	return httpx.Reply(w, res, err)
}

// --- pricing ------------------------------------------------------------------------

func (m *Module) listPriceEvents(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context(), tid)
	if err != nil {
		return err
	}
	var f PriceEventFilter
	loc := cfg.location()
	if f.ActiveAt, err = queryTime(r, "active_at", loc); err != nil {
		return err
	}
	if f.From, err = queryTime(r, "from", loc); err != nil {
		return err
	}
	if f.To, err = queryTime(r, "to", loc); err != nil {
		return err
	}
	if f.ProductID, err = httpx.QueryUUID(r, "product_id"); err != nil {
		return err
	}
	if f.CategoryID, err = httpx.QueryUUID(r, "category_id"); err != nil {
		return err
	}
	f.Scope = strings.TrimSpace(r.URL.Query().Get("scope"))
	if f.IncludeArchived, err = httpx.QueryBool(r, "include_archived", false); err != nil {
		return err
	}
	if f.BranchID, err = httpx.QueryUUID(r, "branch_id"); err != nil {
		return err
	}
	es, err := m.svc.ListPriceEvents(r.Context(), tid, f)
	return httpx.Reply(w, httpx.Page[PriceEvent]{Data: es}, err)
}

func (m *Module) createPriceEvent(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreatePriceEvent)
}

func (m *Module) getPriceEvent(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetPriceEvent)
}

func (m *Module) updatePriceEvent(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdatePriceEvent)
}

func (m *Module) deletePriceEvent(w http.ResponseWriter, r *http.Request) error {
	return httpx.DoID(w, r, m.svc.DeletePriceEvent)
}

var _ = qty.Int // qty is part of request types (OperationLineInput etc.)

// requireEither is httpx.Require for a route that one of two permissions opens (403 permission_denied naming the
// first when the caller holds neither).
func requireEither(perm, alt string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if httpx.Check(r.Context(), alt) != nil {
				if err := httpx.Check(r.Context(), perm); err != nil {
					httpx.Problem(w, r, err)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
