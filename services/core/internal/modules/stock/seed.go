package stock

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/seed"
)

// seed loads the "Dhaka Threads Ltd." demo catalog and stock (idempotent: every step is keyed by a natural key —
// category code, SKU, warehouse code, price-event code, operation ref, purchase-order note, reorder rule
// product × warehouse — so re-running changes nothing and a run interrupted half-way resumes).
// The reorder and season evaluations run only on a pass that wrote stock data: on a later pass the other seeders
// (sales' orders) have moved the stock since, and evaluating it again raised low-stock flags and events the first pass
// never made (BUG-1537); the tenant tick (jobs.go) evaluates it in the running server anyway.
// Catalog and quantities are in seed_data.go.
func (s *service) seed(ctx context.Context, tenantID uuid.UUID) error {
	ctx = audit.WithActor(ctx, audit.System("stock.seed"))
	if err := s.provisionTenant(ctx, tenantID); err != nil {
		return fmt.Errorf("provision: %w", err)
	}
	whs, err := s.seedWarehouses(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("warehouses: %w", err)
	}
	cats, err := s.seedCategories(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("categories: %w", err)
	}
	created, err := s.seedCatalog(ctx, tenantID, cats)
	if err != nil {
		return fmt.Errorf("catalog: %w", err)
	}
	events, err := s.seedPriceEvents(ctx, tenantID, cats)
	if err != nil {
		return fmt.Errorf("price events: %w", err)
	}
	opened, err := s.seedOpeningStock(ctx, tenantID, whs)
	if err != nil {
		return fmt.Errorf("opening stock: %w", err)
	}
	moved, err := s.seedOperations(ctx, tenantID, whs)
	if err != nil {
		return fmt.Errorf("operations: %w", err)
	}
	bought, err := s.seedPurchasing(ctx, tenantID, whs)
	if err != nil {
		return fmt.Errorf("purchasing: %w", err)
	}
	var reorder ReorderResult
	var season SeasonResult
	if created+events+opened+moved+bought > 0 {
		if reorder, err = s.RunReorder(ctx, tenantID); err != nil {
			return fmt.Errorf("reorder: %w", err)
		}
		if season, err = s.RunSeasonAlerts(ctx, tenantID); err != nil {
			return fmt.Errorf("season alerts: %w", err)
		}
	}
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error { return s.scheduleTick(ctx, tx, tenantID, 0) }); err != nil {
		return fmt.Errorf("tick: %w", err)
	}
	// Embeddings: best effort (the brain client falls back to a local embedder; jobs retry otherwise).
	ectx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	emb, eerr := s.ReindexEmbeddings(ectx, tenantID, false)
	if eerr != nil {
		s.d.Log.Warn("stock seed: embeddings skipped (stock.embed_product jobs will retry)", "err", eerr)
	}
	s.d.Log.Info("stock seed done", "products_created", created, "price_events_created", events,
		"reorder_triggered", reorder.Triggered, "low_stock", reorder.LowStock, "season_alerts", season.Alerted,
		"embedded", emb.Embedded)
	return nil
}

func (s *service) seedWarehouses(ctx context.Context, tenantID uuid.UUID) (map[string]uuid.UUID, error) {
	out := map[string]uuid.UUID{}
	mirpur := contracts.Address{Line1: "House 14, Road 3, Section 10", Area: "Mirpur", Upazila: "Mirpur", District: "Dhaka",
		Division: "Dhaka", PostCode: "1216", Country: "BD"}
	ctg := contracts.Address{Line1: "Plot 7, Agrabad Commercial Area", Area: "Agrabad", Upazila: "Double Mooring",
		District: "Chattogram", Division: "Chattogram", PostCode: "4100", Country: "BD"}
	ws, err := s.ListWarehouses(ctx, tenantID, true)
	if err != nil {
		return nil, err
	}
	byCode := map[string]Warehouse{}
	for _, w := range ws {
		byCode[w.Code] = w
	}
	if w, ok := byCode["MAIN"]; ok {
		if w.Name == "Main warehouse" { // still the provisioning default: give it the demo name and address
			name := "Dhaka-Mirpur Main"
			if _, err := s.UpdateWarehouse(ctx, tenantID, w.ID, WarehousePatch{Name: &name, Address: &mirpur}); err != nil {
				return nil, err
			}
		}
		out["MAIN"] = w.ID
	} else {
		d, err := s.CreateWarehouse(ctx, tenantID, WarehouseInput{Code: "MAIN", Name: "Dhaka-Mirpur Main", Address: mirpur, IsDefault: true})
		if err != nil {
			return nil, err
		}
		out["MAIN"] = d.ID
	}
	if w, ok := byCode["CTG"]; ok {
		out["CTG"] = w.ID
	} else {
		d, err := s.CreateWarehouse(ctx, tenantID, WarehouseInput{Code: "CTG", Name: "Chattogram Hub", Address: ctg})
		if err != nil {
			return nil, err
		}
		out["CTG"] = d.ID
	}
	return out, s.seedBranches(ctx, tenantID, mirpur, ctg, out["CTG"])
}

// seedBranches gives the demo its two outlets: the default branch becomes "Dhaka Mirpur" (trade licence, BIN, phone,
// hours) and a second branch CTG "Chattogram Agrabad" adopts the CTG warehouse as its own stock, so the demo and
// the E2E suite exercise a multi-branch workspace (track B1). Keyed by branch code; re-running changes nothing.
func (s *service) seedBranches(ctx context.Context, tenantID uuid.UUID, mirpur, ctg contracts.Address, ctgWarehouse uuid.UUID) error {
	bs, err := s.ListBranches(ctx, tenantID, true)
	if err != nil {
		return err
	}
	hours := map[string]string{"sat": "10:00-21:00", "sun": "10:00-21:00", "mon": "10:00-21:00", "tue": "10:00-21:00",
		"wed": "10:00-21:00", "thu": "10:00-21:00", "fri": "15:00-21:00"}
	byCode := map[string]Branch{}
	for _, b := range bs {
		byCode[b.Code] = b
	}
	if b, ok := byCode["MAIN"]; ok && b.Name == defaultBranchName { // still the provisioning default: give it the demo identity
		if _, err := s.UpdateBranch(ctx, tenantID, b.ID, BranchPatch{Name: ptr("Dhaka Mirpur"), Address: &mirpur,
			TradeLicence: ptr("TRAD/DNCC/045812/2026"), BIN: ptr("004512789-0101"), Phone: ptr("+8801711000001"), OpeningHours: &hours}); err != nil {
			return err
		}
	}
	if _, ok := byCode["CTG"]; !ok {
		if _, err := s.CreateBranch(ctx, tenantID, BranchInput{Code: "CTG", Name: "Chattogram Agrabad", Address: ctg,
			TradeLicence: "TRAD/CCC/118204/2026", Phone: "+8801811000002", OpeningHours: hours, WarehouseID: &ctgWarehouse}); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) seedCategories(ctx context.Context, tenantID uuid.UUID) (map[string]uuid.UUID, error) {
	existing, err := s.ListCategories(ctx, tenantID, true)
	if err != nil {
		return nil, err
	}
	out := map[string]uuid.UUID{}
	for _, c := range existing {
		out[c.Code] = c.ID
	}
	for _, c := range seedCategories {
		if _, ok := out[c.code]; ok {
			continue
		}
		cat, err := s.CreateCategory(ctx, tenantID, CategoryInput{Code: c.code, Name: c.name, NameBN: c.nameBN})
		if err != nil {
			return nil, err
		}
		out[c.code] = cat.ID
	}
	return out, nil
}

// seedCatalog creates every missing template (with its variants). Existing SKUs are left untouched.
func (s *service) seedCatalog(ctx context.Context, tenantID uuid.UUID, cats map[string]uuid.UUID) (int, error) {
	created := 0
	barcodeN := 0
	for _, sp := range seedProducts {
		in := sp.input(tenantID, cats, &barcodeN)
		var exists bool
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			_, err := s.st.productBySKU(ctx, tx, sp.sku)
			if apperr.IsNotFound(err) {
				return nil
			}
			exists = err == nil
			return err
		}); err != nil {
			return created, err
		}
		if exists {
			continue
		}
		if _, err := s.CreateProduct(ctx, tenantID, in); err != nil {
			return created, fmt.Errorf("%s: %w", sp.sku, err)
		}
		created++
	}
	return created, nil
}

func (sp seedProduct) input(tenantID uuid.UUID, cats map[string]uuid.UUID, barcodeN *int) ProductInput {
	minor := func(t int64) *int64 { v := t * 100; return &v }
	in := ProductInput{id: SeedProductID(tenantID, sp.sku), SKU: sp.sku, Name: sp.name, NameBN: ptr(sp.nameBN),
		// no images: the demo used to point at /demo/stock/<sku>.jpg, which nothing serves (every app 404ed and
		// fell back to its monogram); merchants upload real photos (UI review 2026-12-01)
		Description: ptr(sp.desc), ListPriceMinor: minor(sp.price), CostMinor: minor(sp.cost), Codes: []string{sp.code}}
	if id, ok := cats[sp.category]; ok {
		in.CategoryID = &id
	}
	if sp.typ != "" {
		in.Type = ptr(sp.typ)
	}
	if len(sp.months) > 0 {
		in.IsSeasonal, in.ActiveMonths = ptr(true), slices.Clone(sp.months)
		in.OffSeasonBehavior = ptr(sp.behavior)
		if sp.offPrice > 0 {
			in.OffSeasonPriceMinor = minor(sp.offPrice)
		}
	}
	if len(sp.variants) == 0 && sp.typ != TypeService {
		*barcodeN++
		in.Barcode = ptr(ean13(*barcodeN))
	}
	for _, v := range sp.variants {
		attrs := v.attrs()
		sku := variantSKU(sp.sku, attrs)
		*barcodeN++
		in.Variants = append(in.Variants, ProductInput{id: SeedProductID(tenantID, sku), SKU: sku, Attributes: attrs,
			Codes: []string{v.code(sp.code)}, Barcode: ptr(ean13(*barcodeN))})
	}
	return in
}

// seedPriceEvents creates the next occurrence of every festival (relative to the seed date) and a flash sale
// running now. Conflicts with merchant-made events are logged and skipped.
func (s *service) seedPriceEvents(ctx context.Context, tenantID uuid.UUID, cats map[string]uuid.UUID) (int, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	loc := cfg.location()
	now := s.now()
	var plan []PriceEventInput
	for _, e := range seedEvents {
		start, end, year, ok := e.window(now, loc)
		if !ok {
			continue
		}
		in := PriceEventInput{Code: fmt.Sprintf("%s_%d", e.codePfx, year), Name: fmt.Sprintf("%s %d", e.name, year),
			NameBN: e.nameBN, Kind: e.kind, StartsAt: start.UTC(), EndsAt: end.UTC(), Scope: e.scope, Priority: e.priority}
		if e.pct > 0 {
			in.PercentOffBPS = ptr(e.pct)
		} else {
			in.PriceMinor = ptr(e.price * 100)
		}
		switch e.scope {
		case ScopeCategory:
			id, ok := cats[e.target]
			if !ok {
				continue
			}
			in.CategoryID = &id
		case ScopeProduct:
			id := SeedProductID(tenantID, e.target)
			in.ProductID = &id
		}
		plan = append(plan, in)
	}
	// A flash sale live right now (stable code: created once, then left to run out).
	hijab := SeedProductID(tenantID, "DT-HJB-001")
	day := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), 0, 0, 0, 0, loc)
	plan = append(plan, PriceEventInput{Code: "hijab_flash_week", Name: "Hijab Flash Week", NameBN: "হিজাব ফ্ল্যাশ সপ্তাহ",
		Kind: EventFlash, StartsAt: day.AddDate(0, 0, -1).UTC(), EndsAt: day.AddDate(0, 0, 6).UTC(), PriceMinor: ptr(int64(29900)),
		Scope: ScopeProduct, ProductID: &hijab, Priority: 50})

	created := 0
	for _, in := range plan {
		var exists bool
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			_, err := s.st.priceEventByCode(ctx, tx, in.Code)
			if apperr.IsNotFound(err) {
				return nil
			}
			exists = err == nil
			return err
		}); err != nil {
			return created, err
		}
		if exists {
			continue
		}
		if _, err := s.CreatePriceEvent(ctx, tenantID, in); err != nil {
			if apperr.IsConflict(err) || apperr.IsNotFound(err) {
				s.d.Log.Warn("stock seed: price event skipped", "code", in.Code, "err", err)
				continue
			}
			return created, fmt.Errorf("%s: %w", in.Code, err)
		}
		created++
	}
	return created, nil
}

// opExists reports whether an operation with ref was already recorded (seed idempotency).
func (s *service) opExists(ctx context.Context, tenantID uuid.UUID, ref string) (bool, error) {
	ops, err := s.ListOperations(ctx, tenantID, OperationFilter{Ref: ref}, nil, 1)
	return len(ops) > 0, err
}

// seedOpeningStock books the opening balance of each warehouse as one manual receipt from vendors at the
// product cost (books ignores bare receipts: no GRNI noise for migrated stock).
// Each warehouse is keyed separately: a run interrupted after MAIN books CTG on the next run. It returns how many
// receipts it booked.
func (s *service) seedOpeningStock(ctx context.Context, tenantID uuid.UUID, whs map[string]uuid.UUID, codes ...string) (int, error) {
	if len(codes) == 0 {
		codes = []string{"MAIN", "CTG"}
	}
	booked := 0
	for _, wh := range codes {
		ref := "SEED-OPENING-" + wh
		done, err := s.opExists(ctx, tenantID, ref)
		if err != nil {
			return booked, err
		}
		if done {
			continue
		}
		wid := whs[wh]
		var lines []OperationLineInput
		add := func(sku string, n, costTaka int64) {
			if n <= 0 {
				return
			}
			q, cost := qty.Int(n), costTaka*100
			lines = append(lines, OperationLineInput{ProductID: SeedProductID(tenantID, sku), Qty: &q, WarehouseID: &wid,
				UnitCostMinor: &cost})
		}
		for _, sp := range seedProducts {
			if sp.typ == TypeService {
				continue
			}
			if len(sp.variants) == 0 {
				add(sp.sku, map[string]int64{"MAIN": sp.main, "CTG": sp.ctg}[wh], sp.cost)
				continue
			}
			for _, v := range sp.variants {
				add(variantSKU(sp.sku, v.attrs()), map[string]int64{"MAIN": v.main, "CTG": v.ctg}[wh], sp.cost)
			}
		}
		if _, err := s.CreateOperation(ctx, tenantID, OperationInput{Kind: OpReceipt, Ref: ref,
			Note: "Opening stock migrated from the merchant's spreadsheet", Lines: lines}); err != nil {
			return booked, err
		}
		booked++
	}
	return booked, nil
}

// seedOperations adds day-to-day history: an inter-warehouse transfer, a cycle-count adjustment and a write-off. It
// returns how many it recorded.
func (s *service) seedOperations(ctx context.Context, tenantID uuid.UUID, whs map[string]uuid.UUID) (int, error) {
	main, ctg := whs["MAIN"], whs["CTG"]
	q := func(n int64) *qty.Qty { v := qty.Int(n); return &v }
	ops := []OperationInput{
		{Kind: OpTransfer, Ref: "SEED-TRANSFER-001", Note: "Winter top-up for the Chattogram hub", Lines: []OperationLineInput{
			{ProductID: SeedProductID(tenantID, "DT-HOOD-001-L-BLACK"), Qty: q(4), FromWarehouseID: &main, ToWarehouseID: &ctg},
			{ProductID: SeedProductID(tenantID, "DT-WTS-001-L"), Qty: q(3), FromWarehouseID: &main, ToWarehouseID: &ctg},
		}},
		{Kind: OpAdjustment, Ref: "SEED-COUNT-001", Note: "Monthly cycle count, Mirpur", Lines: []OperationLineInput{
			{ProductID: SeedProductID(tenantID, "DT-HJB-002"), CountedQty: q(33), WarehouseID: &main},
		}},
		{Kind: OpWriteOff, Ref: "SEED-WRITEOFF-001", Note: "Water damage after a roof leak, Chattogram", Lines: []OperationLineInput{
			{ProductID: SeedProductID(tenantID, "DT-RAIN-001-L"), Qty: q(1), WarehouseID: &ctg},
		}},
	}
	recorded := 0
	for _, op := range ops {
		done, err := s.opExists(ctx, tenantID, op.Ref)
		if err != nil {
			return recorded, err
		}
		if done {
			continue
		}
		if _, err := s.CreateOperation(ctx, tenantID, op); err != nil {
			return recorded, fmt.Errorf("%s: %w", op.Ref, err)
		}
		recorded++
	}
	return recorded, nil
}

// seedPO returns the PO carrying note (seed idempotency key), if any.
func (s *service) seedPO(ctx context.Context, tenantID uuid.UUID, note string) (PurchaseOrder, bool, error) {
	pos, err := s.ListPOs(ctx, tenantID, POFilter{}, nil, 200)
	if err != nil {
		return PurchaseOrder{}, false, err
	}
	for _, po := range pos {
		if po.Note == note {
			return po, true, nil
		}
	}
	return PurchaseOrder{}, false, nil
}

// seedPurchasing creates a received PO (history, moving-average cost), a sent PO (incoming stock) and reorder
// rules; the seeder's RunReorder then turns the Taant saree rule into the draft reorder PO. It returns how many writes
// it made (orders created, sent or received, rules created).
func (s *service) seedPurchasing(ctx context.Context, tenantID uuid.UUID, whs map[string]uuid.UUID) (int, error) {
	if !s.flag(ctx, tenantID, FlagPurchaseOrders) {
		s.d.Log.Info("stock seed: purchase orders disabled (flag stock.purchase_orders); skipping purchasing demo data")
		return 0, nil
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	writes := 0
	main := whs["MAIN"]
	vendor := seed.ContactID(tenantID, 39) // crm demo contact 39 (crm.md §4.1)
	cost := func(t int64) *int64 { v := t * 100; return &v }
	line := func(sku string, n, costTaka int64) POLineInput {
		return POLineInput{ProductID: SeedProductID(tenantID, sku), Qty: qty.Int(n), UnitCostMinor: cost(costTaka)}
	}

	// 1. received: Eid panjabi restock (unit cost 1,400 vs 1,350 on hand → moving average moves)
	const recvNote = "Eid panjabi restock (demo)"
	po, found, err := s.seedPO(ctx, tenantID, recvNote)
	if err != nil {
		return writes, err
	}
	if !found {
		if po, err = s.CreatePO(ctx, tenantID, POInput{VendorName: "Rangpur Panjabi Karkhana", WarehouseID: &main, Note: recvNote,
			Lines: []POLineInput{line("DT-PNJ-001-40", 10, 1400), line("DT-PNJ-001-42", 10, 1400)}}); err != nil {
			return writes, err
		}
		writes++
	}
	if po.State == POStateDraft {
		if po, err = s.SendPO(ctx, tenantID, po.ID); err != nil {
			return writes, err
		}
		writes++
	}
	if po.State == POStateSent {
		if _, err = s.ReceivePO(ctx, tenantID, po.ID, POReceiveInput{}); err != nil {
			return writes, err
		}
		writes++
	}

	// 2. sent: Puja & wedding sarees from Tangail Tant Weavers (crm contact 39), arriving in 6 days
	const sentNote = "Puja and wedding saree order (demo)"
	po, found, err = s.seedPO(ctx, tenantID, sentNote)
	if err != nil {
		return writes, err
	}
	if !found {
		expected := s.now().In(cfg.location()).AddDate(0, 0, 6).Format("2006-01-02")
		if po, err = s.CreatePO(ctx, tenantID, POInput{VendorContactID: &vendor, VendorName: "Tangail Tant Weavers Co.",
			WarehouseID: &main, ExpectedOn: &expected, Note: sentNote,
			Lines: []POLineInput{line("DT-SAR-002", 6, 4800), line("DT-SAR-003", 8, 3500)}}); err != nil {
			return writes, err
		}
		writes++
	}
	if po.State == POStateDraft {
		if _, err = s.SendPO(ctx, tenantID, po.ID); err != nil {
			return writes, err
		}
		writes++
	}

	// 3. reorder rules (the Taant saree one is below min on purpose)
	rules := []ReorderRuleInput{
		{ProductID: SeedProductID(tenantID, "DT-SAR-001"), WarehouseID: &main, MinQty: qty.Int(8), MaxQty: qty.Int(30),
			MultipleQty: ptr(qty.Int(5)), VendorContactID: &vendor, VendorName: "Tangail Tant Weavers Co."},
		{ProductID: SeedProductID(tenantID, "DT-HJB-001-BLACK"), WarehouseID: &main, MinQty: qty.Int(15), MaxQty: qty.Int(60),
			MultipleQty: ptr(qty.Int(10)), VendorName: "Hijab House Wholesale"},
		{ProductID: SeedProductID(tenantID, "DT-HOOD-001-L-BLACK"), WarehouseID: &main, MinQty: qty.Int(8), MaxQty: qty.Int(30),
			MultipleQty: ptr(qty.Int(6)), VendorName: "Gazipur Knit Composite"},
		{ProductID: SeedProductID(tenantID, "DT-TSH-001-L"), WarehouseID: &main, MinQty: qty.Int(10), MaxQty: qty.Int(50),
			MultipleQty: ptr(qty.Int(10)), VendorName: "Narayanganj Knitwear"},
	}
	for _, r := range rules {
		have, err := s.ListReorderRules(ctx, tenantID, &r.ProductID, r.WarehouseID)
		if err != nil {
			return writes, err
		}
		if len(have) > 0 {
			continue
		}
		if _, err := s.CreateReorderRule(ctx, tenantID, r); err != nil {
			return writes, err
		}
		writes++
	}
	return writes, nil
}
