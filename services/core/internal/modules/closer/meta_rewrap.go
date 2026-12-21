package closer

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// metaSealed implements contracts.MetaSealedSecrets: after a vault key rotation it re-wraps every sealed Meta login
// token, asset token and WhatsApp PIN with the current key (tenant and purpose bindings kept), across workspaces.
// Called by connect.rewrap_secrets; the Meta token check (closer.meta_refresh_tokens) also re-seals the tokens it
// re-derives, but the PIN and the tokens of assets awaiting re-authorisation are only reached here.
type metaSealed struct{ s *service }

var _ contracts.MetaSealedSecrets = metaSealed{}

func (m metaSealed) RewrapSealed(ctx context.Context) (contracts.SealedRewrap, error) {
	out := contracts.SealedRewrap{Module: ModuleID}
	v := m.s.d.Vault
	if v == nil {
		return out, nil
	}
	rewrap := func(sealed string) (string, bool, error) {
		if sealed == "" || !v.NeedsRewrap(sealed) {
			return sealed, false, nil
		}
		nv, err := v.Rewrap(sealed)
		if err != nil {
			return "", false, apperr.Unprocessable("rewrap_failed", "a sealed Meta token cannot be opened with the configured vault keys")
		}
		return nv, true, nil
	}
	err := m.s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		type row struct {
			id         uuid.UUID
			token, pin string
		}
		read := func(q string, pin bool) ([]row, error) {
			rs, err := tx.Query(ctx, q)
			if err != nil {
				return nil, err
			}
			defer rs.Close()
			var out []row
			for rs.Next() {
				var r row
				dst := []any{&r.id, &r.token}
				if pin {
					dst = append(dst, &r.pin)
				}
				if err := rs.Scan(dst...); err != nil {
					return nil, err
				}
				out = append(out, r)
			}
			return out, rs.Err()
		}
		logins, err := read(`SELECT id, sealed_token FROM closer.meta_logins WHERE sealed_token <> '' ORDER BY id FOR UPDATE`, false)
		if err != nil {
			return err
		}
		for _, r := range logins {
			tok, changed, err := rewrap(r.token)
			if err != nil {
				return err
			}
			if changed {
				if _, err := tx.Exec(ctx, `UPDATE closer.meta_logins SET sealed_token=$2, key_id=$3 WHERE id=$1`, r.id, tok, v.KeyID()); err != nil {
					return err
				}
				out.Rewrapped++
			}
		}
		assets, err := read(`SELECT id, sealed_token, sealed_pin FROM closer.meta_assets WHERE sealed_token <> '' OR sealed_pin <> '' ORDER BY id FOR UPDATE`, true)
		if err != nil {
			return err
		}
		for _, r := range assets {
			tok, tc, err := rewrap(r.token)
			if err != nil {
				return err
			}
			pin, pc, err := rewrap(r.pin)
			if err != nil {
				return err
			}
			if !tc && !pc {
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE closer.meta_assets SET sealed_token=$2, sealed_pin=$3,
				key_id=CASE WHEN $4 THEN $5 ELSE key_id END WHERE id=$1`, r.id, tok, pin, tc, v.KeyID()); err != nil {
				return err
			}
			if tc {
				out.Rewrapped++
			}
			if pc {
				out.Rewrapped++
			}
		}
		return nil
	})
	if err != nil {
		return contracts.SealedRewrap{Module: ModuleID}, err
	}
	if out.Rewrapped > 0 {
		m.s.d.Log.Info("closer: Meta secrets re-wrapped with the current vault key", "values", out.Rewrapped, "key_id", v.KeyID())
	}
	return out, nil
}
