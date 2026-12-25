package checkout

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// The device code (public beta D6; contracts.DeviceHMAC, kb/architecture/fraud-scoring.md §3.8). It is collected only
// where it is used: for a workspace with shield's flag shield.device_reuse on (contracts.FlagShieldDeviceReuse), the
// page payload says so (PublicRules.DeviceCheck) and the page makes, keeps and sends its random per-browser code with
// the order (SubmitRequest.DeviceKey); off, the page sends none and checkout records none even if one is sent.
// Checkout keeps only the pseudonym, on the order's consent record, and only when the page showed a notice version that
// names the device code. shield reads it for DEVICE_REUSE through contracts.ShopperNotices.DeviceKey. Every pseudonym
// is blanked contracts.DeviceKeyRetention (30 days) after its consent by the daily job checkout.forget_device_keys, and
// at once when the order's contact is erased (crm.contact.archived reason erasure, onContactErased).

// deviceKey (contracts.ShopperNotices, beta D6): the device pseudonym on the order's checkout consent and the consent's
// time (shield's copies keep it, so the 30 days run from the order being taken), "" when the page sent none or it is
// older than contracts.DeviceKeyRetention (the daily job blanks it; this read does not wait for it).
func (s *service) deviceKey(ctx context.Context, tenantID, orderID uuid.UUID) (string, time.Time, error) {
	var v string
	var at time.Time
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT device_hmac, created_at FROM checkout.consents
			WHERE order_id=$1 AND context=$2 AND device_hmac <> '' AND created_at >= $3 ORDER BY created_at, id LIMIT 1`,
			orderID, ConsentCheckout, s.now().Add(-contracts.DeviceKeyRetention)).Scan(&v, &at)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil || v == "" {
		return "", time.Time{}, err
	}
	return v, at, nil
}

// deviceCheck reports whether the workspace's pages collect the device code: shield scores it there
// (contracts.FlagShieldDeviceReuse; unknown, as without shield, is off).
func (s *service) deviceCheck(ctx context.Context, tenantID uuid.UUID) bool {
	return s.d.Flags != nil && s.d.Flags.Enabled(ctx, tenantID, contracts.FlagShieldDeviceReuse)
}

// shownDevice is the device pseudonym a submission may record: only for a workspace that collects it (deviceCheck),
// only under a notice that names the device code (contracts.ShopperNoticeCoversDevice) and only of a key the page
// generates (contracts.DeviceHMAC; "" otherwise).
func (s *service) shownDevice(ctx context.Context, tenantID uuid.UUID, notice, key string) string {
	if strings.TrimSpace(key) == "" || !contracts.ShopperNoticeCoversDevice(notice) || !s.deviceCheck(ctx, tenantID) {
		return ""
	}
	return contracts.DeviceHMAC(s.d.Config.PIIPepper, strings.TrimSpace(key))
}

// JobForgetDeviceKeys blanks the device pseudonyms older than contracts.DeviceKeyRetention (daily, all workspaces).
const JobForgetDeviceKeys = "checkout.forget_device_keys"

func (s *service) runForgetDeviceKeys(ctx context.Context, _ jobs.Job) error {
	_, err := s.forgetDeviceKeys(ctx)
	return err
}

// forgetDeviceKeys applies the device pseudonym's retention to every workspace's consents (security.md §6.3).
func (s *service) forgetDeviceKeys(ctx context.Context) (int64, error) {
	var n int64
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE checkout.consents SET device_hmac = '' WHERE device_hmac <> '' AND created_at < $1`,
			s.now().Add(-contracts.DeviceKeyRetention))
		n = tag.RowsAffected()
		return err
	})
	if err == nil && n > 0 {
		s.d.Log.Info("checkout: device pseudonyms forgotten", "consents", n)
	}
	return n, err
}

// maxErasedOrders bounds the orders asked of sales per erasure (the contact's most recent; the pseudonym lives 30 days).
const maxErasedOrders = 100

// onContactErased forgets the device pseudonyms of an erased contact's orders at once (crm.contact.archived with reason
// erasure, security.md §6.5): otherwise a later re-assessment of such an order would hand shield the pseudonym again
// until the 30 days ran out. The orders are the contact's in sales (contracts.Orders.ListOrdersByContact) and the
// links checkout issued for the contact (the order-status link of every submission carries it). Plain archiving keeps
// them. Idempotent.
func (s *service) onContactErased(ctx context.Context, e events.Event) error {
	var p struct {
		ContactID uuid.UUID `json:"contact_id"`
		Reason    string    `json:"reason"`
	}
	if err := e.Decode(&p); err != nil || p.ContactID == uuid.Nil {
		return events.Permanent(fmt.Errorf("checkout: bad %s payload: %v", e.Type, err))
	}
	if !strings.EqualFold(strings.TrimSpace(p.Reason), "erasure") || e.TenantID == uuid.Nil {
		return nil
	}
	orderIDs := []uuid.UUID{}
	if op, err := s.orders(); err == nil {
		list, err := op.ListOrdersByContact(ctx, e.TenantID, p.ContactID, maxErasedOrders)
		if err != nil {
			return err // retried: sales will be back
		}
		for _, o := range list {
			orderIDs = append(orderIDs, o.ID)
		}
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE checkout.consents c SET device_hmac = '' WHERE c.device_hmac <> '' AND (
			    c.order_id = ANY($2::uuid[])
			 OR c.link_id IN (SELECT l.id FROM checkout.links l WHERE l.contact_id = $1)
			 OR c.order_id IN (SELECT l.order_id FROM checkout.links l WHERE l.contact_id = $1 AND l.order_id IS NOT NULL))`,
			p.ContactID, orderIDs)
		if err == nil && tag.RowsAffected() > 0 {
			s.d.Log.Info("checkout: device pseudonyms of an erased contact forgotten", "consents", tag.RowsAffected())
		}
		return err
	})
}
