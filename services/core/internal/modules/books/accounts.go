package books

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// --- accounts ---------------------------------------------------------------------------------------------------

// AccountInput creates an account.
type AccountInput struct {
	Code         string      `json:"code" ts:"!"`
	Name         string      `json:"name" ts:"!"`
	NameBn       string      `json:"name_bn"`
	Type         AccountType `json:"type" ts:"!"`
	Subtype      string      `json:"subtype"`
	ParentID     *uuid.UUID  `json:"parent_id" ts:"null"`
	Reconcilable bool        `json:"reconcilable"`
	Currency     *string     `json:"currency" ts:"null"`
	Description  string      `json:"description"`
}

// AccountPatch edits an account (code and type are fixed once created).
type AccountPatch struct {
	Name         *string    `json:"name"`
	NameBn       *string    `json:"name_bn"`
	Subtype      *string    `json:"subtype"`
	ParentID     *uuid.UUID `json:"parent_id" ts:"null"`
	Reconcilable *bool      `json:"reconcilable"`
	Description  *string    `json:"description"`
}

func validateAccount(a AccountInput) error {
	var fes []apperr.FieldError
	if !accountCodeRe.MatchString(a.Code) {
		fes = append(fes, apperr.Field("code", "invalid", "1–20 letters, digits, '.', '_' or '-'"))
	}
	if n := len(strings.TrimSpace(a.Name)); n == 0 || n > 200 {
		fes = append(fes, apperr.Field("name", "invalid", "name is required (max 200 chars)"))
	}
	if !ValidAccountType(a.Type) {
		fes = append(fes, apperr.Field("type", "invalid", "asset, liability, equity, income or expense"))
	}
	if a.Subtype != "" && !subtypeRe.MatchString(a.Subtype) {
		fes = append(fes, apperr.Field("subtype", "invalid", "snake_case, max 40 chars"))
	}
	if a.Currency != nil && *a.Currency != "" && !currencyRe.MatchString(*a.Currency) {
		fes = append(fes, apperr.Field("currency", "invalid", "ISO 4217 code"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid account", fes...)
	}
	return nil
}

// CreateAccount adds an account to the chart.
func (s *service) CreateAccount(ctx context.Context, tid uuid.UUID, in AccountInput) (Account, error) {
	in.Code = strings.TrimSpace(in.Code)
	in.Name = strings.TrimSpace(in.Name)
	if in.Currency != nil {
		up := strings.ToUpper(strings.TrimSpace(*in.Currency))
		in.Currency = &up
		if up == "" {
			in.Currency = nil
		}
	}
	if err := validateAccount(in); err != nil {
		return Account{}, err
	}
	var out Account
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		if in.ParentID != nil {
			p, err := accountByID(ctx, tx, *in.ParentID)
			if err != nil {
				return err
			}
			if p.Type != in.Type || p.CompanyID != c.ID {
				return apperr.Invalid("invalid parent", apperr.Field("parent_id", "type_mismatch", "parent must be an account of the same company and type"))
			}
		}
		a := Account{ID: ids.New(), CompanyID: c.ID, Code: in.Code, Name: in.Name, NameBn: strings.TrimSpace(in.NameBn), Type: in.Type,
			Subtype: orDefault(in.Subtype, "other"), ParentID: in.ParentID, Reconcilable: in.Reconcilable, Currency: in.Currency,
			Description: strings.TrimSpace(in.Description)}
		if err := insertAccount(ctx, tx, tid, a, s.now()); err != nil {
			return err
		}
		out, err = accountByID(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		return s.audit(ctx, tx, "books.account.created", "books.account", a.ID.String(), nil, out)
	})
	return out, err
}

// UpdateAccount edits an account.
func (s *service) UpdateAccount(ctx context.Context, tid, id uuid.UUID, p AccountPatch) (Account, error) {
	var out Account
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		a, err := accountByID(ctx, tx, id)
		if err != nil {
			return err
		}
		before := a
		if p.Name != nil {
			a.Name = strings.TrimSpace(*p.Name)
		}
		if p.NameBn != nil {
			a.NameBn = strings.TrimSpace(*p.NameBn)
		}
		if p.Subtype != nil {
			a.Subtype = strings.TrimSpace(*p.Subtype)
		}
		if p.Reconcilable != nil {
			a.Reconcilable = *p.Reconcilable
		}
		if p.Description != nil {
			a.Description = strings.TrimSpace(*p.Description)
		}
		if p.ParentID != nil {
			if *p.ParentID == a.ID {
				return apperr.Invalid("invalid parent", apperr.Field("parent_id", "self", "an account cannot be its own parent"))
			}
			par, err := accountByID(ctx, tx, *p.ParentID)
			if err != nil {
				return err
			}
			if par.Type != a.Type || par.CompanyID != a.CompanyID {
				return apperr.Invalid("invalid parent", apperr.Field("parent_id", "type_mismatch", "parent must be an account of the same company and type"))
			}
			// the new parent must not descend from the account (6901 → 6903 → 6902 → 6901 would loop the chart)
			var cycle bool
			if err := tx.QueryRow(ctx, `WITH RECURSIVE up(id, parent_id, depth) AS (
					SELECT id, parent_id, 0 FROM books.accounts WHERE id = $1
					UNION ALL
					SELECT x.id, x.parent_id, up.depth + 1 FROM books.accounts x JOIN up ON x.id = up.parent_id WHERE up.depth < 100)
				SELECT EXISTS (SELECT 1 FROM up WHERE id = $2)`, par.ID, a.ID).Scan(&cycle); err != nil {
				return err
			}
			if cycle {
				return apperr.Invalid("invalid parent", apperr.Field("parent_id", "cycle",
					fmt.Sprintf("account %s is an ancestor of %s; the chart would loop", a.Code, par.Code)))
			}
			a.ParentID = p.ParentID
		}
		if err := validateAccount(AccountInput{Code: a.Code, Name: a.Name, Type: a.Type, Subtype: a.Subtype}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE books.accounts SET name=$2, name_bn=$3, subtype=$4, parent_id=$5, reconcilable=$6,
			description=$7, updated_at=$8 WHERE id=$1`, a.ID, a.Name, a.NameBn, a.Subtype, a.ParentID, a.Reconcilable, a.Description, s.now()); err != nil {
			return err
		}
		out, err = accountByID(ctx, tx, id)
		if err != nil {
			return err
		}
		return s.audit(ctx, tx, "books.account.updated", "books.account", id.String(), before, out)
	})
	return out, err
}

// ArchiveAccount archives (archive=true) or restores an account. System accounts and accounts with a balance
// cannot be archived.
func (s *service) ArchiveAccount(ctx context.Context, tid, id uuid.UUID, archive bool) (Account, error) {
	var out Account
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		a, err := accountByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if archive {
			if a.IsSystem {
				return apperr.Conflict("system_account", fmt.Sprintf("account %s is used by automation and cannot be archived", a.Code))
			}
			var bal int64
			if err := tx.QueryRow(ctx, `SELECT coalesce(sum(debit_minor - credit_minor), 0) FROM books.account_balances WHERE account_id=$1`, id).Scan(&bal); err != nil {
				return err
			}
			if bal != 0 {
				return apperr.Conflict("account_has_balance", fmt.Sprintf("account %s has a balance of %d; move it first", a.Code, bal))
			}
			_, err = tx.Exec(ctx, `UPDATE books.accounts SET archived_at=$2, updated_at=$2 WHERE id=$1`, id, s.now())
		} else {
			_, err = tx.Exec(ctx, `UPDATE books.accounts SET archived_at=NULL, updated_at=$2 WHERE id=$1`, id, s.now())
		}
		if err != nil {
			return err
		}
		out, err = accountByID(ctx, tx, id)
		if err != nil {
			return err
		}
		action := "books.account.archived"
		if !archive {
			action = "books.account.restored"
		}
		return s.audit(ctx, tx, action, "books.account", id.String(), nil, map[string]any{"code": a.Code})
	})
	return out, err
}
