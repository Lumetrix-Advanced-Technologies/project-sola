package checkout_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0600 (founders' default of 2026-12-18 for Q73): the shopper pages show the content SSLCommerz's website review
// lists, from the merchant's own settings, and nothing is invented on the merchant's behalf.

// policyText is a reviewed policy of the merchant's own, long enough to publish.
func policyText(kind string) string {
	return "Dhaka Threads Ltd " + kind + " policy.\n\nWe answer every question within 72 hours at shop@dhakathreads.test."
}

func (h *harness) publishPolicy(t *testing.T, kind, body string) checkout.ShopView {
	t.Helper()
	return testkit.StatusJSON[checkout.ShopView](t, h.api(t, "owner", "PUT", "/shop/policies/"+kind, map[string]any{"body": body, "reviewed": true}), 200)
}

// shieldIdentity sets shield's merchant_identity_* (checkout only reads them: one number for every shopper page).
func (h *harness) shieldIdentity(t *testing.T, typ, number string) {
	t.Helper()
	sp := shield.New().Manifest().Settings
	if err := h.env.Deps.Settings.Register(shield.ModuleID, sp.Schema, sp.Defaults); err != nil {
		t.Fatal(err)
	}
	if _, err := h.env.Deps.Settings.Set(context.Background(), &h.tenant, shield.ModuleID,
		map[string]any{"merchant_identity_type": typ, "merchant_identity_number": number}, "test"); err != nil {
		t.Fatalf("shield settings: %v", err)
	}
}

// completeShopSite gives the shop every item of the setup checklist.
func (h *harness) completeShopSite(t *testing.T) {
	t.Helper()
	testkit.StatusJSON[checkout.ShopView](t, h.api(t, "owner", "PUT", "/shop/details", map[string]any{"legal_name": "Dhaka Threads Ltd",
		"address": "House 12, Road 5, Dhanmondi, Dhaka 1205", "phone": "+880 1712-345678", "email": "shop@dhakathreads.test"}), 200)
	h.shieldIdentity(t, "trade_licence", "TRAD/DNCC/012345/2024")
	for _, k := range checkout.PolicyKinds {
		h.publishPolicy(t, k, policyText(k))
	}
}

func (h *harness) site(t *testing.T, token string) *checkout.PublicSite {
	t.Helper()
	return testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200).Site
}

// shown are the consent policies' versions a page shows (what the page sends as accepted_policies).
func shown(s *checkout.PublicSite) []checkout.PolicyVersion {
	out := []checkout.PolicyVersion{}
	if s == nil {
		return out
	}
	for _, p := range s.Policies {
		if slices.Contains(s.ConsentPolicies, p.Kind) {
			out = append(out, checkout.PolicyVersion{Kind: p.Kind, Version: p.Version})
		}
	}
	return out
}

// agreeing ticks the consent box the way the page does: accept_terms with the versions the link's page shows now.
func (h *harness) agreeing(t *testing.T, token string) map[string]any {
	t.Helper()
	return map[string]any{"accept_terms": true, "accepted_policies": shown(h.site(t, token))}
}

// shopSitePort is checkout's contracts.ShopSite (the Links port's extension shield reads).
func (h *harness) shopSitePort(t *testing.T) contracts.ShopSite {
	t.Helper()
	ss, ok := ports.MustGet[contracts.Links](h.env.Deps.Ports).(contracts.ShopSite)
	if !ok {
		t.Fatal("checkout's Links port does not implement contracts.ShopSite")
	}
	return ss
}

func fieldsOf(rec *httptest.ResponseRecorder) string {
	var p struct {
		Errors []struct {
			Field string `json:"field"`
			Code  string `json:"code"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	var out []string
	for _, e := range p.Errors {
		out = append(out, e.Field+":"+e.Code)
	}
	return strings.Join(out, ",")
}

// The merchant fills its details and policies from the console; the checklist says what is missing; the pages show
// what was published, and only that.
func TestShopSiteDetailsPoliciesAndChecklist(t *testing.T) {
	h := setup(t)
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	if s := h.site(t, tok); s != nil {
		t.Fatalf("a shop that gave nothing shows nothing: %+v", s)
	}
	v := testkit.StatusJSON[checkout.ShopView](t, h.api(t, "viewer", "GET", "/shop", nil), 200)
	if v.Complete || v.SellerName != "Dhaka Threads" || len(v.Policies) != 0 || len(v.Checklist) != 9 || !v.CardNeedsComplete {
		t.Fatalf("empty shop = %+v", v)
	}
	for _, c := range v.Checklist {
		if c.Done || (c.Key == "identity_number") != (c.Module == "shield") {
			t.Fatalf("checklist item %+v", c)
		}
	}

	// only checkout.settings.manage changes it; bad values are field errors and nothing is written
	for _, role := range []string{"viewer", "accountant", "warehouse"} {
		testkit.Status(t, h.api(t, role, "PUT", "/shop/details", map[string]any{"legal_name": "X"}), 403)
		testkit.Status(t, h.api(t, role, "PUT", "/shop/policies/terms", map[string]any{"body": policyText("terms"), "reviewed": true}), 403)
	}
	rec := h.api(t, "owner", "PUT", "/shop/details", map[string]any{"legal_name": strings.Repeat("x", 201), "phone": "call me", "email": "not-an-email"})
	if rec.Code != 400 || fieldsOf(rec) != "legal_name:too_long,phone:invalid,email:invalid" {
		t.Fatalf("bad details = %d %s", rec.Code, rec.Body)
	}
	testkit.Status(t, h.api(t, "owner", "PUT", "/shop/details", map[string]any{"legal_name": "Dhaka Threads Ltd", "nope": 1}), 400)
	v = testkit.StatusJSON[checkout.ShopView](t, h.api(t, "sales", "PUT", "/shop/details", map[string]any{"legal_name": "  Dhaka   Threads Ltd ",
		"address": "House 12, Road 5, Dhanmondi, Dhaka 1205", "phone": "০১৭১২-৩৪৫৬৭৮", "email": "shop@dhakathreads.test"}), 200)
	if d := v.Details; d.LegalName != "Dhaka Threads Ltd" || d.Phone != "০১৭১২-৩৪৫৬৭৮" || d.UpdatedAt == nil || !strings.HasPrefix(d.UpdatedBy, "user:") {
		t.Fatalf("details = %+v", d)
	}
	s := h.site(t, tok)
	if s == nil || s.LegalName != "Dhaka Threads Ltd" || s.Email != "shop@dhakathreads.test" || s.Identity != nil || len(s.Policies) != 0 || len(s.ConsentPolicies) != 0 {
		t.Fatalf("page site = %+v", s)
	}

	// the templates: the shop's own details filled in, a blank for every fact only the merchant knows, never the vendor
	for _, lang := range []string{"en", "bn"} {
		tpl := testkit.StatusJSON[checkout.PolicyTemplates](t, h.api(t, "viewer", "GET", "/shop/templates?lang="+lang, nil), 200)
		if len(tpl.Templates) != 4 {
			t.Fatalf("%s templates = %+v", lang, tpl)
		}
		for _, x := range tpl.Templates {
			if x.Blanks == 0 || !strings.Contains(x.Body, "[[") || vendorNamed(x.Body) || ((x.Kind == checkout.PolicyTerms || x.Kind == checkout.PolicyPrivacy) && !strings.Contains(x.Body, "Dhaka Threads Ltd")) ||
				(x.Kind != checkout.PolicyPrivacy && !strings.Contains(x.Body, "shop@dhakathreads.test")) {
				t.Fatalf("%s %s template = %+v", lang, x.Kind, x)
			}
			if lang == "bn" && !strings.ContainsAny(x.Body, "অআইউএওকখগঘচছজঝটঠডঢণতথদধনপফবভমযরলশষসহ") {
				t.Fatalf("bn %s template is not Bangla: %q", x.Kind, x.Body)
			}
			if x.Kind == checkout.PolicyDelivery && !strings.Contains(x.Body, "Dhaka") && !strings.Contains(x.Body, "ঢাকা") {
				t.Fatalf("a Bangladeshi shop's delivery template names the Dhaka zones: %q", x.Body)
			}
		}
	}
	testkit.Status(t, h.api(t, "viewer", "GET", "/shop/templates?lang=fr", nil), 400)

	// BUG-0600 (review): the privacy template never promises less than the platform does with the shopper's details,
	// which a merchant cannot know from its review: the IP address and browser recorded with every submit and consent,
	// every kind of recipient (the delivering courier, couriers' delivery-history checks of the phone, the payment
	// provider, the phone, SMS and chat services, the advertising platform the order came through — closer's
	// Conversions API is on by default and sends Meta a hashed Purchase event, BUG-1139 — and the software that runs
	// the page), no "only these", and no keeping period (submissions and consents are the dispute record; nothing
	// deletes them). Whom else the shop shares with, and whether it sends offers, are the merchant's blanks; filled, it
	// publishes.
	for lang, want := range map[string]struct{ says, never []string }{
		"en": {says: []string{"Dhaka Threads Ltd", "internet (IP) address and browser", "the delivery company that delivers your order",
			"earlier deliveries to your phone number", "the payment provider you choose", "phone, SMS and chat services",
			"the advertising or messaging platform your order came through", "with your details scrambled first",
			"the company whose software runs this page", "[[anyone else you share these details with", "[[whether you also send customers offers",
			"as our business records", "shop@dhakathreads.test"},
			never: []string{"only with", "[[how long", "We keep your order records for"}},
		"bn": {says: []string{"Dhaka Threads Ltd", "ইন্টারনেট (আইপি) ঠিকানা ও ব্রাউজারের তথ্য", "যে কুরিয়ার আপনার অর্ডার ডেলিভারি করে",
			"আগের ডেলিভারিগুলো গ্রহণ বা ফেরত", "পেমেন্ট প্রদানকারী", "ফোন, এসএমএস ও চ্যাট সেবা", "বিজ্ঞাপন বা মেসেজিং প্ল্যাটফর্মের মাধ্যমে এসেছে",
			"স্ক্র্যাম্বল", "যে প্রতিষ্ঠানের সফটওয়্যার এই পেজটি চালায়",
			"[[আর কারও সাথে এই তথ্য শেয়ার করলে", "[[গ্রাহকদের অফার বা খবর পাঠান কিনা", "ব্যবসার রেকর্ড হিসেবে", "shop@dhakathreads.test"},
			never: []string{"শুধু আপনার অর্ডার ডেলিভারি করা কুরিয়ার", "[[কতদিন"}},
	} {
		tpl := testkit.StatusJSON[checkout.PolicyTemplates](t, h.api(t, "viewer", "GET", "/shop/templates?lang="+lang, nil), 200)
		privacy := tpl.Templates[2]
		if privacy.Kind != checkout.PolicyPrivacy || privacy.Blanks != 2 {
			t.Fatalf("%s privacy template = %+v", lang, privacy)
		}
		for _, w := range want.says {
			if !strings.Contains(privacy.Body, w) {
				t.Errorf("%s privacy template does not say %q:\n%s", lang, w, privacy.Body)
			}
		}
		for _, w := range want.never {
			if strings.Contains(privacy.Body, w) {
				t.Errorf("%s privacy template says %q:\n%s", lang, w, privacy.Body)
			}
		}
		if rec := h.api(t, "owner", "PUT", "/shop/policies/privacy", map[string]any{"body": privacy.Body, "source": "template", "reviewed": true}); rec.Code != 422 || code(rec) != "template_blanks_left" {
			t.Fatalf("%s privacy template unfilled = %d %s", lang, rec.Code, rec.Body)
		}
		testkit.Status(t, h.api(t, "owner", "PUT", "/shop/policies/privacy", map[string]any{"body": blankFill(privacy.Body), "source": "template", "reviewed": true}), 200)
		testkit.Status(t, h.api(t, "owner", "DELETE", "/shop/policies/privacy", nil), 200)
	}

	// a template is published only with its blanks filled and the merchant's review confirmed
	tpl := testkit.StatusJSON[checkout.PolicyTemplates](t, h.api(t, "owner", "GET", "/shop/templates", nil), 200)
	refund := tpl.Templates[1]
	if refund.Kind != checkout.PolicyRefund {
		t.Fatalf("template order = %+v", tpl.Templates)
	}
	rec = h.api(t, "owner", "PUT", "/shop/policies/refund", map[string]any{"body": refund.Body, "source": "template", "reviewed": true})
	if rec.Code != 422 || code(rec) != "template_blanks_left" {
		t.Fatalf("unfilled template = %d %s", rec.Code, rec.Body)
	}
	filled := blankFill(refund.Body)
	// BUG-0600 (review): a blank whose brackets were partly deleted is still a blank, never a placeholder shoppers read
	first := strings.Index(refund.Body, "[[number of days]]")
	for name, broken := range map[string]string{
		"closing brackets deleted": refund.Body[:first] + "[[number of days" + blankFill(refund.Body[first+len("[[number of days]]"):]),
		"a bracket left each side": refund.Body[:first] + "[number of days]" + blankFill(refund.Body[first+len("[[number of days]]"):]),
		"opening brackets deleted": refund.Body[:first] + "number of days]]" + blankFill(refund.Body[first+len("[[number of days]]"):]),
		"a stray [[":               filled + "\n\nAsk us [[ anything.",
		"a stray ]]":               filled + "\n\nAsk us ]] anything.",
		"a Bangla blank left half": filled + "\n\n[[দিনের সংখ্যা দিনের মধ্যে",
	} {
		rec = h.api(t, "owner", "PUT", "/shop/policies/refund", map[string]any{"body": broken, "source": "template", "reviewed": true})
		if rec.Code != 422 || code(rec) != "template_blanks_left" {
			t.Fatalf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}
	rec = h.api(t, "owner", "PUT", "/shop/policies/refund", map[string]any{"body": filled, "source": "template"})
	if rec.Code != 422 || code(rec) != "review_required" {
		t.Fatalf("not reviewed = %d %s", rec.Code, rec.Body)
	}
	for body, want := range map[string]string{"": "body:required", "too short": "body:too_short", strings.Repeat("y", 20001): "body:too_long"} {
		if rec := h.api(t, "owner", "PUT", "/shop/policies/refund", map[string]any{"body": body, "reviewed": true}); rec.Code != 400 || fieldsOf(rec) != want {
			t.Fatalf("body %.20q = %d %s", body, rec.Code, rec.Body)
		}
	}
	testkit.Status(t, h.api(t, "owner", "PUT", "/shop/policies/refund", map[string]any{"body": filled, "source": "copied", "reviewed": true}), 400)
	testkit.Status(t, h.api(t, "owner", "PUT", "/shop/policies/cookies", map[string]any{"body": filled, "reviewed": true}), 404)
	v = testkit.StatusJSON[checkout.ShopView](t, h.api(t, "owner", "PUT", "/shop/policies/refund",
		map[string]any{"body": "  " + strings.ReplaceAll(filled, "\n", "\r\n") + "\n\n\n\n", "source": "template", "reviewed": true}), 200)
	if len(v.Policies) != 1 || v.Policies[0].Version != 1 || v.Policies[0].Source != "template" || v.Policies[0].Body != filled {
		t.Fatalf("published = %+v", v.Policies)
	}
	// a single bracket of the merchant's own is text, not a blank
	if v = h.publishPolicy(t, "privacy", policyText("privacy")+" Records [paper and digital] are kept safe."); len(v.Policies) != 2 {
		t.Fatalf("own brackets = %+v", v.Policies)
	}
	testkit.Status(t, h.api(t, "owner", "DELETE", "/shop/policies/privacy", nil), 200)
	// the same text again publishes nothing new; an edit is version 2
	if v = h.publishPolicy(t, "refund", filled); v.Policies[0].Version != 1 {
		t.Fatalf("same text = version %d", v.Policies[0].Version)
	}
	if v = h.publishPolicy(t, "refund", filled+"\n\nReturns are free inside Dhaka."); v.Policies[0].Version != 2 || v.Policies[0].Source != "own" {
		t.Fatalf("edited = %+v", v.Policies[0])
	}
	h.publishPolicy(t, "terms", policyText("terms"))

	// the page lists what is published, and the shopper reads its current text
	s = h.site(t, tok)
	if s == nil || len(s.Policies) != 2 || s.Policies[0].Kind != "terms" || s.Policies[1].Kind != "refund" || s.Policies[1].Version != 2 ||
		strings.Join(s.ConsentPolicies, ",") != "terms,refund" {
		t.Fatalf("page site = %+v", s)
	}
	p := testkit.StatusJSON[checkout.PublicPolicy](t, h.pub(t, "GET", "/links/"+tok+"/policies/refund", nil), 200)
	if p.Version != 2 || !strings.HasSuffix(p.Body, "Returns are free inside Dhaka.") {
		t.Fatalf("public refund policy = %+v", p)
	}
	for _, kind := range []string{"privacy", "cookies"} {
		if rec := h.pub(t, "GET", "/links/"+tok+"/policies/"+kind, nil); rec.Code != 404 || code(rec) != "policy_not_found" {
			t.Fatalf("%s = %d %s", kind, rec.Code, rec.Body)
		}
	}
	if rec := h.pub(t, "GET", "/links/not-a-token/policies/terms", nil); rec.Code != 404 || code(rec) != "link_not_found" {
		t.Fatalf("forged token = %d %s", rec.Code, rec.Body)
	}

	// withdrawn: off the page (the versions shoppers agreed to stay on record)
	v = testkit.StatusJSON[checkout.ShopView](t, h.api(t, "owner", "DELETE", "/shop/policies/terms", nil), 200)
	if len(v.Policies) != 1 || v.Policies[0].Kind != "refund" {
		t.Fatalf("after the withdrawal = %+v", v.Policies)
	}
	testkit.Status(t, h.api(t, "owner", "DELETE", "/shop/policies/terms", nil), 200) // twice: nothing more
	testkit.Status(t, h.pub(t, "GET", "/links/"+tok+"/policies/terms", nil), 404)
	if s = h.site(t, tok); strings.Join(s.ConsentPolicies, ",") != "refund" {
		t.Fatalf("consent after the withdrawal = %v", s.ConsentPolicies)
	}
	if v = h.publishPolicy(t, "terms", policyText("terms")); v.Policies[0].Kind != "terms" || v.Policies[0].Version != 3 {
		t.Fatalf("republished terms = %+v", v.Policies)
	}

	// shield's identity number is the one every page shows
	h.shieldIdentity(t, "trade_licence", "TRAD/DNCC/012345/2024")
	if s = h.site(t, tok); s.Identity == nil || s.Identity.Label != "Trade licence" || s.Identity.LabelBN == "" || s.Identity.Number != "TRAD/DNCC/012345/2024" {
		t.Fatalf("identity = %+v", s.Identity)
	}
	h.publishPolicy(t, "privacy", policyText("privacy"))
	h.publishPolicy(t, "delivery", policyText("delivery"))
	if v = testkit.StatusJSON[checkout.ShopView](t, h.api(t, "viewer", "GET", "/shop", nil), 200); !v.Complete || len(v.Policies) != 4 {
		t.Fatalf("complete shop = %+v", v)
	}
	// every change is audited
	for _, action := range []string{"checkout.shop.details_updated", "checkout.shop.policy_published", "checkout.shop.policy_withdrawn"} {
		if n := auditCount(t, h, action); n == 0 {
			t.Errorf("no %s audit entry", action)
		}
	}
}

// blankFill fills a template's blanks the way a merchant would.
func blankFill(body string) string {
	for strings.Contains(body, "[[") {
		i := strings.Index(body, "[[")
		j := strings.Index(body[i:], "]]")
		body = body[:i] + "7" + body[i+j+2:]
	}
	return body
}

// Paying online, the shopper first ticks the unchecked box agreeing to the shop's published terms, refund and privacy
// policies; the versions agreed to are recorded with the order. Cash on delivery and a shop without policies are as
// before.
func TestConsentBeforePayingOnline(t *testing.T) {
	h := setupOnline(t)
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201) // nothing published: no box

	h.publishPolicy(t, "terms", policyText("terms"))
	h.publishPolicy(t, "refund", policyText("refund"))
	h.publishPolicy(t, "delivery", policyText("delivery")) // not part of the consent
	_, tok = h.issue(t, h.cart(cl(h.hoodie, 1)))
	if s := h.site(t, tok); s == nil || strings.Join(s.ConsentPolicies, ",") != "terms,refund" {
		t.Fatalf("consent policies = %+v", s)
	}
	orders := h.ord.createCount()
	rec := h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash"))
	if rec.Code != 400 || fieldsOf(rec) != "accept_terms:required" {
		t.Fatalf("online without the box = %d %s", rec.Code, rec.Body)
	}
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", with(onlineSubmit("bkash"), map[string]any{"accept_terms": false})), 400)
	if h.ord.createCount() != orders || len(h.detail(t, h.linkID(t, tok)).Submissions) != 0 {
		t.Fatal("a refused consent created an order or a submission")
	}
	// the quote takes the same body (and ignores the box)
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/quote", with(onlineSubmit("bkash"), h.agreeing(t, tok))), 200)
	// BUG-0600 (review): the box agrees to the versions the page showed; a page opened before the shop changed a
	// policy (or a body naming none) is refused with the versions published now, before anything is created
	for name, accepted := range map[string]any{
		"none named":          nil,
		"an older version":    []map[string]any{{"kind": "terms", "version": 1}, {"kind": "refund", "version": 0}},
		"one policy left out": []map[string]any{{"kind": "terms", "version": 1}},
	} {
		rec := h.pub(t, "POST", "/links/"+tok+"/submit", with(onlineSubmit("bkash"), map[string]any{"accept_terms": true, "accepted_policies": accepted}))
		var p struct {
			Policies []checkout.PolicyVersion `json:"policies"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		if rec.Code != 409 || code(rec) != "policies_changed" || len(p.Policies) != 2 {
			t.Fatalf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}
	if h.ord.createCount() != orders || len(h.detail(t, h.linkID(t, tok)).Submissions) != 0 {
		t.Fatal("a stale consent created an order or a submission")
	}
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", with(onlineSubmit("bkash"), h.agreeing(t, tok))), 201)
	if res.NextAction.Type != checkout.NextPayOnline {
		t.Fatalf("submit = %+v", res)
	}
	d := h.detail(t, h.linkID(t, tok))
	if len(d.Consents) != 1 {
		t.Fatalf("consents = %+v", d.Consents)
	}
	c := d.Consents[0]
	if c.Context != checkout.ConsentCheckout || c.PaymentMethod != "online:bkash" || c.SubmissionID == nil || *c.SubmissionID != d.Submissions[0].ID ||
		c.OrderID == nil || *c.OrderID != *d.Submissions[0].OrderID || len(c.Policies) != 2 ||
		c.Policies[0] != (checkout.PolicyVersion{Kind: "terms", Version: 1}) || c.Policies[1] != (checkout.PolicyVersion{Kind: "refund", Version: 1}) {
		t.Fatalf("consent = %+v", c)
	}
	// a phone retry replays without asking again
	if r := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 200); !r.Replayed {
		t.Fatalf("replay = %+v", r)
	}

	// cash on delivery has no box; a box ticked anyway is recorded with the order
	_, tok = h.issue(t, h.cart(cl(h.hoodie, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", goodSubmit()), 201)
	if d := h.detail(t, h.linkID(t, tok)); len(d.Consents) != 0 {
		t.Fatalf("COD consents = %+v", d.Consents)
	}
	_, tok = h.issue(t, h.cart(cl(h.hoodie, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", with(goodSubmit(), h.agreeing(t, tok))), 201)
	if d := h.detail(t, h.linkID(t, tok)); len(d.Consents) != 1 || d.Consents[0].PaymentMethod != "cod" {
		t.Fatalf("COD with the box = %+v", d.Consents)
	}
	// ticked on cash on delivery but naming other versions: the order goes ahead, no consent is recorded for it
	_, tok = h.issue(t, h.cart(cl(h.hoodie, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", with(goodSubmit(), map[string]any{"accept_terms": true})), 201)
	if d := h.detail(t, h.linkID(t, tok)); len(d.Consents) != 0 {
		t.Fatalf("COD with a stale box = %+v", d.Consents)
	}
	// a new version of the terms while a shopper has the page open: refused, then agreed to as the page now shows it
	_, tok = h.issue(t, h.cart(cl(h.hoodie, 1)))
	before := h.agreeing(t, tok)
	h.publishPolicy(t, "terms", policyText("terms")+" Updated.")
	if rec := h.pub(t, "POST", "/links/"+tok+"/submit", with(onlineSubmit("bkash"), before)); rec.Code != 409 || code(rec) != "policies_changed" {
		t.Fatalf("consent to the old terms = %d %s", rec.Code, rec.Body)
	}
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", with(onlineSubmit("bkash"), h.agreeing(t, tok))), 201)
	if d := h.detail(t, h.linkID(t, tok)); len(d.Consents) != 1 || d.Consents[0].Policies[0] != (checkout.PolicyVersion{Kind: "terms", Version: 2}) {
		t.Fatalf("consent after an edit = %+v", d.Consents)
	}
}

// The advance-fee page (shield's pay button) records the shopper's consent through checkout before paying; a link that
// carries one is kept as that record (never purged).
func TestConsentOnTheAdvancePage(t *testing.T) {
	h := setup(t)
	oid := uuid.New()
	fee := money.BDT(7000)
	_, tok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee, TTL: time.Hour})
	if out := testkit.StatusJSON[map[string]any](t, h.pub(t, "POST", "/links/"+tok+"/consent", map[string]any{"accept_terms": true}), 200); out["recorded"] != false {
		t.Fatalf("no policies = %v", out)
	}
	h.publishPolicy(t, "terms", policyText("terms"))
	h.publishPolicy(t, "privacy", policyText("privacy"))
	if s := h.site(t, tok); s == nil || strings.Join(s.ConsentPolicies, ",") != "terms,privacy" {
		t.Fatalf("advance page site = %+v", s)
	}
	if rec := h.pub(t, "POST", "/links/"+tok+"/consent", map[string]any{"accept_terms": false}); rec.Code != 400 || fieldsOf(rec) != "accept_terms:required" {
		t.Fatalf("unticked = %d %s", rec.Code, rec.Body)
	}
	// shield's pay asks checkout (contracts.ShopSite) whether this order's payer agreed to what is published now
	ss := h.shopSitePort(t)
	if req, given, err := ss.AdvanceConsent(context.Background(), h.tenant, oid); err != nil || !req || given {
		t.Fatalf("before the consent: required %v given %v (%v)", req, given, err)
	}
	// BUG-0600 (review): the versions the page showed, not whatever is current when the request lands
	stale := map[string]any{"accept_terms": true, "accepted_policies": []map[string]any{{"kind": "terms", "version": 1}}}
	if rec := h.pub(t, "POST", "/links/"+tok+"/consent", stale); rec.Code != 409 || code(rec) != "policies_changed" {
		t.Fatalf("stale versions = %d %s", rec.Code, rec.Body)
	}
	if d := h.detail(t, h.linkID(t, tok)); len(d.Consents) != 0 {
		t.Fatalf("a refused consent was recorded: %+v", d.Consents)
	}
	out := testkit.StatusJSON[map[string]any](t, h.pub(t, "POST", "/links/"+tok+"/consent", h.agreeing(t, tok)), 200)
	if out["recorded"] != true {
		t.Fatalf("consent = %v", out)
	}
	if req, given, err := ss.AdvanceConsent(context.Background(), h.tenant, oid); err != nil || !req || !given {
		t.Fatalf("after the consent: required %v given %v (%v)", req, given, err)
	}
	if _, given, _ := ss.AdvanceConsent(context.Background(), h.tenant, uuid.New()); given {
		t.Fatal("another order's payer counts as having agreed")
	}
	id := h.linkID(t, tok)
	d := h.detail(t, id)
	if len(d.Consents) != 1 || d.Consents[0].Context != checkout.ConsentAdvance || d.Consents[0].OrderID == nil || *d.Consents[0].OrderID != oid ||
		d.Consents[0].SubmissionID != nil || len(d.Consents[0].Policies) != 2 {
		t.Fatalf("advance consent = %+v", d.Consents)
	}
	// only an advance page records it here (a checkout records it with the order)
	_, cart := h.issue(t, h.cart(cl(h.hoodie, 1)))
	if rec := h.pub(t, "POST", "/links/"+cart+"/consent", map[string]any{"accept_terms": true}); rec.Code != 422 || code(rec) != "link_purpose_mismatch" {
		t.Fatalf("cart link = %d %s", rec.Code, rec.Body)
	}
	// the shop edits its privacy policy: the earlier consent no longer covers what is published, the payer agrees again
	h.publishPolicy(t, "privacy", policyText("privacy")+" Updated.")
	if req, given, _ := ss.AdvanceConsent(context.Background(), h.tenant, oid); !req || given {
		t.Fatalf("after an edit: required %v given %v", req, given)
	}
	testkit.StatusJSON[map[string]any](t, h.pub(t, "POST", "/links/"+tok+"/consent", h.agreeing(t, tok)), 200)
	if _, given, _ := ss.AdvanceConsent(context.Background(), h.tenant, oid); !given {
		t.Fatal("the consent to the edited policy is not seen")
	}
	// the shopper never paid: the dead link is not purged, its consent stays the record
	h.env.Clock.Advance(48 * time.Hour)
	runner := h.mod.(module.ActionRunner)
	raw, _ := json.Marshal(map[string]any{"older_than_days": 0})
	if _, err := runner.RunAction(context.Background(), module.ActionCall{Key: checkout.ActionPurge, TenantID: &h.tenant, Input: raw}); err != nil {
		t.Fatalf("purge: %v", err)
	}
	if d := h.detail(t, id); d.State != "expired" || len(d.Consents) != 2 {
		t.Fatalf("after the purge = %s %+v", d.State, d.Consents)
	}
}

// SSLCommerz's website review binds the page its payment is offered on: the Bangladesh card contingency's card is offered
// only while the shop's pages carry every item of the checklist; the wallets and cash on delivery do not wait for it.
func TestSSLCommerzCardNeedsTheShopsSite(t *testing.T) {
	h := setupOnline(t, bkashReady(), sslcommerzStatus(true))
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash" {
		t.Fatalf("incomplete shop = %s", got)
	}
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	if rec := h.pub(t, "POST", "/links/"+tok+"/submit", with(onlineSubmit("sslcommerz"), h.agreeing(t, tok))); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "not_available") {
		t.Fatalf("card on an incomplete shop = %d %s", rec.Code, rec.Body)
	}
	h.completeShopSite(t)
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash,online:sslcommerz" {
		t.Fatalf("complete shop = %s", got)
	}
	meta := testkit.StatusJSON[checkout.Meta](t, h.api(t, "owner", "GET", "/meta", nil), 200)
	if got := strings.Join(methods(meta.Payment), ","); got != "cod,online:bkash,online:sslcommerz" {
		t.Fatalf("console meta = %s", got)
	}
	// one item missing again (a policy withdrawn, the identity number cleared): the card goes
	testkit.Status(t, h.api(t, "owner", "DELETE", "/shop/policies/delivery", nil), 200)
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash" {
		t.Fatalf("without the delivery policy = %s", got)
	}
	h.publishPolicy(t, "delivery", policyText("delivery"))
	h.shieldIdentity(t, "trade_licence", "")
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash" {
		t.Fatalf("without the identity number = %s", got)
	}
	// shield's advance-fee page asks the same question through the Links port (contracts.ShopSite)
	ss := h.shopSitePort(t)
	if ss.CardSiteReady(context.Background(), h.tenant) {
		t.Fatal("the port calls an incomplete shop ready")
	}
	h.shieldIdentity(t, "trade_licence", "TRAD/DNCC/012345/2024")
	if !ss.CardSiteReady(context.Background(), h.tenant) {
		t.Fatal("the port calls a complete shop not ready")
	}
}

// BUG-0600 (resumed): a card order paid again from its status page (…/pay after a decline) follows the same rule as the
// card's offer: while the shop's pages lack an item of the checklist, no new SSLCommerz attempt is opened; the order says
// paying online is not possible now and offers cash on delivery. Once the item is back, the retry opens one.
func TestCardRetryNeedsTheShopsSite(t *testing.T) {
	h := setupOnline(t, bkashReady(), sslcommerzStatus(true))
	h.completeShopSite(t)
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", with(onlineSubmit("sslcommerz"), h.agreeing(t, tok))), 201)
	stURL := "/orders/" + res.PublicStatusToken
	h.publishPayment(t, contracts.EventPaymentFailed, h.pay.settle(attemptOf(res.NextAction.PaymentURL), contracts.PaymentFailed))

	testkit.Status(t, h.api(t, "owner", "DELETE", "/shop/policies/refund", nil), 200)
	n := h.pay.requestCount()
	st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "POST", stURL+"/pay", nil), 200)
	if h.pay.requestCount() != n {
		t.Fatalf("a card attempt was opened on an incomplete shop: %+v", h.pay.lastRequest())
	}
	if st.NextAction.Type != checkout.NextPaymentFailed || st.NextAction.FailureCode != "provider_unavailable" ||
		!st.NextAction.CODAvailable || st.Payment == nil || st.Payment.State != "failed" {
		t.Fatalf("retry on an incomplete shop = %+v (payment %+v)", st.NextAction, st.Payment)
	}

	h.publishPolicy(t, "refund", policyText("refund"))
	st = testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "POST", stURL+"/pay", nil), 200)
	if h.pay.requestCount() != n+1 || h.pay.lastRequest().Provider != "sslcommerz" || st.NextAction.Type != checkout.NextPayOnline {
		t.Fatalf("retry on a complete shop = %+v (requests %d)", st.NextAction, h.pay.requestCount()-n)
	}
}

// Outside Bangladesh no registration number is asked for (shield's identity types are Bangladesh's; DCOG binds
// Bangladeshi sellers): the checklist has the other eight items, and the console is told the country (BUG-0600 review).
func TestShopChecklistOutsideBangladesh(t *testing.T) {
	h := setupOnline(t)
	v := testkit.StatusJSON[checkout.ShopView](t, h.api(t, "viewer", "GET", "/shop", nil), 200)
	if v.Country != "BD" || !v.IdentityRequired || len(v.Checklist) != 9 {
		t.Fatalf("Bangladesh = %s %v %d", v.Country, v.IdentityRequired, len(v.Checklist))
	}
	h.inCountry("AU")
	// BUG-0600 (review): a phone written the way people write it outside Bangladesh, an area code in brackets first
	// or dots between the groups, is a phone; words, a lone bracket or too few digits are not
	for phone, ok := range map[string]bool{"(02) 9000 0000": true, "(020) 7946 0000": true, "+44 (0)20 7946 0000": true,
		"+1 (555) 010-0199": true, "01.23.45.67.89": true, "+61 2 9000 0000": true, "০১৭১২-৩৪৫৬৭৮": true,
		"call (02) 9000": false, "(": false, "(02) 90": false, ".02 9000 0000": false, "02 9000 0000 ext 5": false} {
		rec := h.api(t, "owner", "PUT", "/shop/details", map[string]any{"phone": phone})
		if got := rec.Code == 200; got != ok || (!ok && fieldsOf(rec) != "phone:invalid") {
			t.Fatalf("phone %q = %d %s", phone, rec.Code, rec.Body)
		}
	}
	testkit.StatusJSON[checkout.ShopView](t, h.api(t, "owner", "PUT", "/shop/details", map[string]any{"legal_name": "Sydney Threads Pty Ltd",
		"address": "5 Pitt St, Sydney NSW 2000", "phone": "(02) 9000 0000", "email": "shop@sydneythreads.test"}), 200)
	for _, k := range checkout.PolicyKinds {
		h.publishPolicy(t, k, policyText(k))
	}
	v = testkit.StatusJSON[checkout.ShopView](t, h.api(t, "viewer", "GET", "/shop", nil), 200)
	if v.Country != "AU" || v.IdentityRequired || v.CardNeedsComplete || len(v.Checklist) != 8 || !v.Complete || v.Details.Phone != "(02) 9000 0000" {
		t.Fatalf("Australia = %+v", v)
	}
	for _, c := range v.Checklist {
		if c.Key == "identity_number" {
			t.Fatalf("checklist asks for a registration number outside Bangladesh: %+v", v.Checklist)
		}
	}
	tpl := testkit.StatusJSON[checkout.PolicyTemplates](t, h.api(t, "viewer", "GET", "/shop/templates", nil), 200)
	if d := tpl.Templates[3]; d.Kind != checkout.PolicyDelivery || strings.Contains(d.Body, "Dhaka") {
		t.Fatalf("delivery template outside Bangladesh = %+v", d)
	}
}
