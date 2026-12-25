// Owned by module checkout. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/google/uuid"
)

// The shopper fraud-check notice (D-1686, beta plan D1): the EN and BN text of the legal footer draft §3
// (kb/legal/drafts/shopper-page-footer.md, "How your information is used") that every shopper page shows — checkout,
// advance fee, order tracking, try and play (apps/checkout, lib/networkNotice.ts). The checkout page sends the version
// it showed with the order and checkout records it on the order's consent record (checkout.consents); shield shares an
// order with the Owletly network only when it was taken under the notice version recorded as current (shield setting
// network_notice_version, global only).

// ShopperNoticeVersion is the version of the notice the shopper pages show now. A new text is a new version: the pages
// and this constant change together (TestShopperNoticeMatchesThePages), and shield shares nothing taken under it until
// an operator records it as current.
const ShopperNoticeVersion = "2026-12-25"

// shopperNoticeVersions are every version the pages have shown (the current one last). 2026-12-07 (beta D1) named the
// phone number and past delivery results; 2026-12-25 (beta D6) also names the device code (deviceNoticeVersions).
var shopperNoticeVersions = []string{"2026-12-07", ShopperNoticeVersion}

// deviceNoticeVersions are the versions whose text tells the shopper about the device code (beta D6): only a page that
// showed one of them may send a device key, and only such an order's device counts in shield's DEVICE_REUSE.
var deviceNoticeVersions = []string{"2026-12-25"}

// KnownShopperNotice reports whether v is a version the shopper pages have shown: checkout records nothing else.
func KnownShopperNotice(v string) bool {
	for _, k := range shopperNoticeVersions {
		if v == k {
			return true
		}
	}
	return false
}

// ShopperNoticeCoversDevice reports whether notice version v tells the shopper about the device code (beta D6).
func ShopperNoticeCoversDevice(v string) bool {
	for _, k := range deviceNoticeVersions {
		if v == k {
			return true
		}
	}
	return false
}

// The device code (public beta D6, shield's DEVICE_REUSE; kb/architecture/fraud-scoring.md §3.8). Owletly's own checkout
// page keeps one random code per browser (apps/checkout lib/deviceKey.ts: 128 random bits as 32 lowercase hex
// characters in localStorage on the checkout origin, nothing derived from the device itself) and sends it with the
// order. Checkout never stores the code: it keeps DeviceHMAC of it on the order's consent record, and only when the
// page showed a notice version that names it (ShopperNoticeCoversDevice). Every copy of the pseudonym (checkout's
// consent, shield's assessment and the network ledger) is forgotten DeviceKeyRetention after the consent recorded it,
// when the order was taken: a copy made later (a re-assessment) keeps the consent's time and does not restart the 30 days.

// DeviceKeyRetention is how long a device pseudonym is kept anywhere (security.md §6.3; the notice says 30 days).
const DeviceKeyRetention = 30 * 24 * time.Hour

// ValidDeviceKey reports whether k has the shape the checkout page generates (32 lowercase hex characters).
func ValidDeviceKey(k string) bool {
	if len(k) != 32 {
		return false
	}
	for i := 0; i < len(k); i++ {
		if c := k[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// DeviceHMAC is the device pseudonym: hex(HMAC-SHA256(pepper, "owletly:device:v1|" + key)), keyed by the same
// pepper as PhoneHMAC with its own purpose label (security.md §5). "" for a key of any other shape: nothing else is
// ever hashed, so a page cannot make two shoppers share a pseudonym by sending an empty or made-up value.
func DeviceHMAC(pepper, key string) string {
	if !ValidDeviceKey(key) {
		return ""
	}
	m := hmac.New(sha256.New, []byte(pepper))
	m.Write([]byte("owletly:device:v1|" + key))
	return hex.EncodeToString(m.Sum(nil))
}

// ShopperNotices is the notice an order's shopper was shown when the order was taken (checkout; consumer shield).
// Added 2026-12-25 by checkout for shield (public beta, track D1).
type ShopperNotices interface {
	// NoticeVersion is the notice version the checkout page showed when the shopper submitted the order (the order's
	// checkout consent record); "" when the order was not taken on a checkout page that showed it (a draft confirmed
	// before the notice, an order entered by staff, an import).
	NoticeVersion(ctx context.Context, tenantID, orderID uuid.UUID) (string, error)

	// Added 2026-12-25 by checkout for shield (public beta, track D6).

	// DeviceKey is the device pseudonym (DeviceHMAC) recorded with the order's checkout consent and when the consent
	// recorded it (the order's submission, from which every copy's DeviceKeyRetention runs); "" and the zero time when
	// the page sent none, showed a notice that does not name the device code, or the pseudonym is older than
	// DeviceKeyRetention. (recordedAt added 2026-12-26, D6 review.)
	DeviceKey(ctx context.Context, tenantID, orderID uuid.UUID) (key string, recordedAt time.Time, err error)
}
