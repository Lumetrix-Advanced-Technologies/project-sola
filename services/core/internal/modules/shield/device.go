package shield

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// DEVICE_REUSE (srs-2.1, public beta D6; ADR-0031, fraud-scoring §3.8).
//
// Owletly's own checkout page keeps one random code per browser and sends it with the order, only for a workspace with
// shield.device_reuse on (checkout reads the same flag, contracts.FlagShieldDeviceReuse: no other workspace's page
// collects a code); checkout stores only its pseudonym (contracts.DeviceHMAC) on the order's consent record, and only
// when the page showed a notice version that names the device code (contracts.ShopperNoticeCoversDevice), and forgets
// it at once when the order's contact is erased. Where the flag shield.device_reuse is on, an assessment
// of an Owletly-native order asks checkout for that pseudonym (contracts.ShopperNotices.DeviceKey) and counts the
// distinct OTHER phone numbers the same device placed orders with in device_reuse_window_hours:
//
//   - the merchant's own orders always (shield.assessments.device_hmac, written by this assessment for the next one);
//   - other merchants' only through shield.net_device_signals, which applies the network k-threshold (≥ min_merchants
//     distinct other merchants, floored at 2 in SQL) and returns a count, never a row.
//
// An order adds its own sighting to the network (shield.network_devices) only when its placement may reach the network
// at all: the provenance gate of P2v and the notice of D-1686 (networkEligible) and the workspace's participation. The
// pseudonym is forgotten everywhere 30 days after checkout's consent recorded it, when the order was taken
// (contracts.DeviceKeyRetention; shield.purge_network): every copy keeps the consent's time (assessments.device_recorded_at,
// network_devices.recorded_at), so a re-assessment on day 29 does not keep its copy until day 59.
// The score adds DEVICE_REUSE once the count reaches device_reuse_min_phones (Score), capped at device_reuse_points_cap.
// The assessment's inputs carry the counts only, never the pseudonym.

// deviceSignals are the DEVICE_REUSE inputs of one assessment (the "device" block of its inputs).
type deviceSignals struct {
	Enabled     bool `json:"enabled"`           // shield.device_reuse on (srs-2.1)
	Recorded    bool `json:"recorded"`          // the order's checkout consent carries a device pseudonym
	Phones      int  `json:"other_phones"`      // distinct other phone numbers in the window (own ∪ network)
	OwnPhones   int  `json:"own_phones"`        // of which seen on the merchant's own orders
	KOther      int  `json:"k_other_merchants"` // other merchants behind the network part (0 when suppressed)
	Suppressed  bool `json:"suppressed"`        // other merchants' sightings exist but are below the k-threshold
	WindowHours int  `json:"window_hours"`

	key   string    // the pseudonym (never serialised)
	since time.Time // when checkout's consent recorded it: the 30 days run from here (never serialised)
}

// deviceKeyOf is the device pseudonym checkout recorded for an order and when its consent recorded it: only for an
// Owletly-native order taken under a notice that names the device code ("" otherwise, or without checkout, or once
// the 30 days from the consent have run out).
func (s *service) deviceKeyOf(ctx context.Context, tenantID, orderID uuid.UUID, origin, notice string) (string, time.Time, error) {
	if orderID == uuid.Nil || origin != OriginOwletly || !contracts.ShopperNoticeCoversDevice(notice) {
		return "", time.Time{}, nil
	}
	sn, err := ports.Get[contracts.ShopperNotices](s.d.Ports)
	if err != nil {
		return "", time.Time{}, nil // no checkout: no page recorded a device
	}
	k, at, err := sn.DeviceKey(ctx, tenantID, orderID)
	if err != nil || len(k) != 64 || at.IsZero() || !at.After(s.now().Add(-contracts.DeviceKeyRetention)) {
		return "", time.Time{}, err
	}
	return k, at, nil
}

// deviceSignalsTx counts the device's other phone numbers inside the assessment's read transaction.
func (s *service) deviceSignalsTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, d deviceSignals, phoneHMAC string,
	orderID uuid.UUID, asOf time.Time, participation bool) (deviceSignals, error) {
	if !d.Enabled || d.key == "" {
		return d, nil
	}
	from := asOf.Add(-time.Duration(d.WindowHours) * time.Hour)
	own, err := s.st.ownDevicePhones(ctx, tx, d.key, phoneHMAC, orderID, from, asOf)
	if err != nil {
		return d, err
	}
	d.OwnPhones = len(own)
	d.Phones, d.KOther, d.Suppressed, err = s.st.netDeviceSignals(ctx, tx, d.key, phoneHMAC, contributorKey(s.d.Config.PIIPepper, tenantID),
		asOf, d.WindowHours, cfg.MinMerchants, orderKey(s.d.Config.PIIPepper, orderID), participation, own)
	return d, err
}

// ownDevicePhones lists the distinct other phone pseudonyms the merchant's own orders from the device carry in the
// window (the order being assessed left out; seeded demo assessments never carry a device). Each order counts with its
// latest assessment only: an order whose phone number was corrected (an amended re-assessment) is one number, the
// current one, not two; and an order whose latest assessment no longer carries the device (forgotten, erased) is not
// counted at all.
func (store) ownDevicePhones(ctx context.Context, tx pgx.Tx, device, phoneHMAC string, exclude uuid.UUID, from, to time.Time) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT l.phone_hmac FROM (
		  SELECT DISTINCT ON (a.order_id) a.phone_hmac, a.device_hmac, a.placed_at FROM shield.assessments a
		  WHERE a.order_id IN (SELECT d.order_id FROM shield.assessments d WHERE d.device_hmac = $1 AND d.order_id <> $3)
		  ORDER BY a.order_id, a.created_at DESC, a.id DESC) l
		WHERE l.device_hmac = $1 AND l.phone_hmac IS NOT NULL AND l.phone_hmac <> $2
		  AND l.placed_at > $4 AND l.placed_at <= $5 ORDER BY 1`, device, phoneHMAC, exclude, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (store) netDeviceSignals(ctx context.Context, tx pgx.Tx, device, phoneHMAC, requester string, asOf time.Time, windowHours, minMerchants int,
	excludeOrder string, participation bool, own []string) (phones, kOther int, suppressed bool, err error) {
	err = tx.QueryRow(ctx, `SELECT phones, k_other, suppressed FROM shield.net_device_signals($1, $2::smallint, $3, $4, $5, $6, $7, $8, $9, $10)`,
		device, pepperVersion, phoneHMAC, requester, asOf, windowHours, minMerchants, excludeOrder, participation, own).
		Scan(&phones, &kOther, &suppressed)
	return phones, kOther, suppressed, err
}

// netRecordDevice adds the order's device sighting to the network: seen at the placement, recorded (the 30 days' start)
// when checkout's consent recorded the pseudonym.
func (store) netRecordDevice(ctx context.Context, tx pgx.Tx, id uuid.UUID, orderKey, device, phoneHMAC, contributor string, at, recorded time.Time) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT shield.net_record_device($1, $2, $3, $4, $5::smallint, $6, $7, $8)`,
		id, orderKey, device, phoneHMAC, pepperVersion, contributor, at, recorded).Scan(&ok)
	return ok, err
}

// forgetDeviceKeys blanks the device pseudonyms of every workspace's assessments whose consent recorded them before
// cutoff (retention, security.md §6.3; the daily shield.purge_network). It measures from device_recorded_at, the order
// being taken, not from the assessment row: a re-assessment's copy goes on the same day as the first one.
func (s *service) forgetDeviceKeys(ctx context.Context, cutoff time.Time) (int64, error) {
	var n int64
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE shield.assessments SET device_hmac = NULL, device_recorded_at = NULL
			WHERE device_hmac IS NOT NULL AND (device_recorded_at < $1 OR created_at < $1)`, cutoff)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}
