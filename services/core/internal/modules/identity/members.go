package identity

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// --- members -----------------------------------------------------------------------

// InviteInput is POST /v1/identity/users.
type InviteInput struct {
	Email    string      `json:"email" ts:"!"`
	Name     string      `json:"name" ts:"!"`
	Roles    []rbac.Role `json:"roles" ts:"!"`
	Password string      `json:"password,omitempty"` // optional; a temporary one is generated otherwise
	// BranchIDs narrows the member to these branches (none = every branch; never for owners and admins; B2).
	BranchIDs []uuid.UUID `json:"branch_ids,omitempty"`
}

// InviteResult is the invite response. TemporaryPassword is returned ONCE
// when the user was created without a password (no e-mail delivery yet).
type InviteResult struct {
	Member            Member `json:"member"`
	Created           bool   `json:"created"`
	TemporaryPassword string `json:"temporary_password,omitempty"`
	// InvitationSent: a notifications module delivered the one-time password (contracts.Invitations); it is then
	// not in this response (added 2026-12-07).
	InvitationSent bool `json:"invitation_sent" ts:"-"`
}

func (s *service) Invite(ctx context.Context, p httpx.Principal, in InviteInput) (InviteResult, error) {
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return InviteResult{}, err
	}
	in.Email = normEmail(in.Email)
	in.Name = strings.TrimSpace(in.Name)
	var fes []apperr.FieldError
	if !validEmail(in.Email) {
		fes = append(fes, apperr.Field("email", "invalid_email", "a valid email address is required"))
	}
	roles, rerr := validateRoles("roles", in.Roles)
	if rerr != nil {
		fes = append(fes, apperr.From(rerr).Fields...)
	}
	st := s.settings(ctx, tid)
	if in.Password != "" {
		if err := s.checkPassword("password", in.Password, st.PasswordMinLength); err != nil {
			fes = append(fes, apperr.From(err).Fields...)
		}
	}
	if len(fes) > 0 {
		return InviteResult{}, apperr.Invalid("invalid invitation", fes...)
	}
	if slices.Contains(roles, rbac.Owner) && !p.Can(PermOwnerManage) {
		return InviteResult{}, apperr.Forbidden("permission_denied", "only owners can grant the owner role")
	}
	branches := normBranchIDs(in.BranchIDs)
	if err := staffRules(p, roles, branches); err != nil {
		return InviteResult{}, err
	}
	if err := s.checkBranches(ctx, tid, "branch_ids", branches); err != nil {
		return InviteResult{}, err
	}
	pw, temp := in.Password, ""
	if pw == "" {
		temp = randomPassword(16)
		pw = temp
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return InviteResult{}, err
	}
	now := s.d.Clock.Now()
	res := InviteResult{}
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		u, err := s.st.userByEmail(ctx, tx, in.Email)
		switch {
		case apperr.IsNotFound(err):
			name := in.Name
			if name == "" {
				name = in.Email[:strings.IndexByte(in.Email, '@')]
			}
			// invited by a member (or provisioned by an operator): the inviter vouches for the address and the one-time
			// password reaches only that mailbox, so the account counts as verified (only a self sign-up starts unverified)
			u = userRow{ID: ids.New(), Email: in.Email, Name: name, PasswordHash: hash, CreatedAt: now, PasswordChangeRequired: temp != "",
				EmailVerifiedAt: &now}
			if err := s.st.insertUser(ctx, tx, u); err != nil {
				return err
			}
			res.Created = true
			if err := s.d.Bus.PublishTx(ctx, tx, mustEvent(tid, EventUserCreated, u.ID.String(), userCreatedData(u))); err != nil {
				return err
			}
		case err != nil:
			return err
		}
		ok, err := s.st.insertMembership(ctx, tx, ids.New(), tid, u.ID, roles, now)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.Conflict("already_member", in.Email+" is already a member of this workspace")
		}
		if branches != nil {
			if err := s.st.setMembershipBranches(ctx, tx, tid, u.ID, branches, now); err != nil {
				return err
			}
		}
		if res.Member, err = s.st.member(ctx, tx, u.ID); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.member.invited", Resource: "identity.membership",
			ResourceID: u.ID.String(), After: map[string]any{"email": u.Email, "roles": roles, "new_user": res.Created, "branch_ids": branches}}); err != nil {
			return err
		}
		return s.d.Bus.PublishTx(ctx, tx, mustEvent(tid, EventMembershipCreated, u.ID.String(),
			map[string]any{"user_id": u.ID, "roles": roles, "branch_ids": branches}))
	})
	if err != nil {
		return InviteResult{}, err
	}
	if res.Created && temp != "" {
		ws := ""
		if t, err := s.d.Platform.Tenancy.GetTenant(ctx, tid); err == nil {
			ws = t.Name
		}
		if s.deliverInvitation(ctx, tid, contracts.Invitation{Kind: contracts.InvitationWorkspaceUser, Email: res.Member.Email,
			Name: res.Member.Name, WorkspaceName: ws, TemporaryPassword: temp}) {
			res.InvitationSent = true
		} else {
			res.TemporaryPassword = temp
		}
	}
	return res, nil
}

// MemberPatch is PATCH /v1/identity/users/{user_id}.
type MemberPatch struct {
	Roles    []rbac.Role `json:"roles,omitempty"`
	Disabled *bool       `json:"disabled,omitempty"`
	// BranchIDs replaces the branches the member is narrowed to: absent = unchanged, [] = every branch (B2).
	BranchIDs *[]uuid.UUID `json:"branch_ids,omitempty"`
}

func (s *service) UpdateMember(ctx context.Context, p httpx.Principal, userID uuid.UUID, in MemberPatch) (Member, error) {
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return Member{}, err
	}
	var newRoles []string
	if in.Roles != nil {
		if newRoles, err = validateRoles("roles", in.Roles); err != nil {
			return Member{}, err
		}
	}
	if in.Roles == nil && in.Disabled == nil && in.BranchIDs == nil {
		return Member{}, apperr.Invalid("nothing to update", apperr.Field("roles", "required", "roles, disabled or branch_ids"))
	}
	var newBranches []uuid.UUID
	if in.BranchIDs != nil {
		newBranches = normBranchIDs(*in.BranchIDs)
		if err := s.checkBranches(ctx, tid, "branch_ids", newBranches); err != nil {
			return Member{}, err
		}
	}
	now := s.d.Clock.Now()
	var out Member
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		cur, err := s.st.member(ctx, tx, userID)
		if err != nil {
			return err
		}
		if err := visibleStaff(p, cur); err != nil { // B2: a branch-scoped caller changes the staff of their branches only
			return err
		}
		roles := cur.Roles
		if newRoles != nil {
			roles = newRoles
		}
		touchesOwner := slices.Contains(cur.Roles, rbac.Owner) || slices.Contains(roles, rbac.Owner)
		if touchesOwner && !p.Can(PermOwnerManage) {
			return apperr.Forbidden("permission_denied", "only owners can change owners")
		}
		// B2: the branches the member ends up with; a promotion to owner or admin that names none drops them
		branches := cur.BranchIDs
		if in.BranchIDs != nil {
			branches = newBranches
		} else if rbac.BranchUnscoped(roles) {
			branches = nil
		}
		if err := staffRules(p, roles, branches); err != nil {
			return err
		}
		var disabledAt *time.Time
		var mDisabled *time.Time
		if err := tx.QueryRow(ctx, `SELECT disabled_at FROM identity.memberships WHERE user_id=$1`, userID).Scan(&mDisabled); err != nil {
			return err
		}
		disabledAt = mDisabled
		if in.Disabled != nil {
			if *in.Disabled && disabledAt == nil {
				disabledAt = &now
			} else if !*in.Disabled {
				disabledAt = nil
			}
		}
		if err := s.st.updateMembership(ctx, tx, userID, roles, disabledAt, now); err != nil {
			return err
		}
		if !slices.Equal(branches, cur.BranchIDs) {
			if err := s.st.setMembershipBranches(ctx, tx, tid, userID, branches, now); err != nil {
				return err
			}
		}
		owners, err := s.st.activeOwners(ctx, tx)
		if err != nil {
			return err
		}
		if owners == 0 {
			return apperr.Unprocessable("last_owner", "a workspace must keep at least one active owner")
		}
		if out, err = s.st.member(ctx, tx, userID); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.member.updated", Resource: "identity.membership",
			ResourceID: userID.String(), Before: map[string]any{"roles": cur.Roles, "disabled": mDisabled != nil, "branch_ids": cur.BranchIDs},
			After: map[string]any{"roles": roles, "disabled": disabledAt != nil, "branch_ids": branches}}); err != nil {
			return err
		}
		return s.d.Bus.PublishTx(ctx, tx, mustEvent(tid, EventMembershipUpdated, userID.String(),
			map[string]any{"user_id": userID, "roles": roles, "disabled": disabledAt != nil, "branch_ids": branches}))
	})
	if err != nil {
		return Member{}, err
	}
	s.forgetPrincipal(ctx, userID, tid)
	return out, nil
}
