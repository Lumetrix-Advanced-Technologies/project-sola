package play_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/play"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// brandedLinks is checkout's Links port with its MerchantBrand extension: the shop's own seller header.
type brandedLinks struct {
	contracts.Links
	merchant contracts.PublicMerchant
	err      error
}

func (b *brandedLinks) PublicMerchant(context.Context, uuid.UUID) (contracts.PublicMerchant, error) {
	return b.merchant, b.err
}

// plainLinks is a Links provider without the extension.
type plainLinks struct{ contracts.Links }

// fakeWorkspace answers the workspace profile (identity) with a name.
type fakeWorkspace struct {
	contracts.Workspace
	name string
}

func (f fakeWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	return contracts.WorkspaceProfile{TenantID: tenantID, Name: f.name}, nil
}

// BUG-0625: the game page carries the shop's own seller header, the one its checkout pages show, so "Powered by
// owletly" follows the shop's show_powered_by (B-08: shown on every plan, hidden only by a paid plan's choice) instead
// of being hidden on game pages. Without checkout's answer the footer shows and the workspace names the seller.
func TestPublicGameCarriesMerchant(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil)
	l := h.link(c.ID, h.person("Alice").ID)
	game := func() play.PublicGame {
		t.Helper()
		rec := h.publicGame(l.Token)
		testkit.Status(t, rec, 200)
		return testkit.JSON[play.PublicGame](t, rec)
	}

	// neither checkout nor identity names the seller: the footer still shows
	if g := game(); g.Merchant != (contracts.PublicMerchant{ShowPoweredBy: true}) {
		t.Fatalf("no checkout: merchant = %+v", g.Merchant)
	}

	shop := contracts.PublicMerchant{Name: "Dhaka Threads", Initials: "DT", LogoColor: "#F26B0F", ShowPoweredBy: true}
	bl := &brandedLinks{merchant: shop}
	ports.Replace[contracts.Links](h.env.Deps.Ports, bl)
	rec := h.publicGame(l.Token)
	testkit.Status(t, rec, 200)
	if want := `"merchant":{"name":"Dhaka Threads","initials":"DT","logo_color":"#F26B0F","show_powered_by":true}`; !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("wire shape: %s", rec.Body.String())
	}

	// a paid plan hid the footer in checkout: hidden here too, also once the customer has played
	bl.merchant.ShowPoweredBy = false
	h.mustPlay(l.Token)
	if g := game(); g.Merchant.ShowPoweredBy || g.Merchant.Name != "Dhaka Threads" || g.State != play.StateAlreadyPlayed {
		t.Fatalf("after play: state %s merchant %+v", g.State, g.Merchant)
	}

	// checkout cannot answer: the workspace's name, footer shown (never hidden by a missing answer)
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{name: "Dhaka Threads Ltd"})
	bl.err = errors.New("checkout settings unavailable")
	fallback := contracts.PublicMerchant{Name: "Dhaka Threads Ltd", Initials: "DT", ShowPoweredBy: true}
	if g := game(); g.Merchant != fallback {
		t.Fatalf("checkout failing: merchant = %+v, want %+v", g.Merchant, fallback)
	}
	// a Links provider without the extension: the same fallback
	ports.Replace[contracts.Links](h.env.Deps.Ports, plainLinks{})
	if g := game(); g.Merchant != fallback {
		t.Fatalf("no MerchantBrand: merchant = %+v, want %+v", g.Merchant, fallback)
	}
}
