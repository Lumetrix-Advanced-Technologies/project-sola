package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// The shop's own content on its shopper pages (BUG-0600, founders' default of 2026-12-18 for Q73). SSLCommerz's
// website review binds the page where its payment is offered (kb/architecture/integrations/sslcommerz.md §3.3): the
// seller's legal name, address, phone and e-mail, its trade licence (or another registration) number, terms and
// conditions, a refund and return policy with its timeline, a privacy policy, delivery times, and an UNCHECKED consent
// checkbox before the order. Every text is the merchant's: written by it, or started from a plain template whose blanks
// ([[…]]) it must fill and which it confirms it reviewed before anything is published. Nothing is invented on its
// behalf: what is missing is a setup checklist in the console, and the Bangladesh card contingency's SSLCommerz card is
// offered only once the list is complete. Module doc: checkout.md §3.7.

// PolicyKind is one of the policy kinds a shop publishes on its pages below.
type PolicyKind = string

// Policy kinds a shop publishes on its pages.
const (
	PolicyTerms    PolicyKind = "terms"
	PolicyRefund   PolicyKind = "refund"
	PolicyPrivacy  PolicyKind = "privacy"
	PolicyDelivery PolicyKind = "delivery"
)

// PolicyKinds is every policy a shop's pages show, in footer order.
var PolicyKinds = []string{PolicyTerms, PolicyRefund, PolicyPrivacy, PolicyDelivery}

// consentKinds are the policies the shopper agrees to before paying online: the consent checkbox links the published
// ones (SSLCommerz: "an unchecked checkbox before placing the order linking to the T&C, privacy and refund policies").
var consentKinds = []string{PolicyTerms, PolicyRefund, PolicyPrivacy}

// PolicySource is where a policy's text came from.
type PolicySource = string

// Policy sources.
const (
	SourceOwn       PolicySource = "own"      // the merchant wrote it
	SourceTemplate  PolicySource = "template" // started from the plain template, blanks filled and reviewed
	sourceWithdrawn              = "withdrawn"
)

// ConsentContext is one of the constants below.
type ConsentContext = string

// Consent contexts: the checkout submit (pay-first) and the advance-fee page (shield's pay button).
const (
	ConsentCheckout ConsentContext = "checkout_submit"
	ConsentAdvance  ConsentContext = "advance_pay"
)

const (
	maxLegalName   = 200
	maxShopAddress = 400
	maxShopPhone   = 40
	maxShopEmail   = 254
	minPolicyBody  = 20
	maxPolicyBody  = 20000
)

// blankRe finds a template's blanks, [[like this]]: a policy with one left is not published (blanksLeft).
var blankRe = regexp.MustCompile(`\[\[[^\[\]]*\]\]`)

// blankWordsRe finds what is left of a template's blank whose brackets were partly deleted: its words next to a
// bracket ("[[number of days", "[number of days]", "number of days]"). Built from the templates' own blanks.
var blankWordsRe = func() *regexp.Regexp {
	seen := map[string]bool{}
	var words []string
	for _, k := range PolicyKinds {
		for _, lang := range []string{"en", "bn"} {
			for _, bd := range []bool{true, false} {
				for _, b := range blankRe.FindAllString(policyTemplate(k, lang, ShopDetails{}, "", bd), -1) {
					if w := strings.TrimSpace(b[2 : len(b)-2]); w != "" && !seen[strings.ToLower(w)] {
						seen[strings.ToLower(w)] = true
						words = append(words, regexp.QuoteMeta(w))
					}
				}
			}
		}
	}
	slices.SortFunc(words, func(a, b string) int { return len(b) - len(a) }) // the longest first: a blank is matched whole
	alt := strings.Join(words, "|")
	return regexp.MustCompile(`(?i)\[+\s*(?:` + alt + `)\s*\]*|\[*\s*(?:` + alt + `)\s*\]+`)
}()

// blanksLeft counts the blanks a policy text still has (BUG-0600): whole ones, what is left of one whose brackets were
// partly deleted, and any [[ or ]] on its own. A text with one left is not published: shoppers would read a placeholder.
func blanksLeft(body string) int {
	n := len(blankRe.FindAllStringIndex(body, -1))
	rest := blankRe.ReplaceAllString(body, " ")
	n += len(blankWordsRe.FindAllStringIndex(rest, -1))
	rest = blankWordsRe.ReplaceAllString(rest, " ")
	return n + strings.Count(rest, "[[") + strings.Count(rest, "]]")
}

// errReviewRequired: a policy is published only once the merchant confirms it read the text (a template's above all).
var errReviewRequired = apperr.Unprocessable("review_required", "confirm that you have read this text and that it is your shop's policy (reviewed: true)")

// ShopDetails is the seller as the shop's pages present it ("" = not given).
type ShopDetails struct {
	LegalName string     `json:"legal_name"`
	Address   string     `json:"address"`
	Phone     string     `json:"phone"`
	Email     string     `json:"email"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// ShopIdentity is the business identity number shown to shoppers. It is shield's merchant_identity_type / _number
// (one value for the advance-fee page's disclosures and these pages, DCOG ৩.১.১২), read here and changed through
// PUT /v1/shield/settings.
type ShopIdentity struct {
	Type   string `json:"type"` // trade_licence | tin | bin | vat_enlistment | ubid | dbid | pra | ""
	Number string `json:"number"`
}

// ShopPolicy is one published version of a policy.
type ShopPolicy struct {
	Kind        PolicyKind   `json:"kind"`
	Version     int          `json:"version"`
	Body        string       `json:"body"`
	Source      PolicySource `json:"source"`
	PublishedBy string       `json:"published_by,omitempty"`
	PublishedAt time.Time    `json:"published_at"`
}

// ChecklistItem is one thing the shop's pages need (the console's setup checklist).
type ChecklistItem struct {
	Key  string `json:"key" ts:"ShopChecklistKey"` // legal_name | address | phone | email | identity_number | policy.<kind>
	Done bool   `json:"done"`
	// Module is where it is set: checkout (GET/PUT /v1/checkout/shop/…) or shield (merchant_identity_*).
	Module string `json:"module" ts:"'checkout' | 'shield'"`
}

// ShopView is the response of GET /v1/checkout/shop (and of every change to it).
type ShopView struct {
	SellerName string          `json:"seller_name"` // the trading name the pages show (merchant_name, else the workspace's)
	Details    ShopDetails     `json:"details"`
	Identity   ShopIdentity    `json:"identity"`
	Policies   []ShopPolicy    `json:"policies"` // the published one of each kind
	Checklist  []ChecklistItem `json:"checklist"`
	Complete   bool            `json:"complete"`
	// CardNeedsComplete: the workspace's country has the card contingency (Bangladesh), whose SSLCommerz card is
	// offered at checkout only while Complete (SSLCommerz's website review).
	CardNeedsComplete bool `json:"card_needs_complete"`
	// Country is the workspace's country (ISO 3166-1 alpha-2); IdentityRequired: its online sellers show a business registration number
	// (Bangladesh: DCOG 2021 ৩.১.১২, shield's merchant_identity_*), so the checklist asks for it. Elsewhere the number is
	// shown when given but is not on the checklist.
	Country          string `json:"country" ts:"?"`
	IdentityRequired bool   `json:"identity_required" ts:"?"`
}

// ShopDetailsInput is the body of PUT /v1/checkout/shop/details (every field; "" clears one).
type ShopDetailsInput struct {
	LegalName string `json:"legal_name"`
	Address   string `json:"address"`
	Phone     string `json:"phone"`
	Email     string `json:"email"`
}

// PublishPolicyInput is the body of PUT /v1/checkout/shop/policies/{kind}.
type PublishPolicyInput struct {
	Body   string       `json:"body" ts:"!"`
	Source PolicySource `json:"source"` // own (default) | template
	// Reviewed: the merchant confirms it read the text and that it is the shop's policy (required).
	Reviewed bool `json:"reviewed" ts:"!"`
}

// PolicyTemplate is a plain starting text for a policy, filled with the shop's own details; Blanks counts what the
// merchant still has to fill ([[…]]).
type PolicyTemplate struct {
	Kind   PolicyKind `json:"kind"`
	Body   string     `json:"body"`
	Blanks int        `json:"blanks"`
}

// PolicyTemplates is the response of GET /v1/checkout/shop/templates.
type PolicyTemplates struct {
	Lang      string           `json:"lang" ts:"'bn' | 'en'"`
	Templates []PolicyTemplate `json:"templates"`
}

// --- public DTOs ------------------------------------------------------------------------------------------------

// PublicSite is the shop's own content on a shopper page (the footer): who the seller is and the policies it
// published. ConsentPolicies are the published policies the shopper agrees to before paying online (the unchecked
// checkbox); empty = no checkbox, because there is nothing to agree to.
type PublicSite struct {
	LegalName       string            `json:"legal_name,omitempty"`
	Address         string            `json:"address,omitempty"`
	Phone           string            `json:"phone,omitempty"`
	Email           string            `json:"email,omitempty"`
	Identity        *PublicIdentity   `json:"identity,omitempty"`
	Policies        []PublicPolicyRef `json:"policies"`
	ConsentPolicies []PolicyKind      `json:"consent_policies"`
}

// PublicIdentity is the business identity number with its name in English and Bangla.
type PublicIdentity struct {
	Type    string `json:"type"`
	Label   string `json:"label"`
	LabelBN string `json:"label_bn"`
	Number  string `json:"number"`
}

// PublicPolicyRef names a published policy (its text: GET /public/v1/checkout/links/{token}/policies/{kind}).
type PublicPolicyRef struct {
	Kind        PolicyKind `json:"kind"`
	Version     int        `json:"version"`
	PublishedAt time.Time  `json:"published_at"`
}

// PublicPolicy is a policy's text as a shopper reads it.
type PublicPolicy struct {
	Kind        PolicyKind `json:"kind"`
	Version     int        `json:"version"`
	Body        string     `json:"body"`
	PublishedAt time.Time  `json:"published_at"`
}

// ConsentRequest is the body of POST /public/v1/checkout/links/{token}/consent (the advance-fee page, before pay).
type ConsentRequest struct {
	AcceptTerms bool `json:"accept_terms"`
	// AcceptedPolicies are the versions the page showed (site.policies of site.consent_policies): they must be the ones
	// published now (409 policies_changed otherwise), so the record names the text the shopper was offered.
	AcceptedPolicies []PolicyVersion `json:"accepted_policies"`
	// NetworkNoticeVersion is the shopper fraud-check notice the page shows (contracts.ShopperNoticeVersion; D-1686),
	// kept with the consent. A version the pages never showed is not recorded.
	NetworkNoticeVersion string `json:"network_notice_version,omitempty"`
}

// PolicyVersion is a policy as agreed to.
type PolicyVersion struct {
	Kind    PolicyKind `json:"kind"`
	Version int        `json:"version"`
}

// Consent is one recorded consent (the dispute record; staff see it on the link).
type Consent struct {
	ID            uuid.UUID       `json:"id"`
	LinkID        uuid.UUID       `json:"link_id"`
	SubmissionID  *uuid.UUID      `json:"submission_id,omitempty"`
	OrderID       *uuid.UUID      `json:"order_id,omitempty"`
	Context       ConsentContext  `json:"context"`
	PaymentMethod string          `json:"payment_method,omitempty"`
	Policies      []PolicyVersion `json:"policies"`
	// NetworkNoticeVersion is the shopper fraud-check notice the page showed (D-1686; "" none): shield shares an order
	// with the Owletly network only when its checkout consent names the version recorded as current.
	NetworkNoticeVersion string `json:"network_notice_version,omitempty"`
	// deviceHMAC is the device pseudonym the page sent under a notice that names it (beta D6; contracts.DeviceHMAC, ""
	// none). Never in an API answer: shield reads it through contracts.ShopperNotices.DeviceKey.
	deviceHMAC string
	IP         string    `json:"ip,omitempty"`
	UserAgent  string    `json:"user_agent,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// identityNames name the business identity numbers in English and Bangla (shield's merchant_identity_type values).
var identityNames = map[string][2]string{
	"trade_licence": {"Trade licence", "ট্রেড লাইসেন্স"}, "tin": {"TIN", "টিআইএন"}, "bin": {"BIN", "বিআইএন"},
	"vat_enlistment": {"VAT enlistment", "ভ্যাট তালিকাভুক্তি"}, "ubid": {"UBID", "ইউবিআইডি"}, "dbid": {"DBID", "ডিবিআইডি"},
	"pra": {"PRA", "পিআরএ"},
}

// --- the site as loaded -------------------------------------------------------------------------------------------

// shopSite is everything the pages show about the shop.
type shopSite struct {
	Details  ShopDetails
	Identity ShopIdentity
	Policies map[string]ShopPolicy // the published one of each kind
}

func (s shopSite) has(kind string) bool { _, ok := s.Policies[kind]; return ok }

// checklist is the console's setup checklist; identity: the country's sellers must show a registration number.
func (s shopSite) checklist(identity bool) []ChecklistItem {
	d := s.Details
	out := []ChecklistItem{
		{Key: "legal_name", Done: d.LegalName != "", Module: ModuleID},
		{Key: "address", Done: d.Address != "", Module: ModuleID},
		{Key: "phone", Done: d.Phone != "", Module: ModuleID},
		{Key: "email", Done: d.Email != "", Module: ModuleID},
	}
	if identity {
		out = append(out, ChecklistItem{Key: "identity_number", Done: s.Identity.Number != "", Module: shieldModuleID})
	}
	for _, k := range PolicyKinds {
		out = append(out, ChecklistItem{Key: "policy." + k, Done: s.has(k), Module: ModuleID})
	}
	return out
}

// complete reports whether every item of the checklist is there (SSLCommerz's website review).
func (s shopSite) complete(identity bool) bool {
	return !slices.ContainsFunc(s.checklist(identity), func(c ChecklistItem) bool { return !c.Done })
}

// identityRequired: the workspace's online sellers must show a business registration number (Bangladesh, DCOG 2021
// ৩.১.১২; SSLCommerz's review asks for the trade licence). Shield's identity types are Bangladesh's.
func identityRequired(pack countrypack.Pack) bool { return pack.Code == countrypack.CodeBD }

// consent is what the shopper agrees to before paying online: the published consent policies, current versions.
func (s shopSite) consent() []PolicyVersion {
	out := []PolicyVersion{}
	for _, k := range consentKinds {
		if p, ok := s.Policies[k]; ok {
			out = append(out, PolicyVersion{Kind: k, Version: p.Version})
		}
	}
	return out
}

// public is the footer of a shopper page; nil when the shop gave nothing at all (the footer stays as it was).
func (s shopSite) public() *PublicSite {
	d := s.Details
	out := &PublicSite{LegalName: d.LegalName, Address: d.Address, Phone: d.Phone, Email: d.Email, Policies: []PublicPolicyRef{}, ConsentPolicies: []string{}}
	if n := s.Identity.Number; n != "" {
		l, ok := identityNames[s.Identity.Type]
		if !ok {
			l = [2]string{"Registration", "নিবন্ধন"}
		}
		out.Identity = &PublicIdentity{Type: s.Identity.Type, Label: l[0], LabelBN: l[1], Number: n}
	}
	for _, k := range PolicyKinds {
		if p, ok := s.Policies[k]; ok {
			out.Policies = append(out.Policies, PublicPolicyRef{Kind: k, Version: p.Version, PublishedAt: p.PublishedAt})
		}
	}
	for _, c := range s.consent() {
		out.ConsentPolicies = append(out.ConsentPolicies, c.Kind)
	}
	if out.LegalName == "" && out.Address == "" && out.Phone == "" && out.Email == "" && out.Identity == nil && len(out.Policies) == 0 {
		return nil
	}
	return out
}

// loadSite reads the shop's details and published policies (its own read transaction: never call it inside one) and
// shield's identity number.
func (s *service) loadSite(ctx context.Context, tenantID uuid.UUID) (shopSite, error) {
	site := shopSite{Policies: map[string]ShopPolicy{}}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if site.Details, err = s.st.shopDetails(ctx, tx); err != nil {
			return err
		}
		ps, err := s.st.currentPolicies(ctx, tx)
		site.Policies = policiesByKind(ps)
		return err
	})
	if err != nil {
		return shopSite{}, err
	}
	site.Identity = s.shopIdentity(ctx, tenantID)
	return site, nil
}

// shopIdentity is shield's merchant_identity_type / _number (read-only here, like its ready-to-ship attestation);
// empty when shield is not installed or its settings cannot be read.
func (s *service) shopIdentity(ctx context.Context, tenantID uuid.UUID) ShopIdentity {
	var sh struct {
		Type   string `json:"merchant_identity_type"`
		Number string `json:"merchant_identity_number"`
	}
	if err := s.d.Settings.Decode(ctx, tenantID, shieldModuleID, &sh); err != nil {
		if !apperr.IsNotFound(err) {
			s.d.Log.Warn("checkout: shield settings unavailable; no identity number on the shop's pages", "err", err)
		}
		return ShopIdentity{}
	}
	return ShopIdentity{Type: strings.TrimSpace(sh.Type), Number: strings.TrimSpace(sh.Number)}
}

// publicSite is the footer of a shopper page. A failure to read it never breaks the page: it is logged and left out.
func (s *service) publicSite(ctx context.Context, tenantID uuid.UUID) *PublicSite {
	site, err := s.loadSite(ctx, tenantID)
	if err != nil {
		s.d.Log.Warn("checkout: shop details unavailable; page shown without them", "tenant_id", tenantID, "err", err)
		return nil
	}
	return site.public()
}

// cardSiteReady reports whether the shop's pages carry everything SSLCommerz's website review lists: the Bangladesh
// card contingency's card is offered only then. Unknown (the site cannot be read) is not ready.
func (s *service) cardSiteReady(ctx context.Context, tenantID uuid.UUID) bool {
	site, err := s.loadSite(ctx, tenantID)
	if err != nil {
		s.d.Log.Warn("checkout: shop details unavailable; the SSLCommerz card is not offered", "tenant_id", tenantID, "err", err)
		return false
	}
	return site.complete(identityRequired(s.pack(ctx, tenantID)))
}

// --- the merchant side ----------------------------------------------------------------------------------------------

// sellerName is the trading name the pages show (the page header's, without asking billing about the footer).
func (s *service) sellerName(ctx context.Context, tenantID uuid.UUID, cfg Settings) string {
	if n := strings.TrimSpace(cfg.MerchantName); n != "" {
		return n
	}
	return s.workspaceName(ctx, tenantID)
}

// Shop answers GET /v1/checkout/shop.
func (s *service) Shop(ctx context.Context, tenantID uuid.UUID) (ShopView, error) {
	site, err := s.loadSite(ctx, tenantID)
	if err != nil {
		return ShopView{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ShopView{}, err
	}
	pack := s.pack(ctx, tenantID)
	idReq := identityRequired(pack)
	v := ShopView{SellerName: s.sellerName(ctx, tenantID, cfg), Details: site.Details, Identity: site.Identity, Policies: []ShopPolicy{},
		Checklist: site.checklist(idReq), Complete: site.complete(idReq), CardNeedsComplete: len(pack.CheckoutMethodsGated) > 0,
		Country: pack.Country, IdentityRequired: idReq}
	for _, k := range PolicyKinds {
		if p, ok := site.Policies[k]; ok {
			v.Policies = append(v.Policies, p)
		}
	}
	return v, nil
}

// UpdateShopDetails replaces the shop's details (every field; "" clears one) and audits the change.
func (s *service) UpdateShopDetails(ctx context.Context, tenantID uuid.UUID, in ShopDetailsInput) (ShopView, error) {
	d, err := normalizeShopDetails(in)
	if err != nil {
		return ShopView{}, err
	}
	actor := audit.ActorFrom(ctx)
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		before, err := s.st.shopDetails(ctx, tx)
		if err != nil {
			return err
		}
		now := s.now()
		d.UpdatedBy, d.UpdatedAt = actor.String(), &now
		if err := s.st.upsertShopDetails(ctx, tx, tenantID, d); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "checkout.shop.details_updated", Resource: "checkout.shop",
			ResourceID: tenantID.String(), Before: detailsAudit(before), After: detailsAudit(d), At: now})
	})
	if err != nil {
		return ShopView{}, err
	}
	return s.Shop(ctx, tenantID)
}

func detailsAudit(d ShopDetails) map[string]any {
	return map[string]any{"legal_name": d.LegalName, "address": d.Address, "phone": d.Phone, "email": d.Email}
}

// PublishPolicy publishes a new version of one policy: the merchant's own text, or a template whose blanks are filled,
// confirmed as reviewed. The same text as the published version publishes nothing new.
func (s *service) PublishPolicy(ctx context.Context, tenantID uuid.UUID, kind string, in PublishPolicyInput) (ShopView, error) {
	if !slices.Contains(PolicyKinds, kind) {
		return ShopView{}, apperr.NotFound("policy", kind)
	}
	source := orDefault(strings.TrimSpace(in.Source), SourceOwn)
	if source != SourceOwn && source != SourceTemplate {
		return ShopView{}, apperr.Invalid("invalid policy", apperr.Field("source", "invalid", "source must be own or template"))
	}
	body, err := cleanPolicyBody(in.Body)
	if err != nil {
		return ShopView{}, err
	}
	if n := blanksLeft(body); n > 0 {
		return ShopView{}, apperr.Unprocessable("template_blanks_left",
			fmt.Sprintf("fill in the %d blank(s) marked [[…]] with your shop's own facts before publishing", n)).WithMeta("blanks", n)
	}
	if !in.Reviewed {
		return ShopView{}, errReviewRequired
	}
	actor := audit.ActorFrom(ctx)
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, found, err := s.st.lockPolicy(ctx, tx, tenantID, kind)
		if err != nil {
			return err
		}
		if found && cur.Source != sourceWithdrawn && cur.Body == body {
			return nil // already the published text
		}
		now := s.now()
		p := ShopPolicy{Kind: kind, Version: cur.Version + 1, Body: body, Source: source, PublishedBy: actor.String(), PublishedAt: now}
		if err := s.st.insertPolicy(ctx, tx, tenantID, p); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "checkout.shop.policy_published", Resource: "checkout.shop_policy",
			ResourceID: kind, Before: policyAudit(cur, found), After: policyAudit(p, true), At: now})
	})
	if err != nil {
		return ShopView{}, err
	}
	return s.Shop(ctx, tenantID)
}

// WithdrawPolicy takes a policy off the shop's pages (a withdrawn version; earlier versions stay as the record of what
// shoppers agreed to). Withdrawing what is not published changes nothing.
func (s *service) WithdrawPolicy(ctx context.Context, tenantID uuid.UUID, kind string) (ShopView, error) {
	if !slices.Contains(PolicyKinds, kind) {
		return ShopView{}, apperr.NotFound("policy", kind)
	}
	actor := audit.ActorFrom(ctx)
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, found, err := s.st.lockPolicy(ctx, tx, tenantID, kind)
		if err != nil || !found || cur.Source == sourceWithdrawn {
			return err
		}
		now := s.now()
		p := ShopPolicy{Kind: kind, Version: cur.Version + 1, Source: sourceWithdrawn, PublishedBy: actor.String(), PublishedAt: now}
		if err := s.st.insertPolicy(ctx, tx, tenantID, p); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "checkout.shop.policy_withdrawn", Resource: "checkout.shop_policy",
			ResourceID: kind, Before: policyAudit(cur, true), After: policyAudit(p, true), At: now})
	})
	if err != nil {
		return ShopView{}, err
	}
	return s.Shop(ctx, tenantID)
}

func policyAudit(p ShopPolicy, found bool) map[string]any {
	if !found {
		return nil
	}
	return map[string]any{"kind": p.Kind, "version": p.Version, "source": p.Source, "length": utf8.RuneCountInString(p.Body)}
}

// Templates answers GET /v1/checkout/shop/templates?lang=en|bn: a plain starting text per policy with the shop's own
// details filled in and a [[blank]] for every fact only the merchant knows.
func (s *service) Templates(ctx context.Context, tenantID uuid.UUID, lang string) (PolicyTemplates, error) {
	if lang == "" {
		lang = "en"
	}
	if lang != "en" && lang != "bn" {
		return PolicyTemplates{}, apperr.Invalid("invalid language", apperr.Field("lang", "invalid", "lang must be en or bn"))
	}
	site, err := s.loadSite(ctx, tenantID)
	if err != nil {
		return PolicyTemplates{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return PolicyTemplates{}, err
	}
	bd := s.pack(ctx, tenantID).Code == countrypack.CodeBD
	seller := s.sellerName(ctx, tenantID, cfg)
	out := PolicyTemplates{Lang: lang, Templates: []PolicyTemplate{}}
	for _, k := range PolicyKinds {
		body := policyTemplate(k, lang, site.Details, seller, bd)
		out.Templates = append(out.Templates, PolicyTemplate{Kind: k, Body: body, Blanks: blanksLeft(body)})
	}
	return out, nil
}

// --- the shopper side ----------------------------------------------------------------------------------------------

// PublicPolicy answers GET /public/v1/checkout/links/{token}/policies/{kind}: the policy's current text for whoever
// holds a live (or used) link of the shop.
func (s *service) PublicPolicy(ctx context.Context, token, kind string) (PublicPolicy, error) {
	r, err := s.resolve(ctx, token, resolveOpts{AllowSubmitted: true, UsedAfterExpiry: true})
	if err != nil {
		return PublicPolicy{}, err
	}
	errNone := apperr.NotFound("policy", kind)
	errNone.Code = "policy_not_found"
	if !slices.Contains(PolicyKinds, kind) {
		return PublicPolicy{}, errNone
	}
	var p ShopPolicy
	var found bool
	err = s.d.DB.InTenantReadTx(ctx, r.Link.TenantID, func(tx pgx.Tx) error {
		ps, err := s.st.currentPolicies(ctx, tx)
		for _, x := range ps {
			if x.Kind == kind {
				p, found = x, true
			}
		}
		return err
	})
	if err != nil {
		return PublicPolicy{}, err
	}
	if !found {
		return PublicPolicy{}, errNone
	}
	return PublicPolicy{Kind: p.Kind, Version: p.Version, Body: p.Body, PublishedAt: p.PublishedAt}, nil
}

// errConsentRequired is the submit's field error when the shopper pays online without agreeing to the shop's
// published terms, refund and privacy policies.
func errConsentRequired() error {
	return apperr.Invalid("agree to the shop's policies to pay online",
		apperr.Field("accept_terms", "required", "tick the box to agree to the shop's terms, refund and privacy policies before paying online"))
}

// errPoliciesChanged: the versions the shopper agreed to (accepted_policies, what the page showed) are not the ones the
// shop publishes now (one edited, withdrawn or added since the page was opened). Nothing is recorded: the page shows the
// current policies (meta policies) and asks again, so a consent always names the text the shopper was offered.
func errPoliciesChanged(now []PolicyVersion) error {
	return apperr.Conflict("policies_changed", "the shop's terms, refund or privacy policy changed since this page was opened: "+
		"show them again and ask the shopper to tick the box again (accepted_policies must name the versions published now)").WithMeta("policies", now)
}

// sameConsent reports whether the versions a page showed are the ones published now (in any order).
func sameConsent(shown, now []PolicyVersion) bool {
	if len(shown) != len(now) {
		return false
	}
	for _, p := range now {
		if !slices.Contains(shown, p) {
			return false
		}
	}
	return true
}

// RecordAdvanceConsent answers POST /public/v1/checkout/links/{token}/consent: the shopper on an advance-fee page agreed
// to the shop's policies before paying (the page calls it before shield's pay, which refuses without it:
// AdvanceConsent). recorded is false when the shop published none (there is no checkbox then).
func (s *service) RecordAdvanceConsent(ctx context.Context, token string, in ConsentRequest, meta reqMeta) (map[string]any, error) {
	r, err := s.resolve(ctx, token, resolveOpts{Meta: meta})
	if err != nil {
		return nil, err
	}
	l := r.Link
	if l.Purpose != PurposeAdvanceFee {
		return nil, apperr.Unprocessable("link_purpose_mismatch", "consent is recorded here only for an advance payment; a checkout records it with the order")
	}
	if err := s.hit(ctx, "consent", l, meta, r.Cfg.SubmitAttemptsPerHour); err != nil {
		return nil, err
	}
	if !in.AcceptTerms {
		return nil, errConsentRequired()
	}
	site, err := s.loadSite(ctx, l.TenantID)
	if err != nil {
		return nil, err
	}
	agreed := site.consent()
	if len(agreed) == 0 {
		return map[string]any{"recorded": false, "policies": agreed}, nil
	}
	if !sameConsent(in.AcceptedPolicies, agreed) {
		return nil, errPoliciesChanged(agreed)
	}
	c := Consent{ID: ids.New(), LinkID: l.ID, OrderID: l.OrderID, Context: ConsentAdvance, Policies: agreed, IP: meta.IP,
		NetworkNoticeVersion: shownNotice(in.NetworkNoticeVersion), UserAgent: truncateRunes(meta.UserAgent, maxUserAgent), CreatedAt: s.now()}
	if err := s.d.DB.InTenantTx(ctx, l.TenantID, func(tx pgx.Tx) error { return s.st.insertConsent(ctx, tx, l.TenantID, c) }); err != nil {
		return nil, err
	}
	return map[string]any{"recorded": true, "policies": agreed, "consented_at": c.CreatedAt}, nil
}

// shownNotice is the shopper fraud-check notice version a page says it showed, when it is one the pages have shown
// (contracts.KnownShopperNotice); "" otherwise, so a consent never names a text that does not exist (D-1686).
func shownNotice(v string) string {
	if v = strings.TrimSpace(v); contracts.KnownShopperNotice(v) {
		return v
	}
	return ""
}

// noticeVersion (contracts.ShopperNotices): the notice version the checkout page showed when the order was submitted,
// from the order's checkout consent ("" when it has none naming one: an order not taken on a page that showed it).
func (s *service) noticeVersion(ctx context.Context, tenantID, orderID uuid.UUID) (string, error) {
	var v string
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT network_notice_version FROM checkout.consents
			WHERE order_id=$1 AND context=$2 AND network_notice_version <> '' ORDER BY created_at, id LIMIT 1`, orderID, ConsentCheckout).Scan(&v)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return v, err
}

// advanceConsent (contracts.ShopSite): whether the payer of an order's advance must agree to the shop's published
// consent policies first, and whether a consent on the advance page names exactly the versions published now.
func (s *service) advanceConsent(ctx context.Context, tenantID, orderID uuid.UUID) (required, given bool, err error) {
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		ps, err := s.st.currentPolicies(ctx, tx)
		if err != nil {
			return err
		}
		now := shopSite{Policies: policiesByKind(ps)}.consent()
		if required = len(now) > 0; !required {
			return nil
		}
		given, err = s.st.hasConsent(ctx, tx, orderID, ConsentAdvance, now)
		return err
	})
	return required, given, err
}

func policiesByKind(ps []ShopPolicy) map[string]ShopPolicy {
	out := make(map[string]ShopPolicy, len(ps))
	for _, p := range ps {
		out[p.Kind] = p
	}
	return out
}

// --- validation ----------------------------------------------------------------------------------------------------

// shopPhoneRe is a shop's phone as people write it: digits (ASCII or Bangla) with spaces, brackets, dots and dashes,
// a leading + and an area code in brackets first, as in "(02) 9000 0000" outside Bangladesh (BUG-0600 review).
var shopPhoneRe = regexp.MustCompile(`^\+?\(?[0-9০-৯][0-9০-৯ ().\-]*$`)

func normalizeShopDetails(in ShopDetailsInput) (ShopDetails, error) {
	var fes []apperr.FieldError
	field := func(name, v string, max int) string {
		v = strings.TrimSpace(v)
		if utf8.RuneCountInString(v) > max {
			fes = append(fes, apperr.Field(name, "too_long", fmt.Sprintf("at most %d characters", max)))
			return ""
		}
		return cleanText(v, max)
	}
	d := ShopDetails{LegalName: field("legal_name", in.LegalName, maxLegalName), Address: field("address", in.Address, maxShopAddress),
		Phone: field("phone", in.Phone, maxShopPhone), Email: field("email", in.Email, maxShopEmail)}
	if d.Phone != "" {
		digits := 0
		for _, r := range d.Phone {
			if unicode.IsDigit(r) {
				digits++
			}
		}
		if !shopPhoneRe.MatchString(d.Phone) || digits < 6 {
			fes = append(fes, apperr.Field("phone", "invalid", "a phone number: digits, spaces, + ( ) . and - only"))
		}
	}
	if d.Email != "" {
		if a, err := mail.ParseAddress(d.Email); err != nil || a.Address != d.Email || !strings.Contains(d.Email[strings.LastIndex(d.Email, "@")+1:], ".") {
			fes = append(fes, apperr.Field("email", "invalid", "an e-mail address such as shop@example.com"))
		}
	}
	if len(fes) > 0 {
		return ShopDetails{}, apperr.Invalid("invalid shop details", fes...)
	}
	return d, nil
}

// cleanPolicyBody keeps a policy's paragraphs: line ends normalised, control characters dropped, trailing spaces and
// runs of blank lines trimmed. A text that is too long is refused, never cut (a legal text must not lose its end).
func cleanPolicyBody(raw string) (string, error) {
	raw = strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
	var b strings.Builder
	for _, r := range raw {
		if r == '\t' {
			r = ' '
		}
		if unicode.IsControl(r) && r != '\n' {
			continue
		}
		b.WriteRune(r)
	}
	lines := strings.Split(b.String(), "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, ln := range lines {
		ln = strings.TrimRightFunc(ln, unicode.IsSpace)
		if ln == "" {
			if blank++; blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, ln)
	}
	body := strings.TrimSpace(strings.Join(out, "\n"))
	switch n := utf8.RuneCountInString(body); {
	case n == 0:
		return "", apperr.Invalid("invalid policy", apperr.Field("body", "required", "write the policy's text"))
	case n < minPolicyBody:
		return "", apperr.Invalid("invalid policy", apperr.Field("body", "too_short", fmt.Sprintf("at least %d characters", minPolicyBody)))
	case n > maxPolicyBody:
		return "", apperr.Invalid("invalid policy", apperr.Field("body", "too_long", fmt.Sprintf("at most %d characters", maxPolicyBody)))
	}
	return body, nil
}

// --- SQL -------------------------------------------------------------------------------------------------------------

func (store) shopDetails(ctx context.Context, tx pgx.Tx) (ShopDetails, error) {
	var d ShopDetails
	var at time.Time
	err := tx.QueryRow(ctx, `SELECT legal_name, address, phone, email, updated_by, updated_at FROM checkout.shop_details`).
		Scan(&d.LegalName, &d.Address, &d.Phone, &d.Email, &d.UpdatedBy, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return ShopDetails{}, nil
	}
	d.UpdatedAt = &at
	return d, err
}

func (store) upsertShopDetails(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, d ShopDetails) error {
	_, err := tx.Exec(ctx, `INSERT INTO checkout.shop_details (tenant_id, legal_name, address, phone, email, updated_by, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (tenant_id) DO UPDATE SET legal_name=EXCLUDED.legal_name, address=EXCLUDED.address, phone=EXCLUDED.phone,
			email=EXCLUDED.email, updated_by=EXCLUDED.updated_by, updated_at=EXCLUDED.updated_at`,
		tenantID, d.LegalName, d.Address, d.Phone, d.Email, d.UpdatedBy, *d.UpdatedAt)
	return err
}

const policyCols = `kind, version, body, source, published_by, published_at`

func scanPolicy(row pgx.Row) (ShopPolicy, error) {
	var p ShopPolicy
	err := row.Scan(&p.Kind, &p.Version, &p.Body, &p.Source, &p.PublishedBy, &p.PublishedAt)
	return p, err
}

// currentPolicies are the published policies: the newest version of each kind, unless it is a withdrawal.
func (store) currentPolicies(ctx context.Context, tx pgx.Tx) ([]ShopPolicy, error) {
	return db.All(ctx, tx, scanPolicy, `SELECT `+policyCols+` FROM (
		SELECT DISTINCT ON (kind) `+policyCols+` FROM checkout.shop_policies ORDER BY kind, version DESC) p
		WHERE source <> 'withdrawn'`)
}

// lockPolicy serialises changes to one policy of a tenant (two publishes never race to the same version) and returns
// its newest version (withdrawn included); found is false for a policy never published.
func (store) lockPolicy(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, kind string) (ShopPolicy, bool, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, tenantID.String()+"|checkout.shop_policy|"+kind); err != nil {
		return ShopPolicy{}, false, err
	}
	p, err := scanPolicy(tx.QueryRow(ctx, `SELECT `+policyCols+` FROM checkout.shop_policies WHERE kind=$1 ORDER BY version DESC LIMIT 1`, kind))
	if errors.Is(err, pgx.ErrNoRows) {
		return ShopPolicy{Kind: kind}, false, nil
	}
	return p, err == nil, err
}

func (store) insertPolicy(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p ShopPolicy) error {
	_, err := tx.Exec(ctx, `INSERT INTO checkout.shop_policies (tenant_id, kind, version, body, source, published_by, published_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, tenantID, p.Kind, p.Version, p.Body, p.Source, p.PublishedBy, p.PublishedAt)
	return err
}

func (store) insertConsent(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c Consent) error {
	pol, err := json.Marshal(c.Policies)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO checkout.consents (id, tenant_id, link_id, submission_id, order_id, context, payment_method,
		policies, network_notice_version, device_hmac, ip, user_agent, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		c.ID, tenantID, c.LinkID, c.SubmissionID, c.OrderID, c.Context, c.PaymentMethod, pol, c.NetworkNoticeVersion, c.deviceHMAC, c.IP,
		c.UserAgent, c.CreatedAt)
	return err
}

// hasConsent reports whether an order's payer agreed (in context) to exactly these versions. Consents are written in
// consentKinds order (sameConsent checked first), so the jsonb arrays compare equal.
func (store) hasConsent(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, where string, policies []PolicyVersion) (bool, error) {
	pol, err := json.Marshal(policies)
	if err != nil {
		return false, err
	}
	var ok bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM checkout.consents WHERE order_id=$1 AND context=$2 AND policies=$3::jsonb)`,
		orderID, where, pol).Scan(&ok)
	return ok, err
}

// consentsOfLink lists a link's consents, newest first (the link detail).
func (store) consentsOfLink(ctx context.Context, tx pgx.Tx, linkID uuid.UUID, limit int) ([]Consent, error) {
	rows, err := tx.Query(ctx, `SELECT id, link_id, submission_id, order_id, context, payment_method, policies, network_notice_version,
		ip, user_agent, created_at FROM checkout.consents WHERE link_id=$1 ORDER BY created_at DESC, id DESC LIMIT $2`, linkID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Consent{}
	for rows.Next() {
		var c Consent
		var pol []byte
		if err := rows.Scan(&c.ID, &c.LinkID, &c.SubmissionID, &c.OrderID, &c.Context, &c.PaymentMethod, &pol, &c.NetworkNoticeVersion,
			&c.IP, &c.UserAgent, &c.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(pol, &c.Policies); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
