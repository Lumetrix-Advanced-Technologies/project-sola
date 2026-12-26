package connect

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The last unit's tie-break (P2g): the earlier channel order time wins; an exact tie goes to the fixed channel order
// (marketplaces first by default), then the external id — deterministic whatever the arrival order.
func TestLastUnitTieBreak(t *testing.T) {
	order := Settings{}.lastUnitOrder()
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	shop := contender{Platform: "shopify", ExternalID: "S-2", PlacedAt: at}
	daraz := contender{Platform: "daraz", ExternalID: "D-9", PlacedAt: at}
	earlierShop := contender{Platform: "shopify", ExternalID: "S-1", PlacedAt: at.Add(-time.Second)}
	if first, rule := daraz.before(shop, order); !first || rule != "channel_order" {
		t.Fatalf("an exact tie goes to the marketplace: %v %s", first, rule)
	}
	if first, _ := shop.before(daraz, order); first {
		t.Fatal("the tie-break is not symmetric")
	}
	if first, rule := earlierShop.before(daraz, order); !first || rule != "channel_time" {
		t.Fatalf("the earlier channel order time wins: %v %s", first, rule)
	}
	twin := contender{Platform: "shopify", ExternalID: "S-3", PlacedAt: at}
	if first, _ := shop.before(twin, order); !first {
		t.Fatal("same platform and time: the external id decides")
	}
	if channelRank(order, "ebay") != len(order) {
		t.Fatal("an unknown platform ranks last")
	}
}

// NEW-37 / CF-19: one quantity is never shown at two channel locations.
func TestLocationConflicts(t *testing.T) {
	w1, w2 := uuid.New(), uuid.New()
	prof, _ := commerce.ProfileOf(commerce.PlatformShopify)
	cur := ConnSettings{}
	ok := func(p SettingsPatch) error { _, err := p.apply(cur, prof); return err }
	m := func(kv map[string]uuid.UUID) *map[string]uuid.UUID { return &kv }
	str := func(s string) *string { return &s }
	if err := ok(SettingsPatch{LocationMap: m(map[string]uuid.UUID{"L1": w1, "L2": w1})}); !hasField(err, "location_map", "duplicate_warehouse") {
		t.Fatalf("one warehouse at two locations: %v", err)
	}
	if err := ok(SettingsPatch{LocationMap: m(map[string]uuid.UUID{"L1": w1}), DefaultLocationID: str("L1")}); !hasField(err, "default_location_id", "mapped") {
		t.Fatalf("a mapped default location: %v", err)
	}
	if err := ok(SettingsPatch{LocationMap: m(map[string]uuid.UUID{"L1": w1}), DefaultLocationID: str("L2"), WarehouseID: &w1}); !hasField(err, "default_location_id", "duplicate_warehouse") {
		t.Fatalf("a default location showing a mapped warehouse: %v", err)
	}
	must.NoErr(t, ok(SettingsPatch{LocationMap: m(map[string]uuid.UUID{"L1": w1}), DefaultLocationID: str("L2"), WarehouseID: &w2}), "a valid default location")
	if err := ok(SettingsPatch{AutoOrderSuppliers: &[]string{"x"}}); !hasField(err, "auto_order_suppliers", "unsupported") {
		t.Fatalf("trusted suppliers on a store: %v", err)
	}
	// settings untouched by locations do not re-check them (a stored set-up never blocks a name change)
	bad := ConnSettings{LocationMap: map[string]uuid.UUID{"L1": w1, "L2": w1}}
	_, err := (SettingsPatch{DisplayName: str("x")}).apply(bad, prof)
	must.NoErr(t, err, "an unrelated patch was refused")
}

func hasField(err error, field, code string) bool {
	if err == nil {
		return false
	}
	for _, f := range apperr.From(err).Fields {
		if f.Field == field && f.Code == code {
			return true
		}
	}
	return false
}
