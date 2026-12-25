package shield

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
)

// Network access (D-049, fraud-scoring §3.7 "SHOULD" design).
//
// The network tables (shield.network_outcomes, network_orders, network_blacklist)
// and the webhook routing table are cross-tenant. Go code never reads them: it
// calls the SECURITY DEFINER functions of migrations/0002_core.sql, which
// return aggregates only (net_signals) or perform one narrow write. Tenant code
// calls them inside its tenant transaction (store.netSignals & co.).
//
// The two calls that have no tenant yet — resolving which tenant a provider
// webhook belongs to, and global retention — run in a READ-ONLY / plain
// transaction scoped to a sentinel tenant id that owns no rows: RLS keeps every
// tenant table invisible, no bypass is ever requested (no InPlatformTx), and
// only the function itself touches its table.

// routingScope is the sentinel tenant used for tenant-less network calls (it owns no data).
var routingScope = uuid.MustParse("5e1d0000-0000-5000-8000-00000000c0de")

// contributorKey pseudonymises a tenant for the network (merchants stay anonymous).
func contributorKey(pepper string, tenantID uuid.UUID) string {
	return hmacHex(pepper, "tenant:"+tenantID.String())
}

// orderKey pseudonymises an order for network idempotency and report evidence.
func orderKey(pepper string, orderID uuid.UUID) string {
	return hmacHex(pepper, "order:"+orderID.String())
}

func hmacHex(key, msg string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

// lookupRoute resolves the tenant of a provider reference (webhooks). uuid.Nil = unknown.
func lookupRoute(ctx context.Context, database *db.DB, kind, provider string, refs ...string) (uuid.UUID, string, error) {
	var tenant uuid.UUID
	var matched string
	err := database.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		for _, ref := range refs {
			if ref == "" {
				continue
			}
			var t *uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT shield.route_get($1, $2, $3)`, kind, provider, ref).Scan(&t); err != nil {
				return err
			}
			if t != nil {
				tenant, matched = *t, ref
				return nil
			}
		}
		return nil
	})
	return tenant, matched, err
}

type purgeResult struct {
	Outcomes int64 `json:"outcomes"`
	Orders   int64 `json:"orders"`
	Reports  int64 `json:"reports"`
	Routes   int64 `json:"routes"`
	Devices  int64 `json:"devices"` // device sightings (beta D6), kept 30 days
	// DeviceKeys: workspaces' assessments whose device pseudonym was forgotten (purgeNow only).
	DeviceKeys int64 `json:"device_keys,omitempty"`
}

// purgeNetwork applies retention across the network ledger: network_max_age_days (before) to outcomes, placements,
// reports and routes, the device pseudonym's 30 days (devicesBefore, contracts.DeviceKeyRetention) to device sightings.
func purgeNetwork(ctx context.Context, database *db.DB, before, devicesBefore, now time.Time) (purgeResult, error) {
	var r purgeResult
	err := database.InTenantTx(ctx, routingScope, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT outcomes, orders, reports, routes FROM shield.net_purge($1, $2)`, before, now).
			Scan(&r.Outcomes, &r.Orders, &r.Reports, &r.Routes); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT shield.net_purge_devices($1)`, devicesBefore).Scan(&r.Devices)
	})
	return r, err
}

// erasePhone deletes every network row of one phone (verified data-subject request).
func erasePhone(ctx context.Context, tx pgx.Tx, phoneHMAC string) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT shield.net_erase_phone($1)`, phoneHMAC).Scan(&n)
	return n, err
}

type networkStats struct {
	Outcomes     int64 `json:"outcomes"`
	Orders       int64 `json:"orders"`
	Reports      int64 `json:"active_reports"`
	Contributors int64 `json:"contributors"`
	Devices      int64 `json:"devices"` // device sightings (beta D6)
}

func netStats(ctx context.Context, database *db.DB) (networkStats, error) {
	var s networkStats
	err := database.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT outcomes, orders, reports, contributors FROM shield.net_stats()`).
			Scan(&s.Outcomes, &s.Orders, &s.Reports, &s.Contributors); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT shield.net_device_stats()`).Scan(&s.Devices)
	})
	return s, err
}

var errNoRoute = errors.New("shield: unknown provider reference")
