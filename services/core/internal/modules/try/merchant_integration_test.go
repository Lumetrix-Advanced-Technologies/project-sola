package try_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/try"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// brandedLinks is checkout's Links port with its MerchantBrand extension: the shop's own seller header.
type brandedLinks struct {
	*fakeLinks
	merchant contracts.PublicMerchant
	err      error
}

func (b *brandedLinks) PublicMerchant(context.Context, uuid.UUID) (contracts.PublicMerchant, error) {
	return b.merchant, b.err
}

// fakeWorkspace answers the workspace profile (identity) with a name.
type fakeWorkspace struct {
	contracts.Workspace
	name string
}

func (f fakeWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	return contracts.WorkspaceProfile{TenantID: tenantID, Name: f.name}, nil
}

// BUG-0625: the try-on page carries the shop's own seller header, the one its checkout pages show, so "Powered by
// owletly" follows the shop's show_powered_by (B-08: shown on every plan, hidden only by a paid plan's choice) instead
// of being hidden on try-on pages. Without checkout's answer the footer shows and the workspace names the seller.
func TestExperienceCarriesMerchant(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)
	shop := contracts.PublicMerchant{Name: "Dhaka Threads", Initials: "DT", LogoColor: "#F26B0F", ShowPoweredBy: true}
	bl := &brandedLinks{fakeLinks: h.links, merchant: shop}
	ports.Replace[contracts.Links](h.env.Deps.Ports, bl)

	rec := h.experience(t, l.Token)
	if e := testkit.StatusJSON[try.Experience](t, rec, 200); e.Merchant != shop {
		t.Fatalf("merchant = %+v, want checkout's %+v", e.Merchant, shop)
	}
	if want := `"merchant":{"name":"Dhaka Threads","initials":"DT","logo_color":"#F26B0F","show_powered_by":true}`; !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("wire shape: %s", rec.Body.String())
	}

	// a paid plan hid the footer in checkout: hidden here too
	bl.merchant.ShowPoweredBy = false
	if e := testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200); e.Merchant.ShowPoweredBy {
		t.Fatalf("footer shown although the shop hid it: %+v", e.Merchant)
	}

	// a product that left the catalog still names the seller
	h.cat.archive(h.hoodie.ID)
	if e := testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200); e.State != try.StateUnavailable || e.Merchant.Name != "Dhaka Threads" {
		t.Fatalf("unavailable page: state %s merchant %+v", e.State, e.Merchant)
	}

	// checkout cannot answer: the workspace's name, footer shown (never hidden by a missing answer)
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{name: " Dhaka Threads Ltd "})
	bl.err = errors.New("checkout settings unavailable")
	fallback := contracts.PublicMerchant{Name: "Dhaka Threads Ltd", Initials: "DT", ShowPoweredBy: true}
	if e := testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200); e.Merchant != fallback {
		t.Fatalf("checkout failing: merchant = %+v, want %+v", e.Merchant, fallback)
	}
	// a Links provider without the extension: the same fallback
	ports.Replace[contracts.Links](h.env.Deps.Ports, h.links)
	if e := testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200); e.Merchant != fallback {
		t.Fatalf("no MerchantBrand: merchant = %+v, want %+v", e.Merchant, fallback)
	}
}

// BUG-0625: when neither checkout nor identity names the seller, the page still shows the footer (an unnamed seller,
// never a hidden "Powered by owletly").
func TestExperienceMerchantWithoutCheckout(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)
	if e := testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200); e.Merchant != (contracts.PublicMerchant{ShowPoweredBy: true}) {
		t.Fatalf("merchant = %+v", e.Merchant)
	}
}
