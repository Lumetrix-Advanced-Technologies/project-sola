package contracts

import (
	"strings"
	"testing"
)

// Beta D6: only a device code of the page's shape is ever hashed, with its own purpose label, and only notice versions
// that name the device code carry one.
func TestDeviceKeyPseudonym(t *testing.T) {
	const pepper, key = "test-pepper-of-at-least-32-bytes!", "0123456789abcdef0123456789abcdef"
	h := DeviceHMAC(pepper, key)
	if len(h) != 64 || h == PhoneHMAC(pepper, key) || h != DeviceHMAC(pepper, key) || h == DeviceHMAC(pepper+"x", key) {
		t.Fatalf("DeviceHMAC = %q", h)
	}
	for _, bad := range []string{"", key[:31], key + "0", strings.ToUpper(key), " " + key[1:], "0123456789abcdef0123456789abcdeg"} {
		if ValidDeviceKey(bad) || DeviceHMAC(pepper, bad) != "" {
			t.Errorf("%q was accepted", bad)
		}
	}
	if !ShopperNoticeCoversDevice(ShopperNoticeVersion) || ShopperNoticeCoversDevice("2026-12-07") || ShopperNoticeCoversDevice("") {
		t.Fatal("the current notice names the device code, 2026-12-07 did not")
	}
	if !KnownShopperNotice("2026-12-07") || !KnownShopperNotice(ShopperNoticeVersion) {
		t.Fatal("both shown versions stay known")
	}
}
