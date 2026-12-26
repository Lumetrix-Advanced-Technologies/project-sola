package connect_test

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type trainingOptIn struct{ on atomic.Bool }

func (f *trainingOptIn) TrainingOptIn(context.Context, uuid.UUID) bool { return f.on.Load() }

// providerWriter answers listing requests as the local templates would, under another writer's name.
type providerWriter struct {
	brain.Client
	provider atomic.Value
}

func (b *providerWriter) WriteListings(_ context.Context, req brain.ListingRequest) (brain.ListingResult, error) {
	res := brain.LocalListings(req)
	if p, _ := b.provider.Load().(string); p != "" {
		res.Provider = p
	}
	return res, nil
}

// Beta D5 (D-746, CF-06): a listing draft is first-party only when its product's facts are the merchant's own and
// Owletly wrote it itself; it is consented only when the workspace was opted in. A product created from a Shopify
// listing, a supplier offer's product and a draft another model wrote are never consented; the source offers the
// consented first-party drafts only.
func TestListingDraftTrainingProvenance(t *testing.T) {
	w := newWorld(t)
	policy := &trainingOptIn{}
	ports.Replace[contracts.TrainingPolicy](w.env.Deps.Ports, policy)
	writer := &providerWriter{Client: w.env.Deps.Integr.Brain()}
	w.env.Deps.Integr.SetBrain(writer)
	shop := w.connectPlatform("shopify")
	w.settle()
	own, own2 := w.product("TR-OWN", 150000, 3), w.product("TR-OWN2", 150000, 3)
	fromShopify := w.product("TR-SHOP", 150000, 3)
	cat := ports.MustGet[contracts.Catalog](w.env.Deps.Ports)
	supplier, err := cat.CreateProduct(w.ctx, w.tid, contracts.NewProduct{SKU: "TR-ALI", Name: "Supplier Lamp", BasePrice: money.BDT(90000),
		Attributes: map[string]string{"supplier": "Lamp Co", "source": "aliexpress"}})
	if err != nil {
		t.Fatal(err)
	}
	// TR-SHOP was created from a Shopify listing (connect's catalog pull: match_method created)
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `INSERT INTO connect.listing_links (id, tenant_id, connection_id, external_listing_id, external_variant_id,
			product_id, status, match_method, created_at, updated_at) VALUES ($1,$2,$3,'L-9','V-9',$4,'linked','created',now(),now())`,
			ids.New(), w.tid, shop, fromShopify)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	generate := func(pid uuid.UUID) uuid.UUID {
		t.Helper()
		ds := testkit.JSON[struct {
			Data []struct {
				ID uuid.UUID `json:"id"`
			} `json:"data"`
		}](t, w.call("POST", "/v1/connect/listing-drafts/generate", map[string]any{"product_ids": []uuid.UUID{pid},
			"connection_ids": []uuid.UUID{shop}, "languages": []string{"en"}}, 201)).Data
		if len(ds) != 1 {
			t.Fatalf("%d drafts", len(ds))
		}
		return ds[0].ID
	}
	before := generate(own)
	policy.on.Store(true)
	ownDraft, shopDraft, supplierDraft := generate(own), generate(fromShopify), generate(supplier.ID)
	writer.provider.Store("anthropic")
	modelDraft := generate(own2)

	want := map[uuid.UUID]string{before: "owletly/withheld", ownDraft: "owletly/granted", shopDraft: "shopify/never",
		supplierDraft: "aliexpress/never", modelDraft: "model:anthropic/never"}
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		for id, wnt := range want {
			var got string
			if err := tx.QueryRow(w.ctx, `SELECT provenance || '/' || training_consent FROM connect.listing_drafts WHERE id = $1`, id).Scan(&got); err != nil {
				return err
			}
			if got != wnt {
				t.Errorf("draft %s: %s, want %s", id, got, wnt)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err = w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE connect.listing_drafts SET training_consent = 'granted' WHERE id = $1`, shopDraft)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "check constraint") {
		t.Fatalf("consent on a Shopify product's draft: %v", err)
	}

	src := ports.MustGet[contracts.ListingTrainingSource](w.env.Deps.Ports)
	now := w.env.Clock.Now()
	recs, err := src.TrainingRecords(w.ctx, w.tid, contracts.TrainingQuery{Since: now.Add(-time.Hour), Until: now.Add(time.Hour), Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].ID != ownDraft || recs[0].Kind != contracts.TrainingKindListingDraft ||
		!contracts.TrainingEligible(recs[0].Provenance, recs[0].Consent) || recs[0].Fields["title"] == "" {
		t.Fatalf("offered %+v, want the one consented first-party draft %s", recs, ownDraft)
	}
	policy.on.Store(false)
	if recs, err := src.TrainingRecords(w.ctx, w.tid, contracts.TrainingQuery{Since: now.Add(-time.Hour), Until: now.Add(time.Hour)}); err != nil || len(recs) != 0 {
		t.Fatalf("after the opt-out: %d %v", len(recs), err)
	}
}

// generateDraft writes one English draft of pid for the connection and returns its id.
func generateDraft(t *testing.T, w *world, conn, pid uuid.UUID) uuid.UUID {
	t.Helper()
	ds := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](t, w.call("POST", "/v1/connect/listing-drafts/generate", map[string]any{"product_ids": []uuid.UUID{pid},
		"connection_ids": []uuid.UUID{conn}, "languages": []string{"en"}}, 201)).Data
	if len(ds) != 1 {
		t.Fatalf("%d drafts", len(ds))
	}
	return ds[0].ID
}

func draftTraining(t *testing.T, w *world, id uuid.UUID) string {
	t.Helper()
	var got string
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT provenance || '/' || training_consent FROM connect.listing_drafts WHERE id = $1`, id).Scan(&got)
	}); err != nil {
		t.Fatal(err)
	}
	return got
}

// Beta D5 (CF-06; review of D5a): a consented first-party draft that an API key (an automation, an OAuth or MCP client)
// rewrites through PATCH /v1/connect/listing-drafts/{id} is no longer Owletly's text: it becomes "model:api", never
// consented, and leaves the training source. A person's edit keeps the draft's provenance and consent; a platform's
// draft keeps its platform.
func TestListingDraftEditedByAnOutsideClient(t *testing.T) {
	w := newWorld(t)
	policy := &trainingOptIn{}
	policy.on.Store(true)
	ports.Replace[contracts.TrainingPolicy](w.env.Deps.Ports, policy)
	shop := w.connectPlatform("shopify")
	w.settle()
	byPerson, byKey := generateDraft(t, w, shop, w.product("TR-ED1", 150000, 3)), generateDraft(t, w, shop, w.product("TR-ED2", 150000, 3))
	fromShopify := w.product("TR-ED3", 150000, 3)
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `INSERT INTO connect.listing_links (id, tenant_id, connection_id, external_listing_id, external_variant_id,
			product_id, status, match_method, created_at, updated_at) VALUES ($1,$2,$3,'L-ED','V-ED',$4,'linked','created',now(),now())`,
			ids.New(), w.tid, shop, fromShopify)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	shopDraft := generateDraft(t, w, shop, fromShopify)

	w.call("PATCH", "/v1/connect/listing-drafts/"+byPerson.String(), map[string]any{"title": "Edited by the owner"}, 200)
	key := w.apiKey("assistant", []string{"owner"}, []string{"read", "write"})
	for _, id := range []uuid.UUID{byKey, shopDraft} {
		if rec := w.env.Do(t, "PATCH", "/v1/connect/listing-drafts/"+id.String(), key, map[string]any{"description": "Rewritten by an outside assistant"}); rec.Code != 200 {
			t.Fatalf("API-key edit: %d %s", rec.Code, rec.Body.String())
		}
	}
	for id, want := range map[uuid.UUID]string{byPerson: "owletly/granted", byKey: "model:api/never", shopDraft: "shopify/never"} {
		if got := draftTraining(t, w, id); got != want {
			t.Errorf("draft %s: %s, want %s", id, got, want)
		}
	}
	now := w.env.Clock.Now()
	recs, err := ports.MustGet[contracts.ListingTrainingSource](w.env.Deps.Ports).TrainingRecords(w.ctx, w.tid,
		contracts.TrainingQuery{Since: now.Add(-time.Hour), Until: now.Add(time.Hour), Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].ID != byPerson || recs[0].Fields["title"] != "Edited by the owner" || recs[0].Fields["edited"] != true {
		t.Fatalf("offered %+v, want only the owner-edited draft %s", recs, byPerson)
	}
}

// The 0054 backfill fails closed (review of D5a): a draft written before the release is labelled with the platform of
// a link on its product, else its outside writer, else 'unknown'; never 'owletly', because the links on the product's
// variants and the supplier attribute (the Go rule's other inputs) live in stock's schema, which the migration does
// not read. The statement is run as the migration holds it, on drafts reset to the columns' defaults.
func TestListingDraftBackfillFailsClosed(t *testing.T) {
	w := newWorld(t)
	writer := &providerWriter{Client: w.env.Deps.Integr.Brain()}
	w.env.Deps.Integr.SetBrain(writer)
	shop := w.connectPlatform("shopify")
	w.settle()
	linked := w.product("TR-BF1", 150000, 3)
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `INSERT INTO connect.listing_links (id, tenant_id, connection_id, external_listing_id, external_variant_id,
			product_id, status, match_method, created_at, updated_at) VALUES ($1,$2,$3,'L-BF','V-BF',$4,'linked','created',now(),now())`,
			ids.New(), w.tid, shop, linked)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fromShopify, own := generateDraft(t, w, shop, linked), generateDraft(t, w, shop, w.product("TR-BF2", 150000, 3))
	writer.provider.Store("anthropic")
	byModel := generateDraft(t, w, shop, w.product("TR-BF3", 150000, 3))

	raw, err := os.ReadFile("migrations/0054_training_provenance.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	start := strings.Index(sql, "UPDATE connect.listing_drafts d")
	if start < 0 {
		t.Fatal("the backfill statement is not in 0054")
	}
	end := start + strings.Index(sql[start:], ";")
	backfill := sql[start:end] + " WHERE d.tenant_id = $1"
	if err := w.env.DB.InPlatformTx(w.ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(w.ctx, `UPDATE connect.listing_drafts SET provenance = 'unknown', training_consent = 'never' WHERE tenant_id = $1`, w.tid); err != nil {
			return err
		}
		_, err := tx.Exec(w.ctx, backfill, w.tid)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uuid.UUID]string{fromShopify: "shopify/never", own: "unknown/never", byModel: "model:anthropic/never"} {
		if got := draftTraining(t, w, id); got != want {
			t.Errorf("backfilled draft %s: %s, want %s", id, got, want)
		}
	}
}
