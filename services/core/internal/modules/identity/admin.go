package identity

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Platform operators (founders' A-13, 2026-12-07: at most 3 named admins, two-step login).
//
// The demo seed refuses production, so the first operator of a production system is created with
// `owletly admin create --email … --name …` (the identity.create_platform_admin action): the account gets a random
// one-time password, shown once — or sent through contracts.Invitations once a notifications module provides it —
// and must set up two-step login before it reaches the ops console (OWLETLY_OPERATOR_MFA=required).

// AdminInput is the identity.create_platform_admin action input.
type AdminInput struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	// AllowOverLimit creates an operator beyond OWLETLY_OPS_MAX_ADMINS (default 3).
	AllowOverLimit bool `json:"allow_over_limit"`
	// ResetPassword gives an existing account a new one-time password while promoting it.
	ResetPassword bool `json:"reset_password"`
}

// AdminResult is what the action did. TemporaryPassword is set once when a password was generated and no
// invitation was sent.
type AdminResult struct {
	UserID            uuid.UUID `json:"user_id"`
	Email             string    `json:"email"`
	Name              string    `json:"name"`
	Created           bool      `json:"created"`
	Promoted          bool      `json:"promoted"`
	TemporaryPassword string    `json:"temporary_password,omitempty"`
	InvitationSent    bool      `json:"invitation_sent"`
	Operators         int       `json:"operators"`
	TwoStepRequired   bool      `json:"two_step_required"`
}

// AdminView is one platform operator (identity.list_platform_admins, `owletly admin list`).
type AdminView struct {
	UserID         uuid.UUID  `json:"user_id"`
	Email          string     `json:"email"`
	Name           string     `json:"name"`
	TwoStepEnabled bool       `json:"two_step_enabled"`
	Disabled       bool       `json:"disabled"`
	CreatedAt      time.Time  `json:"created_at"`
	LastLoginAt    *time.Time `json:"last_login_at"`
}

// CreatePlatformAdmin creates (or promotes) a platform operator.
func (s *service) CreatePlatformAdmin(ctx context.Context, in AdminInput) (AdminResult, error) {
	in.Email, in.Name = normEmail(in.Email), strings.TrimSpace(in.Name)
	var fes []apperr.FieldError
	if !validEmail(in.Email) {
		fes = append(fes, apperr.Field("email", "invalid_email", "a valid email address is required"))
	}
	if in.Name == "" || len(in.Name) > 200 {
		fes = append(fes, apperr.Field("name", "required", "the operator's name (max 200 characters)"))
	}
	if len(fes) > 0 {
		return AdminResult{}, apperr.Invalid("invalid operator", fes...)
	}
	limit := s.d.Config.OpsMaxAdmins
	if limit <= 0 {
		limit = 3
	}
	now := s.d.Clock.Now()
	res := AdminResult{Email: in.Email, Name: in.Name, TwoStepRequired: s.d.Config.OperatorMFARequiredNow()}
	temp := ""
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM identity.users WHERE is_platform_admin AND disabled_at IS NULL`).Scan(&count); err != nil {
			return err
		}
		u, err := s.st.userByEmail(ctx, tx, in.Email)
		exists := err == nil
		if err != nil && !apperr.IsNotFound(err) {
			return err
		}
		alreadyAdmin := exists && u.IsPlatformAdmin
		if !alreadyAdmin && count >= limit && !in.AllowOverLimit {
			return apperr.Conflict("operator_limit_reached",
				"there are already "+itoa(count)+" platform operators (OWLETLY_OPS_MAX_ADMINS="+itoa(limit)+"); disable one first or pass allow_over_limit")
		}
		if !exists || in.ResetPassword {
			temp = randomPassword(20)
		}
		hash := ""
		if temp != "" {
			if hash, err = auth.HashPassword(temp); err != nil {
				return err
			}
		}
		if !exists {
			u = userRow{ID: ids.New(), Email: in.Email, Name: in.Name, PasswordHash: hash, IsPlatformAdmin: true, CreatedAt: now,
				PasswordChangeRequired: true, EmailVerifiedAt: &now} // named by another operator: the address is vouched for
			if err := s.st.insertUser(ctx, tx, u); err != nil {
				return err
			}
			res.Created = true
		} else {
			if _, err := tx.Exec(ctx, `UPDATE identity.users SET is_platform_admin=true, disabled_at=NULL, updated_at=$2 WHERE id=$1`, u.ID, now); err != nil {
				return err
			}
			res.Promoted = !alreadyAdmin
			if hash != "" {
				if err := s.st.setPassword(ctx, tx, u.ID, hash, now, true); err != nil {
					return err
				}
			}
		}
		res.UserID = u.ID
		if !alreadyAdmin {
			count++
		}
		res.Operators = count
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.platform_admin.created", Resource: "identity.user",
			ResourceID: u.ID.String(), After: map[string]any{"email": in.Email, "name": in.Name, "created": res.Created,
				"promoted": res.Promoted, "password_reset": temp != "" && exists, "operators": count}})
	})
	if err != nil {
		return AdminResult{}, err
	}
	s.forgetUserAll(ctx, res.UserID)
	if temp != "" {
		if s.deliverInvitation(ctx, uuid.Nil, contracts.Invitation{Kind: contracts.InvitationPlatformAdmin, Email: in.Email, Name: in.Name,
			TemporaryPassword: temp}) {
			res.InvitationSent = true
		} else {
			res.TemporaryPassword = temp
		}
	}
	return res, nil
}

// ListPlatformAdmins returns every platform operator (enabled first, oldest first).
func (s *service) ListPlatformAdmins(ctx context.Context) ([]AdminView, error) {
	out := []AdminView{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, email::text, name, totp_enabled_at IS NOT NULL, disabled_at IS NOT NULL, created_at, last_login_at
			FROM identity.users WHERE is_platform_admin ORDER BY disabled_at IS NOT NULL, created_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a AdminView
			if err := rows.Scan(&a.UserID, &a.Email, &a.Name, &a.TwoStepEnabled, &a.Disabled, &a.CreatedAt, &a.LastLoginAt); err != nil {
				return err
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	return out, err
}

// ResetTwoStep clears a person's two-step login (an operator's action after a lost phone): they sign in with their
// password and set it up again. When it was on, the person is told by email with a "not me → security@" warning
// (contracts.InvitationTwoStepReset, BUG-0852), so a reset obtained by impersonating them does not go unnoticed;
// notice_sent=false tells the operator nobody was emailed (no notifications module, no mail server, or two-step login
// was already off) and they must tell the person themselves.
func (s *service) ResetTwoStep(ctx context.Context, email string) (map[string]any, error) {
	var u userRow
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		u, err = s.st.userByEmail(ctx, tx, normEmail(email))
		return err
	}); err != nil {
		return nil, err
	}
	if err := s.clearTwoStep(ctx, u.ID, "identity.two_step.reset", map[string]any{"email": u.Email, "grace_restarted": true}); err != nil {
		return nil, err
	}
	// E4: the recovery under a required owner two-step policy restarts the 7-day grace, so the person sets it up again
	// against an open console rather than a closed one (twostep_policy.go)
	if err := s.restartOwnerTwoStepGrace(ctx, u.ID); err != nil {
		return nil, err
	}
	s.forgetUserAll(ctx, u.ID)
	sent := false
	if u.TOTPEnabledAt != nil { // nothing was turned off otherwise: the notice would be untrue
		sent = s.deliverInvitation(ctx, uuid.Nil, contracts.Invitation{Kind: contracts.InvitationTwoStepReset, Email: u.Email, Name: u.Name})
	}
	return map[string]any{"user_id": u.ID, "email": u.Email, "two_step_enabled": false, "was_enabled": u.TOTPEnabledAt != nil,
		"notice_sent": sent, "grace_restarted": true}, nil
}

// deliverInvitation sends an invitation (or, for contracts.InvitationTwoStepReset, a security notice) through
// contracts.Invitations when a module provides it; false means nothing was sent and the caller shows the one-time
// password once instead (or, for a notice, tells the operator to inform the person).
func (s *service) deliverInvitation(ctx context.Context, tenantID uuid.UUID, inv contracts.Invitation) bool {
	p, err := ports.Get[contracts.Invitations](s.d.Ports)
	if err != nil {
		return false
	}
	res, err := p.SendInvitation(ctx, tenantID, inv)
	if err != nil {
		s.d.Log.Warn("identity: invitation not sent; the operator is told to pass it on instead", "kind", inv.Kind, "err", err)
		return false
	}
	return res.Sent
}
