package checkout_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Beta D6: the checkout page's random device code is collected only where shield scores it (shield.device_reuse on for
// the workspace: the page payload's rules.device_check), kept only as its pseudonym (contracts.DeviceHMAC), on the
// order's consent record, and only when the page showed a notice that names the device code (version 2026-12-25).
// shield reads it through contracts.ShopperNotices.DeviceKey; it is never in an API answer, it is forgotten after 30
// days, and at once when the order's contact is erased.
func TestDeviceKeyOnTheOrdersConsent(t *testing.T) {
	h := setup(t)
	notices := ports.MustGet[contracts.ShopperNotices](h.env.Deps.Ports)
	ctx := context.Background()
	const key = "0123456789abcdef0123456789abcdef"
	want := contracts.DeviceHMAC(h.env.Deps.Config.PIIPepper, key)
	if want == "" || want == key || len(want) != 64 {
		t.Fatalf("DeviceHMAC(%q) = %q", key, want)
	}
	submit := func(body map[string]any) (string, string, uuid.UUID) {
		t.Helper()
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", with(goodSubmit(), body)), 201)
		id := h.linkID(t, tok)
		d := h.detail(t, id)
		if len(d.Submissions) != 1 || d.Submissions[0].OrderID == nil {
			t.Fatalf("submissions = %+v", d.Submissions)
		}
		v, at, err := notices.DeviceKey(ctx, h.tenant, *d.Submissions[0].OrderID)
		must.NoErr(t, err)
		// the consent's time comes with the pseudonym (shield's copies keep it: the 30 days run from the order)
		if (v == "") != at.IsZero() || (v != "" && !at.Equal(h.env.Clock.Now())) {
			t.Fatalf("device key %q recorded at %v, want the submission's time %v", v, at, h.env.Clock.Now())
		}
		raw := h.env.Do(t, "GET", "/v1/checkout/links/"+id.String(), h.env.Token(t), nil).Body.String()
		return v, raw, *d.Submissions[0].OrderID
	}

	deviceCheck := func(tok string) bool {
		t.Helper()
		v := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
		return v.Rules != nil && v.Rules.DeviceCheck
	}
	// shield's flag unknown (no shield) or off: the page is told not to collect a code, and one sent anyway is dropped
	if got, _, _ := submit(map[string]any{"network_notice_version": contracts.ShopperNoticeVersion, "device_key": key}); got != "" {
		t.Fatalf("no shield: device key %q recorded", got)
	}
	h.env.Deps.Flags.Register(flags.Def{Key: contracts.FlagShieldDeviceReuse, Module: "shield", Default: false})
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	if deviceCheck(tok) {
		t.Fatal("the page is told to collect the device code while shield.device_reuse is off")
	}
	if got, _, _ := submit(map[string]any{"network_notice_version": contracts.ShopperNoticeVersion, "device_key": key}); got != "" {
		t.Fatalf("flag off: device key %q recorded", got)
	}
	must.NoErr(t, h.env.Deps.Flags.Set(ctx, &h.tenant, contracts.FlagShieldDeviceReuse, true, "test"))
	if !deviceCheck(tok) {
		t.Fatal("the page is not told to collect the device code while shield.device_reuse is on")
	}

	// the current notice names the device code: the pseudonym is recorded, never the code, never in the link detail
	got, detail, order := submit(map[string]any{"network_notice_version": contracts.ShopperNoticeVersion, "device_key": key})
	if got != want {
		t.Fatalf("device key of the order = %q, want %q", got, want)
	}
	if strings.Contains(detail, want) || strings.Contains(detail, key) {
		t.Fatal("the link detail shows the device pseudonym or the code")
	}
	var leaked int
	if err := h.env.DB.InTenantReadTx(ctx, h.tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM checkout.consents WHERE strpos(consents::text, $1) > 0)
			+ (SELECT count(*) FROM checkout.submissions WHERE strpos(submissions::text, $1) > 0)`, key).Scan(&leaked)
	}); err != nil || leaked != 0 {
		t.Fatalf("the raw device code is stored in %d rows (%v)", leaked, err)
	}

	// the 2026-12-07 notice did not name it, a malformed code is not hashed, and without a notice nothing is kept
	for name, body := range map[string]map[string]any{
		"old notice":  {"network_notice_version": "2026-12-07", "device_key": key},
		"bad shape":   {"network_notice_version": contracts.ShopperNoticeVersion, "device_key": strings.ToUpper(key)},
		"empty":       {"network_notice_version": contracts.ShopperNoticeVersion, "device_key": ""},
		"no notice":   {"device_key": key},
		"short":       {"network_notice_version": contracts.ShopperNoticeVersion, "device_key": key[:31]},
		"padded hash": {"network_notice_version": contracts.ShopperNoticeVersion, "device_key": " " + key + "x"},
	} {
		if got, _, _ := submit(body); got != "" {
			t.Errorf("%s: device key %q recorded", name, got)
		}
	}
	// another workspace's order is never answered
	if v, _, _ := notices.DeviceKey(ctx, testkit.NewTenant(t, h.env.DB), order); v != "" {
		t.Fatalf("another workspace read the device key: %q", v)
	}

	// the erasure of the order's contact forgets it at once (a re-assessment would hand it to shield again); plain
	// archiving and another contact's erasure keep it
	snap, err := h.ord.GetOrder(ctx, h.tenant, order)
	if err != nil || snap.ContactID == nil {
		t.Fatalf("the order has no contact: %+v (%v)", snap, err)
	}
	h.publish(t, "crm.contact.archived", map[string]any{"contact_id": *snap.ContactID, "reason": "archived"})
	h.publish(t, "crm.contact.archived", map[string]any{"contact_id": uuid.New(), "reason": "erasure"})
	if v, _, _ := notices.DeviceKey(ctx, h.tenant, order); v != want {
		t.Fatalf("archiving forgot the device key: %q", v)
	}
	h.publish(t, "crm.contact.archived", map[string]any{"contact_id": *snap.ContactID, "reason": "erasure"})
	if v, _, _ := notices.DeviceKey(ctx, h.tenant, order); v != "" {
		t.Fatalf("the erased contact's order still answers its device key: %q", v)
	}
	// and through checkout's own links when sales does not know the contact any more
	got, _, order2 := submit(map[string]any{"network_notice_version": contracts.ShopperNoticeVersion, "device_key": key})
	if got != want {
		t.Fatalf("device key of the second order = %q", got)
	}
	snap2, _ := h.ord.GetOrder(ctx, h.tenant, order2)
	if snap2.ContactID == nil {
		t.Fatal("the second order has no contact")
	}
	ports.Replace[contracts.Orders](h.env.Deps.Ports, contracts.Orders(&noContactOrders{fakeOrders: h.ord}))
	h.publish(t, "crm.contact.archived", map[string]any{"contact_id": *snap2.ContactID, "reason": "erasure"})
	ports.Replace[contracts.Orders](h.env.Deps.Ports, contracts.Orders(h.ord))
	if v, _, _ := notices.DeviceKey(ctx, h.tenant, order2); v != "" {
		t.Fatalf("erasure through the order-status link left the device key: %q", v)
	}

	// 30 days later the port no longer answers it, and the daily job blanks the column
	if got, _, order = submit(map[string]any{"network_notice_version": contracts.ShopperNoticeVersion, "device_key": key}); got != want {
		t.Fatalf("device key of the third order = %q", got)
	}
	h.env.Clock.Advance(contracts.DeviceKeyRetention + time.Hour)
	if v, _, _ := notices.DeviceKey(ctx, h.tenant, order); v != "" {
		t.Fatalf("a device key older than 30 days is still answered: %q", v)
	}
	n, err := checkout.ForgetDeviceKeysForTest(h.mod)
	if err != nil || n != 1 {
		t.Fatalf("forgotten %d (%v), want 1", n, err)
	}
	if n, _ := checkout.ForgetDeviceKeysForTest(h.mod); n != 0 {
		t.Fatalf("forgotten again: %d", n)
	}
}

// noContactOrders is sales answering no order for any contact (the erasure then finds the orders through checkout's
// own links).
type noContactOrders struct{ *fakeOrders }

func (noContactOrders) ListOrdersByContact(context.Context, uuid.UUID, uuid.UUID, int) ([]contracts.OrderSnapshot, error) {
	return nil, nil
}
