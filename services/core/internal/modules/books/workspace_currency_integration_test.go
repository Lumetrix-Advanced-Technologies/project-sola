package books

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// fakeWorkspace stands in for identity's contracts.Workspace (embedded: a new method panics instead of compiling
// silently).
type fakeWorkspace struct {
	contracts.Workspace
	country, currency string
}

func (f fakeWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	return contracts.WorkspaceProfile{TenantID: tenantID, Country: f.country, Currency: f.currency, Pack: countrypack.ForTenant(f.country, f.currency)}, nil
}

// E2E (TestPaymentsInternational): an Australian workspace's first card capture was dead-lettered with
// multi_currency_disabled because books provisioned every workspace's company in BDT / BD. The company now takes
// the workspace's currency and country unless an operator chose base_currency.
func TestCompanyFollowsTheWorkspaceCurrency(t *testing.T) {
	t.Run("international workspace", func(t *testing.T) {
		e := newTestEnv(t)
		ports.Replace[contracts.Workspace](e.Deps.Ports, fakeWorkspace{country: "AU", currency: "AUD"})
		c := e.company(t)
		if c.BaseCurrency != "AUD" || c.Country != "AU" {
			t.Fatalf("company of an AU workspace: %+v", c)
		}
		// an AUD online capture now posts in the base currency (it was refused as a foreign-currency payment)
		attempt := uuid.New()
		e.publish(t, contracts.EventPaymentCaptured, e.Clock.Now(), contracts.PaymentEvent{AttemptID: attempt, Number: 1,
			Purpose: contracts.PaymentPurposeOrderPrepayment, RefType: "sales.order", RefID: uuid.New(), Provider: "stripe", Status: "captured",
			Amount: money.New(9500, "AUD"), AmountCaptured: money.New(9500, "AUD")})
		e.drain(t)
		if b := e.balance(t, "1156", Date{}); b != 9500 {
			t.Fatalf("card clearing after an AUD capture: %d", b)
		}
		e.assertBooksSound(t)
	})
	t.Run("operator chose the base currency", func(t *testing.T) {
		e := newTestEnv(t)
		ports.Replace[contracts.Workspace](e.Deps.Ports, fakeWorkspace{country: "AU", currency: "AUD"})
		tid := e.Tenant
		_, err := e.Deps.Settings.Set(e.ctx, &tid, ModuleID, map[string]any{"base_currency": "USD"}, "test")
		must.NoErr(t, err)
		if c := e.company(t); c.BaseCurrency != "USD" || c.Country != "AU" {
			t.Fatalf("operator override: %+v", c)
		}
	})
	t.Run("the identity company event names the currency", func(t *testing.T) {
		e := newTestEnv(t)
		ports.Replace[contracts.Workspace](e.Deps.Ports, fakeWorkspace{country: "AU", currency: "AUD"})
		e.publish(t, EvCompanyCreated, e.Clock.Now(), map[string]any{"company_id": uuid.New(), "name": "Shop", "currency": "NZD"})
		e.drain(t)
		if c := e.company(t); c.BaseCurrency != "NZD" {
			t.Fatalf("event currency: %+v", c)
		}
	})
	t.Run("Bangladesh stays BDT", func(t *testing.T) {
		e := newTestEnv(t)
		ports.Replace[contracts.Workspace](e.Deps.Ports, fakeWorkspace{country: "BD", currency: "BDT"})
		if c := e.company(t); c.BaseCurrency != "BDT" || c.Country != "BD" {
			t.Fatalf("BD workspace: %+v", c)
		}
	})
}
