package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// store holds identity's SQL. Every method takes the caller's transaction:
// tenant-scoped tables (memberships, companies, api_keys) are read in
// InTenantTx, except at login / API-key resolution where the tenant is not
// known yet (InPlatformTx — identity is platform tier, contract §5).
type store struct{}

const userCols = `id, email::text, name, password_hash, is_platform_admin, created_at, last_login_at, disabled_at,
	totp_enabled_at, password_change_required, email_verified_at, sessions_not_before, password_failures, password_locked_until`

func scanUser(row pgx.Row) (userRow, error) {
	var u userRow
	err := row.Scan(&u.ID, &u.Email, &u.Name, &u.PasswordHash, &u.IsPlatformAdmin, &u.CreatedAt, &u.LastLoginAt, &u.DisabledAt,
		&u.TOTPEnabledAt, &u.PasswordChangeRequired, &u.EmailVerifiedAt, &u.SessionsNotBefore, &u.PasswordFailures, &u.PasswordLockedUntil)
	return u, err
}

func (store) userByEmail(ctx context.Context, tx pgx.Tx, email string) (userRow, error) {
	u, err := scanUser(tx.QueryRow(ctx, `SELECT `+userCols+` FROM identity.users WHERE email=$1`, email))
	if errors.Is(err, pgx.ErrNoRows) {
		return u, apperr.NotFound("user", "")
	}
	return u, err
}

func (store) userByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (userRow, error) {
	u, err := scanUser(tx.QueryRow(ctx, `SELECT `+userCols+` FROM identity.users WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return u, apperr.NotFound("user", id)
	}
	return u, err
}

// tenantSlugTaken says whether a workspace has this slug (a sign-up checks it before the address: slugs are public,
// addresses are not).
func (store) tenantSlugTaken(ctx context.Context, tx pgx.Tx, slug string) (bool, error) {
	var taken bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.tenants WHERE slug=$1)`, slug).Scan(&taken)
	return taken, err
}

// insertUser creates the account. u.EmailVerifiedAt is nil for a self sign-up (the person confirms the address with the
// emailed link) and set for an account the Owletly team or an inviter made (the one-time password reaches only that
// mailbox, and the inviter vouches for the address).
func (store) insertUser(ctx context.Context, tx pgx.Tx, u userRow) error {
	_, err := tx.Exec(ctx, `INSERT INTO identity.users (id, email, name, password_hash, is_platform_admin, created_at, updated_at,
		password_change_required, email_verified_at) VALUES ($1,$2,$3,$4,$5,$6,$6,$7,$8)`, u.ID, u.Email, u.Name, u.PasswordHash, u.IsPlatformAdmin,
		u.CreatedAt, u.PasswordChangeRequired, u.EmailVerifiedAt)
	if apperr.IsConflict(err) {
		return apperr.Conflict("email_taken", "a user with this email already exists")
	}
	return err
}

func (store) touchLogin(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time, newHash string) error {
	if newHash != "" {
		_, err := tx.Exec(ctx, `UPDATE identity.users SET last_login_at=$2, password_hash=$3, updated_at=$2 WHERE id=$1`, id, at, newHash)
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE identity.users SET last_login_at=$2 WHERE id=$1`, id, at)
	return err
}

func (store) setUserDisabled(ctx context.Context, tx pgx.Tx, id uuid.UUID, at *time.Time, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE identity.users SET disabled_at=$2, updated_at=$3 WHERE id=$1`, id, at, now)
	return err
}

// setPassword stores a new password hash; mustChange marks a one-time password (operator reset, CLI) that the person
// is asked to replace. A new password also ends a series of wrong ones (lockout.go): the operator's
// identity.reset_password is how a lock is lifted for a person who cannot wait.
func (store) setPassword(ctx context.Context, tx pgx.Tx, id uuid.UUID, hash string, now time.Time, mustChange bool) error {
	_, err := tx.Exec(ctx, `UPDATE identity.users SET password_hash=$2, updated_at=$3, password_change_required=$4,
		password_failures=0, password_failures_since=NULL, password_locked_until=NULL WHERE id=$1`,
		id, hash, now, mustChange)
	return err
}

// membershipsOfUser lists every membership (all tenants) — platform tx only.
func (store) membershipsOfUser(ctx context.Context, tx pgx.Tx, userID uuid.UUID) ([]tenantMembership, error) {
	rows, err := tx.Query(ctx, `SELECT m.tenant_id, t.slug::text, t.name, t.status, m.roles, m.created_at, m.disabled_at,
			m.accepted_terms_version, m.accepted_terms_at, m.two_step_required_since
		FROM identity.memberships m JOIN platform.tenants t ON t.id = m.tenant_id
		WHERE m.user_id=$1 ORDER BY m.created_at, m.tenant_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []tenantMembership
	for rows.Next() {
		var m tenantMembership
		if err := rows.Scan(&m.TenantID, &m.Slug, &m.Name, &m.TenantStatus, &m.Roles, &m.CreatedAt, &m.DisabledAt,
			&m.AcceptedTermsVersion, &m.AcceptedTermsAt, &m.TwoStepRequiredSince); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// acceptTerms records the terms version the person accepted for a workspace (sign-up, or the banner after a change).
// false when the person has no membership there.
func (store) acceptTerms(ctx context.Context, tx pgx.Tx, tenantID, userID uuid.UUID, version string, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE identity.memberships SET accepted_terms_version=$3, accepted_terms_at=$4, updated_at=$4
		WHERE tenant_id=$1 AND user_id=$2`, tenantID, userID, version, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// startTwoStepGrace starts the owner two-step grace of a membership, once (a later call keeps the first instant).
func (store) startTwoStepGrace(ctx context.Context, tx pgx.Tx, tenantID, userID uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE identity.memberships SET two_step_required_since=$3, updated_at=$3
		WHERE tenant_id=$1 AND user_id=$2 AND two_step_required_since IS NULL`, tenantID, userID, now)
	return err
}

// clearTwoStepGrace restarts the grace of every workspace the person owns (an operator's reset of two-step login).
func (store) clearTwoStepGrace(ctx context.Context, tx pgx.Tx, userID uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE identity.memberships SET two_step_required_since=NULL, updated_at=$2
		WHERE user_id=$1 AND two_step_required_since IS NOT NULL`, userID, now)
	return err
}

// --- the sign-up waiting list (signup.go) --------------------------------------------------------------------------

// WaitlistEntry is one address on the sign-up waiting list (identity.waitlist_list).
type WaitlistEntry struct {
	Email      string    `json:"email"`
	Country    string    `json:"country"`
	Reason     string    `json:"reason"` // country_closed | access_allowlist
	TenantName string    `json:"tenant_name"`
	Name       string    `json:"name"`
	Requests   int       `json:"requests"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// upsertWaitlist adds an address to the waiting list, or counts another request from it (the newer details win when
// given, the reason follows the latest request).
func (store) upsertWaitlist(ctx context.Context, tx pgx.Tx, e WaitlistEntry, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO identity.signup_waitlist (email, country, reason, tenant_name, name, requests, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,1,$6,$6)
		ON CONFLICT (email) DO UPDATE SET requests = identity.signup_waitlist.requests + 1, updated_at = EXCLUDED.updated_at,
		  reason = EXCLUDED.reason,
		  country = CASE WHEN EXCLUDED.country = '' THEN identity.signup_waitlist.country ELSE EXCLUDED.country END,
		  tenant_name = CASE WHEN EXCLUDED.tenant_name = '' THEN identity.signup_waitlist.tenant_name ELSE EXCLUDED.tenant_name END,
		  name = CASE WHEN EXCLUDED.name = '' THEN identity.signup_waitlist.name ELSE EXCLUDED.name END`,
		e.Email, e.Country, e.Reason, e.TenantName, e.Name, now)
	return err
}

// listWaitlist returns the waiting list, oldest first (at most limit rows).
func (store) listWaitlist(ctx context.Context, tx pgx.Tx, limit int) ([]WaitlistEntry, error) {
	rows, err := tx.Query(ctx, `SELECT email::text, country, reason, tenant_name, name, requests, created_at, updated_at
		FROM identity.signup_waitlist ORDER BY created_at, email LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WaitlistEntry{}
	for rows.Next() {
		var e WaitlistEntry
		if err := rows.Scan(&e.Email, &e.Country, &e.Reason, &e.TenantName, &e.Name, &e.Requests, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// removeWaitlist takes addresses off the waiting list (invited, or asked to be forgotten), returning how many were there.
func (store) removeWaitlist(ctx context.Context, tx pgx.Tx, emails []string) (int, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM identity.signup_waitlist WHERE email = ANY($1::citext[])`, emails)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

const memberCols = `u.id, u.email::text, u.name, m.roles, m.created_at, u.last_login_at, coalesce(m.disabled_at, u.disabled_at),
	(SELECT array_agg(b.branch_id ORDER BY b.branch_id) FROM identity.membership_branches b WHERE b.membership_id = m.id)`

func scanMember(row pgx.Row) (Member, error) {
	var m Member
	err := row.Scan(&m.UserID, &m.Email, &m.Name, &m.Roles, &m.CreatedAt, &m.LastLoginAt, &m.DisabledAt, &m.BranchIDs)
	return m, err
}

type memberCursor struct {
	CreatedAt time.Time `json:"c"`
	UserID    uuid.UUID `json:"u"`
}

// listMembers pages the tenant's members (tenant tx; RLS scopes memberships). within (nil = everyone) keeps only
// the members narrowed to branches that are all among within: what a branch-scoped caller sees (B2).
func (store) listMembers(ctx context.Context, tx pgx.Tx, after *memberCursor, limit int, within []uuid.UUID) ([]Member, error) {
	q := `SELECT ` + memberCols + ` FROM identity.memberships m JOIN identity.users u ON u.id = m.user_id`
	args := []any{limit}
	where := []string{}
	if after != nil {
		where = append(where, `(m.created_at, m.user_id) > ($2, $3)`)
		args = append(args, after.CreatedAt, after.UserID)
	}
	if within != nil {
		args = append(args, within)
		n := fmt.Sprintf("$%d", len(args))
		where = append(where, `EXISTS (SELECT 1 FROM identity.membership_branches b WHERE b.membership_id = m.id)`,
			`NOT EXISTS (SELECT 1 FROM identity.membership_branches b WHERE b.membership_id = m.id AND NOT (b.branch_id = ANY(`+n+`)))`)
	}
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, " AND ")
	}
	q += ` ORDER BY m.created_at, m.user_id LIMIT $1`
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Member{}
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (store) member(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (Member, error) {
	m, err := scanMember(tx.QueryRow(ctx, `SELECT `+memberCols+` FROM identity.memberships m
		JOIN identity.users u ON u.id = m.user_id WHERE m.user_id=$1`, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return m, apperr.NotFound("member", userID)
	}
	return m, err
}

func (store) insertMembership(ctx context.Context, tx pgx.Tx, id, tenantID, userID uuid.UUID, roles []string, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO identity.memberships (id, tenant_id, user_id, roles, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$5) ON CONFLICT (tenant_id, user_id) DO NOTHING`, id, tenantID, userID, roles, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (store) updateMembership(ctx context.Context, tx pgx.Tx, userID uuid.UUID, roles []string, disabledAt *time.Time, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE identity.memberships SET roles=$2, disabled_at=$3, updated_at=$4 WHERE user_id=$1`,
		userID, roles, disabledAt, now)
	return err
}

// setMembershipBranches replaces the branches a member is narrowed to (none = every branch; tenant tx, B2).
func (store) setMembershipBranches(ctx context.Context, tx pgx.Tx, tenantID, userID uuid.UUID, branchIDs []uuid.UUID, now time.Time) error {
	var mid uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM identity.memberships WHERE user_id=$1`, userID).Scan(&mid); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("member", userID)
		}
		return err
	}
	keep := branchIDs
	if keep == nil {
		keep = []uuid.UUID{} // ANY(NULL) keeps nothing out: an empty array drops every row
	}
	if _, err := tx.Exec(ctx, `DELETE FROM identity.membership_branches WHERE membership_id=$1 AND NOT (branch_id = ANY($2))`, mid, keep); err != nil {
		return err
	}
	for _, b := range branchIDs {
		if _, err := tx.Exec(ctx, `INSERT INTO identity.membership_branches (tenant_id, membership_id, branch_id, created_at) VALUES ($1,$2,$3,$4)
			ON CONFLICT DO NOTHING`, tenantID, mid, b, now); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE identity.memberships SET updated_at=$2 WHERE id=$1`, mid, now)
	return err
}

// activeOwners counts enabled owners of the current tenant (tenant tx).
func (store) activeOwners(ctx context.Context, tx pgx.Tx) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM identity.memberships m JOIN identity.users u ON u.id = m.user_id
		WHERE 'owner' = ANY(m.roles) AND m.disabled_at IS NULL AND u.disabled_at IS NULL`).Scan(&n)
	return n, err
}

// membershipState is what the authenticator re-checks per request (cached).
type membershipState struct {
	// Listed: the user's email is on the console access allow-list (identity.access_allowlist).
	Listed     bool     `json:"listed"`
	Found      bool     `json:"found"`
	Roles      []string `json:"roles"`
	Disabled   bool     `json:"disabled"`
	UserFound  bool     `json:"user_found"`
	UserOff    bool     `json:"user_off"`
	Admin      bool     `json:"admin"`
	Name       string   `json:"name"`
	Email      string   `json:"email"`
	TenantGone bool     `json:"tenant_gone"`
	// MustChange: the account still runs on a one-time password (users.password_change_required).
	MustChange bool `json:"must_change"`
	// Verified: the address is confirmed (users.email_verified_at); an unverified owner gets no console session (E1).
	Verified bool `json:"verified"`
	// SessionsNotBefore: tokens issued before it are refused (a password reset ended every sign-in; E2).
	SessionsNotBefore *time.Time `json:"snb,omitempty"`
	// TwoStep: two-step login is on for the account (users.totp_enabled_at); TwoStepSince: when the owner two-step
	// grace of this membership started (memberships.two_step_required_since; E4, twostep_policy.go).
	TwoStep      bool       `json:"totp"`
	TwoStepSince *time.Time `json:"tss,omitempty"`
	// Branches: the branches the membership is narrowed to (identity.membership_branches; none = every branch; B2).
	Branches []uuid.UUID `json:"br,omitempty"`
}

func (store) principalState(ctx context.Context, tx pgx.Tx, userID, tenantID uuid.UUID) (membershipState, error) {
	var st membershipState
	err := tx.QueryRow(ctx, `SELECT u.name, u.email::text, u.is_platform_admin, u.disabled_at IS NOT NULL,
			EXISTS (SELECT 1 FROM identity.access_allowlist a WHERE a.email = u.email), u.password_change_required,
			u.email_verified_at IS NOT NULL, u.sessions_not_before, u.totp_enabled_at IS NOT NULL
		FROM identity.users u WHERE u.id=$1`, userID).
		Scan(&st.Name, &st.Email, &st.Admin, &st.UserOff, &st.Listed, &st.MustChange, &st.Verified, &st.SessionsNotBefore, &st.TwoStep)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	st.UserFound = true
	if tenantID == uuid.Nil {
		return st, nil
	}
	err = tx.QueryRow(ctx, `SELECT m.roles, m.disabled_at IS NOT NULL, m.two_step_required_since,
			(SELECT array_agg(b.branch_id ORDER BY b.branch_id) FROM identity.membership_branches b WHERE b.membership_id = m.id)
		FROM identity.memberships m WHERE m.tenant_id=$1 AND m.user_id=$2`,
		tenantID, userID).Scan(&st.Roles, &st.Disabled, &st.TwoStepSince, &st.Branches)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	st.Found = true
	return st, nil
}

// --- companies -----------------------------------------------------------------

func (store) company(ctx context.Context, tx pgx.Tx) (*Company, error) {
	var c Company
	var id uuid.UUID
	var addr []byte
	var created, updated time.Time
	err := tx.QueryRow(ctx, `SELECT id, tenant_id, name, legal_name, country, currency, bin_vat_reg_no, address,
		fiscal_year_start_month, timezone, created_at, updated_at FROM identity.companies`).
		Scan(&id, &c.TenantID, &c.Name, &c.LegalName, &c.Country, &c.Currency, &c.BINVATRegNo, &addr,
			&c.FiscalYearStartMonth, &c.Timezone, &created, &updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(addr, &c.Address)
	c.ID, c.CreatedAt, c.UpdatedAt = &id, &created, &updated
	return &c, nil
}

// upsertCompany inserts or updates the tenant's company.
func (store) upsertCompany(ctx context.Context, tx pgx.Tx, id uuid.UUID, c Company, now time.Time) error {
	addr, err := json.Marshal(c.Address)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO identity.companies (id, tenant_id, name, legal_name, country, currency, bin_vat_reg_no,
		address, fiscal_year_start_month, timezone, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11)
		ON CONFLICT (tenant_id) DO UPDATE SET name=EXCLUDED.name, legal_name=EXCLUDED.legal_name, country=EXCLUDED.country,
		  currency=EXCLUDED.currency, bin_vat_reg_no=EXCLUDED.bin_vat_reg_no, address=EXCLUDED.address,
		  fiscal_year_start_month=EXCLUDED.fiscal_year_start_month, timezone=EXCLUDED.timezone, updated_at=EXCLUDED.updated_at`,
		id, c.TenantID, c.Name, c.LegalName, c.Country, c.Currency, c.BINVATRegNo, addr, c.FiscalYearStartMonth, c.Timezone, now)
	return err
}

// insertCompanyIfMissing is the idempotent seed/signup variant.
func (store) insertCompanyIfMissing(ctx context.Context, tx pgx.Tx, id uuid.UUID, c Company, now time.Time) error {
	addr, err := json.Marshal(c.Address)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO identity.companies (id, tenant_id, name, legal_name, country, currency, bin_vat_reg_no,
		address, fiscal_year_start_month, timezone, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11) ON CONFLICT (tenant_id) DO NOTHING`,
		id, c.TenantID, c.Name, c.LegalName, c.Country, c.Currency, c.BINVATRegNo, addr, c.FiscalYearStartMonth, c.Timezone, now)
	return err
}

// --- API keys ----------------------------------------------------------------------

const keyCols = `id, name, prefix, roles, scopes, created_by, created_by_key, created_at, last_used_at, revoked_at,
	oauth_client_id, coalesce((SELECT c.client_name FROM identity.oauth_clients c WHERE c.client_id = api_keys.oauth_client_id), ''), branch_ids,
	coalesce(agent, ''), agent_permissions, agent_updated_at`

func scanKey(row pgx.Row) (APIKeyView, error) {
	var k APIKeyView
	err := row.Scan(&k.ID, &k.Name, &k.Prefix, &k.Roles, &k.Scopes, &k.CreatedBy, &k.CreatedByKey, &k.CreatedAt, &k.LastUsedAt, &k.RevokedAt,
		&k.OAuthClientID, &k.OAuthClientName, &k.BranchIDs, &k.Agent, &k.AgentPermissions, &k.AgentUpdatedAt)
	k.decorate()
	return k, err
}

func (store) listKeys(ctx context.Context, tx pgx.Tx) ([]APIKeyView, error) {
	rows, err := tx.Query(ctx, `SELECT `+keyCols+` FROM identity.api_keys ORDER BY created_at DESC, id DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIKeyView{}
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (store) insertKey(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, k APIKeyView, hash string) error {
	var agent *string
	var agentPerms []string
	if k.Agent != "" { // an agent principal (agents.go): its permissions are never NULL
		agent, agentPerms = &k.Agent, k.AgentPermissions
		if agentPerms == nil {
			agentPerms = []string{}
		}
	}
	_, err := tx.Exec(ctx, `INSERT INTO identity.api_keys (id, tenant_id, name, prefix, key_hash, roles, scopes, created_by, created_by_key, created_at,
		oauth_client_id, branch_ids, agent, agent_permissions, agent_updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		k.ID, tenantID, k.Name, k.Prefix, hash, k.Roles, k.Scopes, k.CreatedBy, k.CreatedByKey, k.CreatedAt, k.OAuthClientID, k.BranchIDs,
		agent, agentPerms, k.AgentUpdatedAt)
	return err
}

// keyByID loads one key of the current tenant (ok=false when not found).
func (store) keyByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (APIKeyView, bool, error) {
	k, err := scanKey(tx.QueryRow(ctx, `SELECT `+keyCols+` FROM identity.api_keys WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return k, false, nil
	}
	return k, err == nil, err
}

// revokeKey revokes one key and every key created by it (created_by_key, transitively), returning the hashes it
// revoked (none when the key was already revoked and nothing under it is active).
func (store) revokeKey(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) ([]string, error) {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM identity.api_keys WHERE id=$1)`, id).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, apperr.NotFound("api key", id)
	}
	rows, err := tx.Query(ctx, `WITH RECURSIVE tree(id) AS (
			SELECT $1::uuid
			UNION SELECT k.id FROM identity.api_keys k JOIN tree t ON k.created_by_key = t.id
		)
		UPDATE identity.api_keys SET revoked_at=$2 WHERE id IN (SELECT id FROM tree) AND revoked_at IS NULL RETURNING key_hash`, id, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// revokeAllKeys revokes every active key of the current tenant, returning their hashes.
func (store) revokeAllKeys(ctx context.Context, tx pgx.Tx, now time.Time) ([]string, error) {
	rows, err := tx.Query(ctx, `UPDATE identity.api_keys SET revoked_at=$1 WHERE revoked_at IS NULL RETURNING key_hash`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// keyState is the cached resolution of an API key hash. Scopes nil = an entry cached before scopes existed (full).
type keyState struct {
	Found     bool       `json:"found"`
	ID        uuid.UUID  `json:"id"`
	TenantID  uuid.UUID  `json:"tenant_id"`
	Name      string     `json:"name"`
	Roles     []string   `json:"roles"`
	Scopes    []string   `json:"scopes"`
	CreatedBy *uuid.UUID `json:"created_by,omitempty"`
	Revoked   bool       `json:"revoked"`
	// OAuth: the row is an assistant's OAuth grant (no secret was ever issued; only its access tokens work).
	OAuth bool `json:"oauth,omitempty"`
	// BranchIDs: the branches the key is limited to (nil = every branch; B2).
	BranchIDs []uuid.UUID `json:"br,omitempty"`
	// Agent: the row is an agent principal (agents.go; no secret was ever issued, it never authenticates).
	Agent bool `json:"agent,omitempty"`
}

// keyByHash resolves a key across tenants (platform tx).
func (store) keyByHash(ctx context.Context, tx pgx.Tx, hash string) (keyState, error) {
	var k keyState
	err := tx.QueryRow(ctx, `SELECT id, tenant_id, name, roles, scopes, created_by, revoked_at IS NOT NULL, oauth_client_id IS NOT NULL, branch_ids,
		agent IS NOT NULL FROM identity.api_keys WHERE key_hash=$1`, hash).
		Scan(&k.ID, &k.TenantID, &k.Name, &k.Roles, &k.Scopes, &k.CreatedBy, &k.Revoked, &k.OAuth, &k.BranchIDs, &k.Agent)
	if errors.Is(err, pgx.ErrNoRows) {
		return k, nil
	}
	if err != nil {
		return k, err
	}
	k.Found = true
	return k, nil
}

func (store) touchKey(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE identity.api_keys SET last_used_at=$2 WHERE id=$1`, id, now)
	return err
}
