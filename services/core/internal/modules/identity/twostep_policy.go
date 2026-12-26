package identity

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// The owner two-step policy (public beta, track E4; D-1682: optional by default, with a strong prompt, and the
// setting ready to flip).
//
//   - Identity setting owner_two_step: "optional" (the default) or "required", global with a per-workspace override
//     (the settings store merges the layers, so an operator can require it for one workspace or for all).
//   - Under "required" an owner whose two-step login is off gets a 7-day grace, counted from the first sign-in or
//     GET /me under the policy (memberships.two_step_required_since); GET /me "owner_two_step" carries the policy, the
//     end of the grace and whether it is enforced, which the console shows as a banner, then as a gate.
//   - After the grace, an owner session WITHOUT two-step login (an account that never set it up, or an older session
//     of one that did) has its roles withheld by the authenticator: every permission-guarded route answers 403, while
//     GET /me, the two-step set-up routes, change-password, switch-tenant and sign-out still work, so the person sets
//     it up and continues with the new two-step session. Staff, API keys and operators' support access are untouched.
//   - Owners cannot switch two-step login off while a workspace they own requires it (409 two_step_required, as for
//     operators). The recovery after a lost phone is the operator's identity.reset_two_step, which clears the
//     authenticator AND restarts the grace, so the person signs in with the password and sets it up again within a
//     week rather than against a closed console. Flipping the policy off and on again does not restart a grace.

// ownerTwoStepPolicy is the policy in force for a workspace (optional when unset or unknown).
func (s *service) ownerTwoStepPolicy(ctx context.Context, tenantID uuid.UUID) string {
	if strings.EqualFold(strings.TrimSpace(s.settings(ctx, tenantID).OwnerTwoStep), OwnerTwoStepRequired) {
		return OwnerTwoStepRequired
	}
	return OwnerTwoStepOptional
}

// ownerTwoStepView is GET /me "owner_two_step" for an owner's membership m, starting the grace if the policy requires
// two-step login and the person has not set it up (nil for anyone who does not own the workspace).
func (s *service) ownerTwoStepView(ctx context.Context, u userRow, m *tenantMembership, sessionMFA bool) *OwnerTwoStepView {
	if m == nil || !slices.Contains(m.Roles, rbac.Owner) {
		return nil
	}
	v := &OwnerTwoStepView{Policy: s.ownerTwoStepPolicy(ctx, m.TenantID), SessionMFA: sessionMFA}
	if v.Policy != OwnerTwoStepRequired {
		return v
	}
	now := s.d.Clock.Now()
	if u.TOTPEnabledAt == nil {
		v.Required = true
		since := m.TwoStepRequiredSince
		if since == nil {
			if t, err := s.startOwnerTwoStepGrace(ctx, m.TenantID, u.ID); err == nil {
				since = &t
			} else {
				s.d.Log.Warn("identity: owner two-step grace not started", "user", u.ID, "tenant", m.TenantID, "err", err)
			}
		}
		if since != nil {
			until := since.Add(ownerTwoStepGrace)
			v.GraceUntil = &until
		}
	}
	v.Enforced = !sessionMFA && graceOver(m.TwoStepRequiredSince, now)
	return v
}

// graceOver reports whether a grace that started at since has run out (never, before it started).
func graceOver(since *time.Time, now time.Time) bool {
	return since != nil && !now.Before(since.Add(ownerTwoStepGrace))
}

// startOwnerTwoStepGrace stamps the start of the grace on the membership (once) and drops the cached principal state so
// the authenticator sees it.
func (s *service) startOwnerTwoStepGrace(ctx context.Context, tenantID, userID uuid.UUID) (time.Time, error) {
	now := s.d.Clock.Now()
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error { return s.st.startTwoStepGrace(ctx, tx, tenantID, userID, now) })
	if err != nil {
		return now, err
	}
	s.forgetPrincipal(ctx, userID, tenantID)
	return now, nil
}

// noteOwnerTwoStep starts the grace at a sign-in (session issue) for an owner without two-step login under a required
// policy; cheap conditions first, the settings lookup only for owners.
func (s *service) noteOwnerTwoStep(ctx context.Context, u userRow, mems []tenantMembership, tenantID uuid.UUID) {
	if u.TOTPEnabledAt != nil || tenantID == uuid.Nil {
		return
	}
	for i := range mems {
		m := &mems[i]
		if m.TenantID != tenantID || !slices.Contains(m.Roles, rbac.Owner) || m.TwoStepRequiredSince != nil {
			continue
		}
		if s.ownerTwoStepPolicy(ctx, tenantID) == OwnerTwoStepRequired {
			if _, err := s.startOwnerTwoStepGrace(ctx, tenantID, u.ID); err != nil {
				s.d.Log.Warn("identity: owner two-step grace not started", "user", u.ID, "tenant", tenantID, "err", err)
			}
		}
		return
	}
}

// ownerTwoStepEnforced is the authenticator's rule: the roles of an owner session without two-step login are withheld
// once the grace is over under a required policy.
func (s *service) ownerTwoStepEnforced(ctx context.Context, tenantID uuid.UUID, st membershipState, sessionMFA bool) bool {
	if sessionMFA || !slices.Contains(st.Roles, rbac.Owner) || !graceOver(st.TwoStepSince, s.d.Clock.Now()) {
		return false
	}
	return s.ownerTwoStepPolicy(ctx, tenantID) == OwnerTwoStepRequired
}

// ownerTwoStepRequiredAnywhere reports whether the person owns a usable workspace whose policy requires two-step
// login (then they cannot switch it off themselves).
func (s *service) ownerTwoStepRequiredAnywhere(ctx context.Context, userID uuid.UUID) (bool, error) {
	mems, err := db.PlatformRead(ctx, s.d.DB, func(tx pgx.Tx) ([]tenantMembership, error) { return s.st.membershipsOfUser(ctx, tx, userID) })
	if err != nil {
		return false, err
	}
	for _, m := range mems {
		if m.usable() && slices.Contains(m.Roles, rbac.Owner) && s.ownerTwoStepPolicy(ctx, m.TenantID) == OwnerTwoStepRequired {
			return true, nil
		}
	}
	return false, nil
}

// restartOwnerTwoStepGrace clears the grace of every workspace the person owns (an operator's reset of two-step login).
func (s *service) restartOwnerTwoStepGrace(ctx context.Context, userID uuid.UUID) error {
	now := s.d.Clock.Now()
	return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error { return s.st.clearTwoStepGrace(ctx, tx, userID, now) })
}
