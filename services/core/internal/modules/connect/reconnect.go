package connect

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// In-place reconnect (run 4, 2026-12-05; BUG-0694). A connection the platform stopped accepting (status error,
// last_error_code reconnect_required / app_uninstalled, or any connection whose token the owner wants to renew) is
// renewed WITHOUT disconnecting it: the connection id, its listing links, settings, sync cursors, order links,
// payouts and the crm contacts its orders made all stay. Before, the console had to start a new connection and
// disconnect the old one, which erased the channel-only contacts and lost every link (D-849).
//
//	POST /v1/connect/connections/{id}/reconnect {return_path?}   OAuth platforms: 201 StartResult {authorize_url,
//	     connection_id, reconnect: true}; the consent round trip comes back to the usual callback, which renews the
//	     credentials when the owner signed in to the SAME platform account and refuses any other account
//	     (?connect=error&code=account_mismatch&connection=<id>; nothing is stored). Success: ?connect=reconnected.
//	POST /v1/connect/connections/{id}/reconnect {api_key}        pasted-key platforms (Whop): the new key is checked
//	     against the platform and must belong to the same account; 200 the connection.
//
// A disconnected connection cannot be reconnected (409 connection_disconnected): connect the account again through the
// usual Start — signing in to the same account brings this connection back with its links and money (revive.go).

// ReconnectInput renews a connection's credentials.
type ReconnectInput struct {
	ReturnPath string `json:"return_path,omitempty"`
	APIKey     string `json:"api_key,omitempty"` // credential_kind api_key only (never stored unsealed, never returned)
	// ShopDomain: the other shop of an account move an operator allowed (P2n, NEW-35; Shopify, WooCommerce).
	ShopDomain string `json:"shop_domain,omitempty"`
}

// Reconnect starts the renewal of a connection's credentials (OAuth platforms: a consent round trip).
func (s *service) Reconnect(ctx context.Context, tid, id uuid.UUID, in ReconnectInput, actor string) (StartResult, error) {
	c, err := s.reconnectable(ctx, tid, id)
	if err != nil {
		return StartResult{}, err
	}
	if c.CredentialKind == "api_key" {
		return StartResult{}, apperr.Invalid("api key required", apperr.Field("api_key", "required",
			"this connection uses a pasted account API key: paste a new key of the same account"))
	}
	if strings.TrimSpace(in.ShopDomain) != "" && !c.moveAllowed(s.now()) {
		return StartResult{}, apperr.Conflict("account_move_not_allowed", "a connection keeps its shop; ask Owletly's team to allow moving it to another account")
	}
	return s.start(ctx, tid, StartInput{Platform: c.Platform, ReturnPath: in.ReturnPath, ShopDomain: in.ShopDomain}, actor, &c)
}

// reconnectable loads a connection that may be reconnected.
func (s *service) reconnectable(ctx context.Context, tid, id uuid.UUID) (Connection, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return Connection{}, err
	}
	c, err := s.getConnection(ctx, tid, id)
	if err != nil {
		return Connection{}, err
	}
	if c.Status == StatusDisconnected {
		return Connection{}, apperr.Conflict("connection_disconnected", "this connection was disconnected; connect the account again (it comes back as this connection)")
	}
	return c, nil
}

// sameAccount compares platform account ids (Shopify shop domains are case-insensitive; every other platform's id
// is compared exactly, D-809).
func sameAccount(platform, a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if platform == commerce.PlatformShopify {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// errAccountMismatch refuses credentials of another platform account than the connection's.
func errAccountMismatch(prof commerce.Profile, got string) error {
	return apperr.Conflict("account_mismatch", "you signed in to another "+prof.Name+" account ("+cleanText(got, 60)+
		"); reconnect the account this connection belongs to, or connect the other account as a new connection")
}

// accountOf is the platform account a grant belongs to (the grant's own id, else the platform's account call).
func (s *service) accountOf(ctx context.Context, c Connection, g commerce.Grant) (string, error) {
	if strings.TrimSpace(g.AccountID) != "" {
		return g.AccountID, nil
	}
	p, err := s.d.Integr.Commerce(c.Platform, s.commerceConfig(ctx, c, g))
	if err != nil {
		return "", err
	}
	info, err := p.Account(ctx)
	if err != nil {
		return "", err
	}
	return info.ExternalID, nil
}

// reconnectConnection is the callback side: it replaces the sealed credentials of st.ReconnectID when g belongs to
// the same account, clears the error state (reconnect_required, app_uninstalled, too_many_failures) and keeps
// everything else.
func (s *service) reconnectConnection(ctx context.Context, tid uuid.UUID, prof commerce.Profile, st stateRow, g commerce.Grant) (Connection, error) {
	c, err := s.reconnectable(ctx, tid, *st.ReconnectID)
	if err != nil {
		return Connection{}, err
	}
	if c.Platform != prof.Platform {
		return Connection{}, apperr.Conflict("platform_mismatch", "the consent was for another platform")
	}
	acct, err := s.accountOf(ctx, c, g)
	if err != nil {
		return Connection{}, err
	}
	if !sameAccount(c.Platform, acct, c.ExternalAccountID) {
		if !c.moveAllowed(s.now()) {
			return Connection{}, errAccountMismatch(prof, acct)
		}
		g.AccountID = acct // an account move an operator allowed (P2n, NEW-35)
		return s.renewCredentialsMove(ctx, tid, c, g, &st, acct)
	}
	g.AccountID = c.ExternalAccountID
	return s.renewCredentials(ctx, tid, c, g, &st)
}

// ReconnectAPIKey renews a pasted-key connection with a new key of the same account.
func (s *service) ReconnectAPIKey(ctx context.Context, tid, id uuid.UUID, key string) (Connection, error) {
	c, err := s.reconnectable(ctx, tid, id)
	if err != nil {
		return Connection{}, err
	}
	prof, err := profileOf(c.Platform)
	if err != nil {
		return Connection{}, err
	}
	if c.CredentialKind != "api_key" {
		return Connection{}, apperr.Unprocessable("api_key_not_supported", prof.Name+" reconnects through its consent page; omit api_key")
	}
	key = strings.TrimSpace(key)
	if len(key) < 16 || len(key) > 500 || strings.ContainsAny(key, " \t\r\n") {
		return Connection{}, apperr.Invalid("invalid API key", apperr.Field("api_key", "invalid", "paste the account API key exactly as the platform shows it"))
	}
	g := commerce.Grant{AccessToken: key, AccountID: c.ExternalAccountID, Extra: map[string]string{"credential": "api_key"}}
	p, err := s.d.Integr.Commerce(c.Platform, s.commerceConfig(ctx, c, g))
	if err != nil {
		return Connection{}, apperr.Unprocessable("api_key_invalid", "the key was not accepted: "+apperr.From(err).Message)
	}
	info, err := p.Account(ctx)
	if err != nil {
		if apperr.HasCode(err, commerce.ErrUnauthorized.Code) {
			return Connection{}, apperr.Unprocessable("api_key_invalid", "the platform refused the key")
		}
		return Connection{}, err
	}
	moveTo := ""
	if !sameAccount(c.Platform, info.ExternalID, c.ExternalAccountID) {
		if !c.moveAllowed(s.now()) {
			return Connection{}, errAccountMismatch(prof, info.ExternalID)
		}
		moveTo, g.AccountID = info.ExternalID, info.ExternalID // an account move an operator allowed (P2n, NEW-35)
	}
	nc, err := s.renewCredentialsMove(ctx, tid, c, g, nil, moveTo)
	if err != nil {
		return Connection{}, err
	}
	s.afterConnect(ctx, tid, nc)
	return s.Detail(ctx, tid, nc.ID)
}

// renewCredentials seals g as c's credentials and brings the connection back; st (OAuth) is marked used.
func (s *service) renewCredentials(ctx context.Context, tid uuid.UUID, c Connection, g commerce.Grant, st *stateRow) (Connection, error) {
	return s.renewCredentialsMove(ctx, tid, c, g, st, "")
}

// renewCredentialsMove is renewCredentials that may also move the connection to another platform account (moveTo,
// P2n NEW-35: only inside a move window an operator opened; the old account is kept in moved_from_account, the
// window is closed, the move is audited). The connection keeps its id, links, orders, payouts and books.
func (s *service) renewCredentialsMove(ctx context.Context, tid uuid.UUID, c Connection, g commerce.Grant, st *stateRow, moveTo string) (Connection, error) {
	cr, err := s.sealGrant(tid, c.ID, g)
	if err != nil {
		return Connection{}, err
	}
	metaHash := s.metaUserHashOf(ctx, c.Platform, g) // meta_catalog: the Facebook user who granted it (privacy.go)
	now := s.now()
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		cur, err := getConn(tctx, tx, c.ID, true)
		if err != nil {
			return err
		}
		if cur.Status == StatusDisconnected { // disconnected while the owner was on the consent page
			return apperr.Conflict("connection_disconnected", "this connection was disconnected; connect the account again (it comes back as this connection)")
		}
		if moveTo != "" {
			if !cur.moveAllowed(now) {
				return errAccountMismatch(commerce.Profile{Name: c.Platform}, moveTo)
			}
			if err := s.moveAccount(tctx, tx, cur, moveTo, orDefault(g.ShopDomain, ""), cleanText(g.AccountName, 200), now); err != nil {
				return err
			}
		}
		if err := upsertCred(tctx, tx, tid, cr, now); err != nil {
			return err
		}
		if st != nil {
			if err := useState(tctx, tx, st.ID, &c.ID, now); err != nil {
				return err
			}
		}
		next := cur.Status
		if next == StatusError {
			next = StatusActive // an owner's pause stays a pause
		}
		if _, err := tx.Exec(tctx, `UPDATE connect.connections SET status=$2, last_error_code='', last_error='', consecutive_failures=0,
			rate_limited_until=NULL, reconnected_at=$3, updated_at=$3, version=version+1,
			meta_user_hash = CASE WHEN $4 <> '' THEN $4 ELSE meta_user_hash END WHERE id=$1`, c.ID, next, now, metaHash); err != nil {
			return err
		}
		if cur.Status == StatusError {
			if err := s.publish(tctx, tx, tid, contracts.EventConnectResumed, c.ID.String(), contracts.ConnectionEvent{ConnectionID: c.ID,
				Platform: c.Platform, Mode: c.Mode, Status: next, DisplayName: c.DisplayName, Reason: "reconnected", OccurredAt: now}); err != nil {
				return err
			}
		}
		if err := s.audit(tctx, tx, "connect.connection.reconnected", "connect.connection", c.ID.String(),
			map[string]any{"status": cur.Status, "last_error_code": cur.LastErrorCode},
			map[string]any{"status": next, "platform": c.Platform, "account": c.ExternalAccountID, "token_hint": cr.TokenHint}); err != nil {
			return err
		}
		c = cur
		c.Status = next
		// shipments and supplier orders that waited for the new credentials go out now (rearmDue queues the catch-up)
		if err := s.rearmDue(tctx, tx, tid, c.ID, s.now()); err != nil {
			return err
		}
		return s.enqueueInitialSync(tctx, tx, tid, c)
	})
	if err != nil {
		return Connection{}, err
	}
	return s.getConnection(ctx, tid, c.ID)
}

func (m *Module) reconnect(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in ReconnectInput
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	if strings.TrimSpace(in.APIKey) != "" {
		c, err := m.svc.ReconnectAPIKey(r.Context(), tid, id, in.APIKey)
		if err != nil {
			return err
		}
		return httpx.OK(w, c)
	}
	res, err := m.svc.Reconnect(r.Context(), tid, id, in, audit.ActorFrom(r.Context()).String())
	if err != nil {
		return err
	}
	setBindCookie(w, r, res)
	return httpx.Created(w, res)
}
