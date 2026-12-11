package connect

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// Connecting a disconnected account again (2026-12-05 review, money lens). A workspace that disconnects a channel
// account and later connects the SAME account again gets its earlier connection back — same id, order links,
// listing links, payouts, clearing account and payment references — instead of a second connection. Before, the
// new connection did not know the orders the first one had imported: every open order of the last 30 days was
// imported a second time (a second sales order, a second stock reservation without expiry, a second invoice) and
// the channel's money was split between two clearing accounts.
//
// Only a predecessor in the same workspace (RLS) and the same mode (simulator / live) is revived; another workspace
// connecting the account gets a connection of its own. Credentials, consent, settings chosen at Start, capabilities
// and the API version are the new ones; the owner's earlier settings stay underneath. connected_at restarts (the
// 30-day history policy counts from the new connection); the sync cursors are kept, so the first pulls catch up
// on what changed while the account was disconnected and already-imported orders get their status synced.

// predecessorOf is the most recent disconnected connection of a platform account in the workspace.
func predecessorOf(ctx context.Context, tx pgx.Tx, platform, mode, account string) (Connection, bool, error) {
	q := `SELECT ` + connCols + ` FROM connect.connections WHERE platform=$1 AND mode=$2 AND status='disconnected' AND `
	if platform == commerce.PlatformShopify { // shop domains compare case-insensitively (sameAccount)
		q += `lower(external_account_id) = lower($3)`
	} else {
		q += `external_account_id = $3`
	}
	c, err := scanConn(tx.QueryRow(ctx, q+` ORDER BY coalesce(disconnected_at, connected_at) DESC, id DESC LIMIT 1`, platform, mode, account))
	if apperr.IsNotFound(err) {
		return Connection{}, false, nil
	}
	return c, err == nil, err
}

// disconnectedPredecessor looks the predecessor of fresh up (none when fresh has no account yet).
func (s *service) disconnectedPredecessor(ctx context.Context, tid uuid.UUID, fresh Connection) (*Connection, error) {
	if fresh.ExternalAccountID == "" {
		return nil, nil
	}
	var prev *Connection
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		p, ok, err := predecessorOf(ctx, tx, fresh.Platform, fresh.Mode, fresh.ExternalAccountID)
		if ok {
			prev = &p
		}
		return err
	})
	return prev, err
}

// reviveConnection brings prev back with the grant of a new consent (fresh: what createConnection built from it).
func (s *service) reviveConnection(ctx context.Context, tid uuid.UUID, prof commerce.Profile, st stateRow, g commerce.Grant, kind string,
	prev, fresh Connection) (Connection, error) {
	now := s.now()
	c := prev
	c.Status, c.Mode, c.CredentialKind = StatusActive, fresh.Mode, kind
	c.ExternalAccountName = orDefault(fresh.ExternalAccountName, prev.ExternalAccountName)
	c.ShopDomain = orDefault(fresh.ShopDomain, prev.ShopDomain)
	c.Currency = orDefault(fresh.Currency, prev.Currency)
	c.Capabilities, c.APIVersion = fresh.Capabilities, fresh.APIVersion
	c.DisplayName = orDefault(st.DisplayName, prev.DisplayName)
	c.ConnectedBy, c.ConnectedAt, c.DisconnectedAt, c.PauseReason = st.CreatedBy, now, nil, ""
	if len(st.Settings) > 2 { // the settings chosen at Start, over the owner's earlier ones
		var p SettingsPatch
		if err := json.Unmarshal(st.Settings, &p); err == nil {
			if ns, err := p.apply(c.Settings, prof); err == nil {
				c.Settings = ns
			}
		}
	}
	g.AccountID = prev.ExternalAccountID
	cr, err := s.sealGrant(tid, c.ID, g)
	if err != nil {
		return Connection{}, err
	}
	metaHash := s.metaUserHashOf(ctx, prof.Platform, g)
	settings, err := json.Marshal(c.Settings)
	if err != nil {
		return Connection{}, err
	}
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		cur, err := getConn(tctx, tx, c.ID, true)
		if err != nil {
			return err
		}
		if cur.Status != StatusDisconnected { // revived (or reconnected) concurrently
			return apperr.Conflict("account_already_connected", "this channel account is already connected to an Owletly workspace")
		}
		_, err = tx.Exec(tctx, `UPDATE connect.connections SET status='active', mode=$2, display_name=$3, external_account_name=$4,
			shop_domain=$5, currency=nullif($6,''), capabilities=$7, settings=$8, api_version=$9, credential_kind=$10, pause_reason='',
			last_error_code='', last_error='', last_error_at=NULL, consecutive_failures=0, rate_limited_until=NULL, connected_by=$11,
			connected_at=$12, disconnected_at=NULL, next_orders_poll_at=$12, next_payouts_poll_at=$12, next_reconcile_at=$12,
			webhooks_url='', webhooks_at=NULL, webhooks_error='', updated_at=$12, version=version+1 WHERE id=$1`,
			c.ID, c.Mode, c.DisplayName, c.ExternalAccountName, c.ShopDomain, c.Currency, c.Capabilities, settings, c.APIVersion,
			c.CredentialKind, c.ConnectedBy, now)
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "connections_account_uidx" {
			return apperr.Conflict("account_already_connected", "this channel account is already connected to an Owletly workspace")
		}
		if err != nil {
			return err
		}
		if err := setMetaUserHash(tctx, tx, c.ID, metaHash); err != nil {
			return err
		}
		// a disconnect erasure that has not run yet is cancelled: the channel shares these buyers again (2026-12-05;
		// before, an erasure queued by a disconnect seconds earlier still erased the contacts after the revive)
		if _, err := cancelDisconnectErasure(tctx, tx, s, c.ID, now); err != nil {
			return err
		}
		if err := upsertCred(tctx, tx, tid, cr, now); err != nil {
			return err
		}
		if err := useState(tctx, tx, st.ID, &c.ID, now); err != nil {
			return err
		}
		if c.ClearingAccountCode == "" {
			if code, err := s.ensureClearing(tctx, tid, c); err == nil && code != "" {
				c.ClearingAccountCode = code
				if _, err := tx.Exec(tctx, `UPDATE connect.connections SET clearing_account_code=$2 WHERE id=$1`, c.ID, code); err != nil {
					return err
				}
			}
		}
		// the listings were left inert by the disconnect: push the current stock to the channel again
		if _, err := markDirtyConnection(tctx, tx, c.ID, now); err != nil {
			return err
		}
		if err := s.schedulePush(tctx, tx, tid, c.ID, 0); err != nil {
			return err
		}
		if err := s.publish(tctx, tx, tid, contracts.EventConnectConnected, c.ID.String(), contracts.ConnectionEvent{ConnectionID: c.ID,
			Platform: c.Platform, Mode: c.Mode, Status: c.Status, DisplayName: c.DisplayName, Reason: "connected again", OccurredAt: now}); err != nil {
			return err
		}
		if err := s.audit(tctx, tx, "connect.connection.connected", "connect.connection", c.ID.String(),
			map[string]any{"status": StatusDisconnected, "disconnected_at": prev.DisconnectedAt},
			map[string]any{"platform": c.Platform, "mode": c.Mode, "account": c.ExternalAccountID, "token_hint": cr.TokenHint, "revived": true}); err != nil {
			return err
		}
		return s.enqueueInitialSync(tctx, tx, tid, c)
	})
	if err != nil {
		return Connection{}, err
	}
	return s.getConnection(ctx, tid, c.ID)
}
