package stock

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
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

func tenantAndID(r *http.Request) (uuid.UUID, uuid.UUID, error) {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	id, err := httpx.URLParamUUID(r, "id")
	return tid, id, err
}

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

func opCursorOf(cursor string) (*opCursor, error) {
	var c opCursor
	ok, err := httpx.DecodeCursor(cursor, &c)
	if err != nil || !ok {
		return nil, err
	}
	return &c, nil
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
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Category]{Data: cs})
}

func (m *Module) createCategory(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in CategoryInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	c, err := m.svc.CreateCategory(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, c)
}

func (m *Module) updateCategory(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in CategoryPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	c, err := m.svc.UpdateCategory(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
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
	var after productCursor
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	var ap *productCursor
	if has {
		ap = &after
	}
	ps, err := m.svc.ListProducts(r.Context(), tid, f, ap, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(ps, limit, func(p Product) any { return productCursor{Name: p.Name, ID: p.ID} }))
}

func (m *Module) createProduct(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in ProductInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	p, err := m.svc.CreateProduct(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, p)
}

func (m *Module) importProducts(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in ImportInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	res, err := m.svc.ImportProducts(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) getProduct(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	p, err := m.svc.ProductDetail(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) updateProduct(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in ProductPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	p, err := m.svc.UpdateProduct(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) archiveProduct(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	p, err := m.svc.ArchiveProduct(r.Context(), tid, id, true)
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) restoreProduct(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	p, err := m.svc.ArchiveProduct(r.Context(), tid, id, false)
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) listVariants(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	arch, err := httpx.QueryBool(r, "include_archived", false)
	if err != nil {
		return err
	}
	vs, err := m.svc.ListVariants(r.Context(), tid, id, arch)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Product]{Data: vs})
}

func (m *Module) addVariant(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in ProductInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.AddVariant(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, v)
}

func (m *Module) setCodes(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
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
	tid, id, err := tenantAndID(r)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, q)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, q)
}

func (m *Module) productStock(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) byBarcode(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	p, err := m.svc.ByBarcode(r.Context(), tid, chi.URLParam(r, "barcode"))
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[PriceEvent]{Data: es})
}

func (m *Module) createPriceEvent(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in PriceEventInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	e, err := m.svc.CreatePriceEvent(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, e)
}

func (m *Module) getPriceEvent(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	e, err := m.svc.GetPriceEvent(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, e)
}

func (m *Module) updatePriceEvent(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in PriceEventPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	e, err := m.svc.UpdatePriceEvent(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, e)
}

func (m *Module) deletePriceEvent(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	if err := m.svc.DeletePriceEvent(r.Context(), tid, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// --- inventory ----------------------------------------------------------------------

func (m *Module) listBranches(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	arch, err := httpx.QueryBool(r, "include_archived", false)
	if err != nil {
		return err
	}
	bs, err := m.svc.ListBranches(r.Context(), tid, arch)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Branch]{Data: bs})
}

func (m *Module) createBranch(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in BranchInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	b, err := m.svc.CreateBranch(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, b)
}

func (m *Module) getBranch(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	b, err := m.svc.GetBranch(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, b)
}

func (m *Module) updateBranch(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in BranchPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	b, err := m.svc.UpdateBranch(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, b)
}

func (m *Module) listWarehouses(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	arch, err := httpx.QueryBool(r, "include_archived", false)
	if err != nil {
		return err
	}
	ws, err := m.svc.ListWarehouses(r.Context(), tid, arch)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Warehouse]{Data: ws})
}

func (m *Module) createWarehouse(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in WarehouseInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	wh, err := m.svc.CreateWarehouse(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, wh)
}

func (m *Module) getWarehouse(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	wh, err := m.svc.GetWarehouse(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, wh)
}

func (m *Module) updateWarehouse(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in WarehousePatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	wh, err := m.svc.UpdateWarehouse(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, wh)
}

func (m *Module) listLocations(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	wid, err := httpx.QueryUUID(r, "warehouse_id")
	if err != nil {
		return err
	}
	ls, err := m.svc.ListLocations(r.Context(), tid, wid, strings.TrimSpace(r.URL.Query().Get("kind")))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Location]{Data: ls})
}

func (m *Module) createLocation(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in LocationInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	l, err := m.svc.CreateLocation(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, l)
}

func (m *Module) listQuants(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 200)
	if err != nil {
		return err
	}
	if limit < 1 || limit > 1000 {
		return apperr.Invalid("invalid limit", apperr.Field("limit", "out_of_range", "limit must be between 1 and 1000"))
	}
	var f QuantFilter
	if f.ProductID, err = httpx.QueryUUID(r, "product_id"); err != nil {
		return err
	}
	if f.WarehouseID, err = httpx.QueryUUID(r, "warehouse_id"); err != nil {
		return err
	}
	if f.LocationID, err = httpx.QueryUUID(r, "location_id"); err != nil {
		return err
	}
	if f.NonZero, err = httpx.QueryBool(r, "nonzero", true); err != nil {
		return err
	}
	qs, err := m.svc.ListQuants(r.Context(), tid, f, limit)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Quant]{Data: qs})
}

func (m *Module) stockLevels(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var ids []uuid.UUID
	for _, v := range r.URL.Query()["product_id"] {
		for _, part := range strings.Split(v, ",") {
			id, err := uuid.Parse(strings.TrimSpace(part))
			if err != nil {
				return apperr.Invalid("invalid id", apperr.Field("product_id", "invalid_id", "comma-separated product ids"))
			}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > 200 {
		return apperr.Invalid("invalid request", apperr.Field("product_id", "required", "1..200 product ids"))
	}
	lv, err := m.svc.StockLevels(r.Context(), tid, ids)
	if err != nil {
		return err
	}
	out := map[string][]StockLevel{}
	for _, id := range ids {
		out[id.String()] = nonNil(lv[id])
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) available(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	pid, err := httpx.QueryUUID(r, "product_id")
	if err != nil {
		return err
	}
	if pid == nil {
		return apperr.Invalid("invalid request", apperr.Field("product_id", "required", "product_id is required"))
	}
	wid, err := httpx.QueryUUID(r, "warehouse_id")
	if err != nil {
		return err
	}
	q, err := m.svc.Available(r.Context(), tid, *pid, wid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"product_id": pid, "warehouse_id": wid, "available": q})
}

func (m *Module) listMoves(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var f MoveFilter
	if f.ProductID, err = httpx.QueryUUID(r, "product_id"); err != nil {
		return err
	}
	if f.LocationID, err = httpx.QueryUUID(r, "location_id"); err != nil {
		return err
	}
	if f.OperationID, err = httpx.QueryUUID(r, "operation_id"); err != nil {
		return err
	}
	if f.BranchID, err = httpx.QueryUUID(r, "branch_id"); err != nil {
		return err
	}
	q := r.URL.Query()
	f.Kind, f.State, f.Ref = strings.TrimSpace(q.Get("kind")), strings.TrimSpace(q.Get("state")), strings.TrimSpace(q.Get("ref"))
	after, err := opCursorOf(cursor)
	if err != nil {
		return err
	}
	ms, err := m.svc.ListMoves(r.Context(), tid, f, after, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(ms, limit, func(x Move) any { return opCursor{At: x.CreatedAt, ID: x.ID} }))
}

func (m *Module) createOperation(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in OperationInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	op, err := m.svc.CreateOperation(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, op)
}

func (m *Module) listOperations(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var f OperationFilter
	q := r.URL.Query()
	f.Kind, f.State, f.Ref = strings.TrimSpace(q.Get("kind")), strings.TrimSpace(q.Get("state")), strings.TrimSpace(q.Get("ref"))
	if f.WarehouseID, err = httpx.QueryUUID(r, "warehouse_id"); err != nil {
		return err
	}
	if f.BranchID, err = httpx.QueryUUID(r, "branch_id"); err != nil {
		return err
	}
	after, err := opCursorOf(cursor)
	if err != nil {
		return err
	}
	ops, err := m.svc.ListOperations(r.Context(), tid, f, after, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(ops, limit, func(o Operation) any { return opCursor{At: o.CreatedAt, ID: o.ID} }))
}

func (m *Module) getOperation(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	op, err := m.svc.GetOperation(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, op)
}

func (m *Module) listReservations(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	f := ReservationFilter{State: strings.TrimSpace(r.URL.Query().Get("state")), Ref: strings.TrimSpace(r.URL.Query().Get("ref"))}
	after, err := opCursorOf(cursor)
	if err != nil {
		return err
	}
	rs, err := m.svc.ListReservations(r.Context(), tid, f, after, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rs, limit, func(x Reservation) any { return opCursor{At: x.CreatedAt, ID: x.ID} }))
}

// reservationInput is POST /reservations (a manual hold, e.g. for a phone order).
type reservationInput struct {
	Ref        string                  `json:"ref"`
	Lines      []contracts.ReserveLine `json:"lines"`
	TTLMinutes *int                    `json:"ttl_minutes,omitempty"` // absent = reservation_ttl_minutes; 0 = no expiry
}

func (m *Module) createReservation(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in reservationInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	// refs "order:…" and "live:…" belong to sales and live: a manual hold under such a ref would be "replayed" to
	// the owning module as if it were its own reservation.
	if ref := strings.ToLower(strings.TrimSpace(in.Ref)); strings.HasPrefix(ref, "order:") || strings.HasPrefix(ref, "live:") {
		return apperr.Invalid("invalid reservation", apperr.Field("ref", "reserved_ref",
			"refs starting with order: or live: are reserved for sales and live; use another prefix (e.g. phone:…)"))
	}
	ttl := contracts.ReserveDefaultTTL
	if in.TTLMinutes != nil {
		if *in.TTLMinutes < 0 || *in.TTLMinutes > 60*24*30 {
			return apperr.Invalid("invalid reservation", apperr.Field("ttl_minutes", "out_of_range", "0..43200"))
		}
		ttl = time.Duration(*in.TTLMinutes) * time.Minute
	}
	res, err := m.svc.Reserve(r.Context(), tid, contracts.ReserveRequest{Ref: in.Ref, Lines: in.Lines, TTL: ttl})
	if err != nil {
		return err
	}
	return httpx.Created(w, res)
}

func (m *Module) getReservation(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	res, err := m.svc.GetReservation(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) releaseReservation(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	res, err := m.svc.GetReservation(r.Context(), tid, id)
	if err != nil {
		return err
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "released_by_user"
	}
	reason = truncateRunes(reason, 200)
	out, err := m.svc.Release(r.Context(), tid, res.Ref, reason)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) commitReservation(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	res, err := m.svc.GetReservation(r.Context(), tid, id)
	if err != nil {
		return err
	}
	if _, err := m.svc.Commit(r.Context(), tid, res.Ref); err != nil {
		return err
	}
	out, err := m.svc.GetReservation(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) listLots(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	pid, err := httpx.QueryUUID(r, "product_id")
	if err != nil {
		return err
	}
	ls, err := m.svc.ListLots(r.Context(), tid, pid)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Lot]{Data: ls})
}

func (m *Module) createLot(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in LotInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	l, err := m.svc.CreateLot(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, l)
}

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
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[ReorderRule]{Data: rs})
}

func (m *Module) createReorderRule(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in ReorderRuleInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	rule, err := m.svc.CreateReorderRule(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, rule)
}

func (m *Module) updateReorderRule(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in ReorderRulePatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	rule, err := m.svc.UpdateReorderRule(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, rule)
}

func (m *Module) deleteReorderRule(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	if err := m.svc.DeleteReorderRule(r.Context(), tid, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) runReorder(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	res, err := m.svc.RunReorder(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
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
	after, err := opCursorOf(cursor)
	if err != nil {
		return err
	}
	pos, err := m.svc.ListPOs(r.Context(), tid, f, after, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(pos, limit, func(p PurchaseOrder) any { return opCursor{At: p.CreatedAt, ID: p.ID} }))
}

func (m *Module) createPO(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in POInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	po, err := m.svc.CreatePO(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, po)
}

func (m *Module) getPO(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	po, err := m.svc.GetPO(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, po)
}

func (m *Module) updatePO(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in POPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	po, err := m.svc.UpdatePO(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, po)
}

func (m *Module) sendPO(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	po, err := m.svc.SendPO(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, po)
}

func (m *Module) receivePO(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in POReceiveInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	po, err := m.svc.ReceivePO(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, po)
}

func (m *Module) cancelPO(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	po, err := m.svc.CancelPO(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, po)
}

// --- branch prices (B7) -------------------------------------------------------------------------------------------------

func branchAndProduct(r *http.Request) (uuid.UUID, uuid.UUID, uuid.UUID, error) {
	tid, bid, err := tenantAndID(r)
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
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[BranchPrice]{Data: ps})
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
	if err != nil {
		return err
	}
	return httpx.OK(w, bp)
}

func (m *Module) deleteBranchPrice(w http.ResponseWriter, r *http.Request) error {
	tid, bid, pid, err := branchAndProduct(r)
	if err != nil {
		return err
	}
	if err := m.svc.DeleteBranchPrice(r.Context(), tid, bid, pid); err != nil {
		return err
	}
	return httpx.NoContent(w)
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
	after, err := opCursorOf(cursor)
	if err != nil {
		return err
	}
	ts, err := m.svc.ListTransfers(r.Context(), tid, f, after, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(ts, limit, func(t Transfer) any { return opCursor{At: t.CreatedAt, ID: t.ID} }))
}

func (m *Module) createTransfer(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in TransferInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	t, err := m.svc.CreateTransfer(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, t)
}

func (m *Module) getTransfer(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	t, err := m.svc.GetTransfer(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, t)
}

func (m *Module) dispatchTransfer(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in TransferDispatchInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	t, err := m.svc.DispatchTransfer(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, t)
}

func (m *Module) receiveTransfer(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in TransferReceiveInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	t, err := m.svc.ReceiveTransfer(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, t)
}

func (m *Module) cancelTransfer(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in TransferCancelInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	t, err := m.svc.CancelTransfer(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, t)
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
