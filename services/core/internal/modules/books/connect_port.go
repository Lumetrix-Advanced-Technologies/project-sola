package books

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Ledger additions for owletly connect (ADR-0025 §2, D-742; 2026-12-04, additive): per-connection clearing
// accounts and channel-collected payments.

// PlatformClearingCode is the parent of every connection's clearing account ("Marketplace & platform clearing"):
// money a store / marketplace collected for the merchant and has not paid out yet. connect creates it (and the
// children "1158.<n>") through Ledger.EnsureAccount; the chart template does not carry it.
const PlatformClearingCode = "1158"

// EnsureAccount implements contracts.Ledger: the account with spec.Code, created from spec when missing.
func (p *portImpl) EnsureAccount(ctx context.Context, tid uuid.UUID, spec contracts.AccountSpec) (contracts.Account, error) {
	s := p.s
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return contracts.Account{}, err
	}
	code := strings.TrimSpace(spec.Code)
	if !accountCodeRe.MatchString(code) {
		return contracts.Account{}, apperr.Invalid("invalid account", apperr.Field("code", "invalid", "1–20 letters, digits, '.', '_' or '-'"))
	}
	var out contracts.Account
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		if a, err := accountByCode(ctx, tx, c.ID, code); err == nil {
			out = toContractAccount(a, c.BaseCurrency)
			return nil
		} else if !apperr.HasCode(err, ErrAccountMissing.Code) {
			return err
		}
		in := AccountInput{Code: code, Name: spec.Name, Type: spec.Type, Subtype: spec.Subtype, Reconcilable: spec.Reconcilable,
			Description: "Created by Owletly connect"}
		if pc := strings.TrimSpace(spec.ParentCode); pc != "" {
			parent, err := portAccount(ctx, tx, c.ID, pc)
			if err != nil {
				return err
			}
			in.ParentID = &parent.ID
		}
		a, err := s.CreateAccount(ctx, tid, in) // joins this transaction (s.tx nests on ctx)
		if err != nil {
			return err
		}
		out = toContractAccount(a, c.BaseCurrency)
		return nil
	})
	return out, err
}

// checkMoneyAccount refuses a payment money-account override that is not an active asset account.
func (p *portImpl) checkMoneyAccount(ctx context.Context, tid uuid.UUID, code string) error {
	return p.s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error { // company() may provision the chart
		c, err := p.s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		a, err := portAccount(ctx, tx, c.ID, code)
		if err != nil {
			return err
		}
		if a.Type != TypeAsset || a.ArchivedAt != nil {
			return apperr.Invalid("invalid payment", apperr.Field("account_code", "not_asset", "the money account must be an active asset account"))
		}
		return nil
	})
}
