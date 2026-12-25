package checkout

import (
	"context"

	"github.com/patihash/owletly/core/internal/platform/module"
)

// RotateLinkSecretForTest sets OWLETLY_LINK_SECRET and OWLETLY_LINK_SECRET_PREVIOUS in checkout's own configuration
// and rebuilds the link signer, as the restart after a rotation does (BUG-1001).
func RotateLinkSecretForTest(m module.Module, current string, previous ...string) {
	mod := m.(*Module)
	mod.svc.d.Config.LinkSecret, mod.svc.d.Config.LinkSecretPrevious = current, previous
	mod.svc.sign = newSigner(current, previous...)
}

// LinkSecretForTest is checkout's current OWLETLY_LINK_SECRET.
func LinkSecretForTest(m module.Module) string { return m.(*Module).svc.d.Config.LinkSecret }

// ForgetDeviceKeysForTest runs the daily job checkout.forget_device_keys now (beta D6).
func ForgetDeviceKeysForTest(m module.Module) (int64, error) {
	return m.(*Module).svc.forgetDeviceKeys(context.Background())
}
