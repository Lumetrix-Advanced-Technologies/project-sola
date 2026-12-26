package identity

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// service implements identity's use-cases.
type service struct {
	d      *module.Deps
	st     store
	rbac   *rbac.Map
	logins *prometheus.CounterVec
	// cimdHTTP fetches OAuth client metadata documents (nil = the SSRF-guarded client; tests replace it)
	cimdHTTP *http.Client
	// bg is the work the public recovery endpoints finish after answering (recovery.go)
	bg bgWaiter
	// purge is the owner connection a workspace closure's purge runs on (close.go)
	purge *purgeConn
}

// loginRate limits login attempts per email address (on top of the per-IP
// limit every /public route has).
var loginRate = cache.Rate{Limit: 10, Per: time.Minute, Burst: 10}

func (s *service) settings(ctx context.Context, tenantID uuid.UUID) Settings {
	var st Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &st); err != nil {
		s.d.Log.Error("identity: settings", "err", err)
	}
	if st.SessionTTLHours <= 0 {
		st.SessionTTLHours = 12
	}
	if st.PasswordMinLength <= 0 {
		st.PasswordMinLength = 10
	}
	return st
}

func (s *service) checkPassword(field, pw string, minLen int) error {
	if len(pw) < minLen {
		return apperr.Invalid("password too short", apperr.Field(field, "too_short", fmt.Sprintf("at least %d characters", minLen)))
	}
	if len(pw) > 256 {
		return apperr.Invalid("password too long", apperr.Field(field, "too_long", "at most 256 characters"))
	}
	return nil
}

// --- me ----------------------------------------------------------------------------

// ModuleView is a module as seen by the console (enablement per workspace).
type ModuleView struct {
	ID      string `json:"id"`
	Product string `json:"product"`
	Name    string `json:"name"`
	Color   string `json:"color"`
	Tier    string `json:"tier"`
	Enabled bool   `json:"enabled"`
}

// TenantInfo is the current workspace in GET /me.
type TenantInfo struct {
	ID       uuid.UUID `json:"id"`
	Slug     string    `json:"slug"`
	Name     string    `json:"name"`
	Country  string    `json:"country"`
	Currency string    `json:"currency"`
	Timezone string    `json:"timezone"`
	Locale   string    `json:"locale"`
	// Pack is the workspace's country pack (ADR-0019) as the console needs it to show the right payment screens
	// (ADR-0021): what checkout offers and how Owletly bills the workspace. Added 2026-12-01.
	Pack PackSummary `json:"pack"`
}

// PackSummary is a country pack for the console: checkout methods and payment providers (default first) and the
// billing rail. The console never branches on the country code; it reads these.
type PackSummary struct {
	Code                     string   `json:"code"` // BD | INTL
	Name                     string   `json:"name"`
	Version                  string   `json:"version"`
	CheckoutMethods          []string `json:"checkout_methods"` // cod | bkash | card, default first
	DefaultCheckoutMethod    string   `json:"default_checkout_method"`
	CheckoutPaymentProviders []string `json:"checkout_payment_providers"` // bkash | stripe, default first
	DefaultCheckoutProvider  string   `json:"default_checkout_provider"`
	CashOnDelivery           bool     `json:"cash_on_delivery"`  // checkout offers cash on delivery
	CardsAtCheckout          bool     `json:"cards_at_checkout"` // shoppers can pay by card (never in Bangladesh at launch)
	BillingRail              string   `json:"billing_rail"`      // bkash | stripe: how the workspace pays Owletly (Flow A)
	BillingCurrency          string   `json:"billing_currency"`
	// AddressModel / DeliveryModel: Bangladesh's district address and courier zones (bd_district, bd_zones) or the
	// international address and the merchant's own shipping (international, merchant_shipping). Added 2026-12-18
	// (BUG-0490).
	AddressModel  string                    `json:"address_model" ts:"? 'bd_district' | 'international'"`
	DeliveryModel countrypack.DeliveryModel `json:"delivery_model" ts:"?"`
}

func packSummary(p countrypack.Pack) PackSummary {
	return PackSummary{Code: p.Code, Name: p.Name, Version: p.Version, CheckoutMethods: p.CheckoutMethods,
		DefaultCheckoutMethod: p.DefaultCheckoutMethod(), CheckoutPaymentProviders: p.CheckoutPaymentProviders,
		DefaultCheckoutProvider: p.DefaultCheckoutProvider(), CashOnDelivery: p.OffersMethod(countrypack.MethodCOD),
		CardsAtCheckout: p.OffersMethod(countrypack.MethodCard), BillingRail: p.BillingRail, BillingCurrency: p.BillingCurrency,
		AddressModel: p.AddressModel, DeliveryModel: p.DeliveryModel}
}

// Me is GET /v1/identity/me.
type Me struct {
	User          *UserView    `json:"user" ts:"User"` // null for API keys
	APIKey        *APIKeyView  `json:"api_key"`        // set for API keys
	Tenant        *TenantInfo  `json:"tenant" ts:"Tenant | null"`
	Roles         []rbac.Role  `json:"roles"`
	Permissions   []string     `json:"permissions"`
	PlatformAdmin bool         `json:"platform_admin"`
	Tenants       []TenantView `json:"tenants"`
	// SuspendedWorkspaces: the suspended workspaces the person owns (Session.SuspendedWorkspaces; added 2026-12-12).
	SuspendedWorkspaces []TenantView `json:"suspended_workspaces" ts:"?"`
	Modules             []ModuleView `json:"modules"`
	// SessionMFA: this session passed two-step login (added 2026-12-07).
	SessionMFA bool `json:"session_mfa" ts:"?"`
	// OperatorMFARequired: the account is a platform operator but this session has no two-step login while it is
	// required, so platform_admin is false until the person sets it up and signs in again (A-13, added 2026-12-07).
	OperatorMFARequired bool `json:"operator_mfa_required" ts:"?"`
	// Terms: the terms version in force and the one the person accepted for this workspace; acceptance_required shows
	// an owner the first-login banner after a change (beta E3, added 2026-12-23). Null for API keys and without a workspace.
	Terms *TermsView `json:"terms,omitempty"`
	// OwnerTwoStep: the owner two-step policy of this workspace and where the person stands under it (beta E4, added
	// 2026-12-23). Set for owners only.
	OwnerTwoStep *OwnerTwoStepView `json:"owner_two_step,omitempty"`
	// BranchIDs: the branches this session reaches; null = every branch (public beta, track B2). The console's branch
	// switcher offers these and the branch-aware pages narrow to them.
	BranchIDs []uuid.UUID `json:"branch_ids" ts:"? null"`
}

func (s *service) Me(ctx context.Context, p httpx.Principal) (Me, error) {
	out := Me{Roles: p.Roles, PlatformAdmin: p.PlatformAdmin, Permissions: p.Permissions.Keys(), Tenants: []TenantView{},
		SuspendedWorkspaces: []TenantView{}, Modules: []ModuleView{}, SessionMFA: p.MFA, OperatorMFARequired: p.AdminMFARequired,
		BranchIDs: p.BranchIDs}
	if out.Roles == nil {
		out.Roles = []string{}
	}
	var u userRow
	var here *tenantMembership // the person's membership of the current workspace (nil for an operator's support access)
	if p.IsAPIKey() {
		err := s.d.DB.InTenantReadTx(ctx, p.TenantID, func(tx pgx.Tx) error {
			k, err := scanKey(tx.QueryRow(ctx, `SELECT `+keyCols+` FROM identity.api_keys WHERE id=$1`, *p.APIKeyID))
			if err != nil {
				return err
			}
			out.APIKey = &k
			out.Roles = k.Roles // the key's roles; Permissions is what its scopes leave of them
			return nil
		})
		if err != nil {
			return out, err
		}
	} else {
		err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			var err error
			if u, err = s.st.userByID(ctx, tx, p.UserID); err != nil {
				return err
			}
			v := u.view()
			out.User = &v
			mems, err := s.st.membershipsOfUser(ctx, tx, p.UserID)
			if err != nil {
				return err
			}
			out.Tenants, out.SuspendedWorkspaces = workspacesOf(mems)
			for i := range mems {
				if mems[i].TenantID == p.TenantID {
					here = &mems[i]
				}
			}
			return nil
		})
		if err != nil {
			return out, err
		}
	}
	if p.TenantID != uuid.Nil {
		t, err := s.d.Platform.Tenancy.GetTenant(ctx, p.TenantID)
		if err != nil {
			return out, err
		}
		out.Tenant = &TenantInfo{ID: t.ID, Slug: t.Slug, Name: t.Name, Country: t.Country, Currency: t.Currency, Timezone: t.Timezone, Locale: t.Locale,
			Pack: packSummary(countrypack.ForTenant(t.Country, t.Currency))}
		if here != nil {
			// the terms banner and the owner two-step policy (beta E3, E4); both read the membership, not the session's
			// roles, which the authenticator withholds once the two-step grace is over
			out.Terms = termsView(s.settings(ctx, uuid.Nil), here)
			out.OwnerTwoStep = s.ownerTwoStepView(ctx, u, here, p.MFA)
		}
		enabled, err := s.d.Platform.Tenancy.Modules(ctx, p.TenantID)
		if err != nil {
			return out, err
		}
		for _, man := range s.d.Platform.Registry.Manifests() {
			en, ok := enabled[man.ID]
			if !ok {
				en = true
			}
			if killed, _ := s.d.Platform.Tenancy.IsKilled(ctx, p.TenantID, man.ID); killed {
				en = false
			}
			out.Modules = append(out.Modules, ModuleView{ID: man.ID, Product: man.Product, Name: man.Name, Color: man.Color, Tier: man.Tier, Enabled: en})
		}
	}
	return out, nil
}

// --- company -----------------------------------------------------------------------

func (s *service) Company(ctx context.Context) (Company, error) {
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return Company{}, err
	}
	c, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (*Company, error) {
		return s.st.company(ctx, tx)
	})
	if err != nil {
		return Company{}, err
	}
	if c == nil {
		t, err := s.d.Platform.Tenancy.GetTenant(ctx, tid)
		if err != nil {
			return Company{}, err
		}
		c = &Company{TenantID: tid, Name: t.Name, LegalName: t.Name, Country: t.Country, Currency: t.Currency,
			FiscalYearStartMonth: 7, Timezone: t.Timezone}
	}
	s.booksBIN(ctx, c)
	return *c, nil
}

// booksBIN replaces the company's BIN with the books company's (the single source, P3-13 clean-up 3) when books is
// loaded. Without books (tests, a reduced build) identity's own column stays.
func (s *service) booksBIN(ctx context.Context, c *Company) {
	tr, err := ports.Get[contracts.TaxRegimes](s.d.Ports)
	if err != nil {
		return
	}
	ws, err := tr.Workspace(ctx, c.TenantID)
	if err != nil {
		s.d.Log.Warn("identity: books BIN unavailable", "err", err)
		return
	}
	c.BINVATRegNo, c.BINSource = ws.RegistrationID, "books"
}

func (s *service) UpdateCompany(ctx context.Context, patch CompanyPatch) (Company, error) {
	cur, err := s.Company(ctx)
	if err != nil {
		return Company{}, err
	}
	next := cur
	if err := patch.apply(&next); err != nil {
		return Company{}, err
	}
	if cur.BINSource == "books" && next.BINVATRegNo != cur.BINVATRegNo { // one BIN field: books keeps it (P3-13)
		return Company{}, apperr.Unprocessable("bin_managed_in_books",
			"the BIN / VAT registration is kept in Books → Company (PATCH /v1/books/company), where invoices read it")
	}
	id := ids.New()
	if cur.ID != nil {
		id = *cur.ID
	}
	var out *Company
	err = s.d.DB.InTenantTx(ctx, cur.TenantID, func(tx pgx.Tx) error {
		if err := s.st.upsertCompany(ctx, tx, id, next, s.d.Clock.Now()); err != nil {
			return err
		}
		var err error
		if out, err = s.st.company(ctx, tx); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.company.updated", Resource: "identity.company",
			ResourceID: id.String(), Before: cur, After: out})
	})
	if err != nil {
		return Company{}, err
	}
	s.booksBIN(ctx, out)
	return *out, nil
}

// --- roles -------------------------------------------------------------------------

func (s *service) Roles() []RoleView {
	out := make([]RoleView, 0, len(rbac.Roles))
	for _, r := range rbac.Roles {
		out = append(out, RoleView{Role: r, Description: rbac.Descriptions[r], Permissions: s.rbac.Role(r).Keys()})
	}
	return out
}

// --- caches ------------------------------------------------------------------------

const principalTTL = 30 * time.Second

func principalKey(userID, tenantID uuid.UUID) string {
	return "identity:principal:" + userID.String() + ":" + tenantID.String()
}

func keyCacheKey(hash string) string { return "identity:apikey:" + hash }

func (s *service) forgetPrincipal(ctx context.Context, userID, tenantID uuid.UUID) {
	_ = s.d.Cache.Del(ctx, principalKey(userID, tenantID), principalKey(userID, uuid.Nil))
}

func (s *service) forgetKey(ctx context.Context, hash string) {
	_ = s.d.Cache.Del(ctx, keyCacheKey(hash))
}

// randomPassword returns n base62 characters from crypto/rand.
func randomPassword(n int) string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	var b strings.Builder
	for i := 0; i < n; i++ {
		x, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic(errors.New("identity: crypto/rand failed"))
		}
		b.WriteByte(alphabet[x.Int64()])
	}
	return b.String()
}
