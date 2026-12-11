package identity

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
)

// The console access allow-list (founders' A-14, 2026-12-07: "only allow-listed tester emails reach the console,
// while shopper payment pages and the API stay public"; later people register themselves).
//
// While it is on — identity setting access_allowlist, and ALWAYS while OWLETLY_ALPHA=1 — a person gets a console
// session only when their email is on identity.access_allowlist or they are a platform operator, sign-up is closed,
// and the authenticator refuses sessions of people taken off the list (within the 30-second principal cache). API
// keys a listed owner created keep working (the API stays public), and so do shopper pages (no session at all).
// Operators manage the list with the identity.access_allowlist_* actions (ops console) or `owletly allowlist`.

// AllowlistEntry is one allow-listed email.
type AllowlistEntry struct {
	Email     string    `json:"email"`
	Note      string    `json:"note"`
	AddedBy   string    `json:"added_by"`
	CreatedAt time.Time `json:"created_at"`
}

// allowlistOn reports whether the allow-list gates console sign-in.
func (s *service) allowlistOn(ctx context.Context) bool {
	return s.d.Config.Alpha || s.settings(ctx, uuid.Nil).AccessAllowlist
}

// errNotAllowlisted is the sign-in refusal for an email that is not on the list.
func errNotAllowlisted() error {
	return apperr.Forbidden("access_not_allowlisted",
		"Owletly is invite-only for now: ask the Owletly team to add your email to the access list")
}

// checkAllowlisted refuses a console session to u while the allow-list is on and u is neither listed nor an operator.
func (s *service) checkAllowlisted(ctx context.Context, u userRow) error {
	if u.IsPlatformAdmin || !s.allowlistOn(ctx) {
		return nil
	}
	var listed bool
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM identity.access_allowlist WHERE email=$1)`, u.Email).Scan(&listed)
	})
	if err != nil {
		return err
	}
	if !listed {
		return errNotAllowlisted()
	}
	return nil
}

// AllowlistAdd adds (or updates the note of) emails; it returns the entries and how many were new.
func (s *service) AllowlistAdd(ctx context.Context, emails []string, note string) ([]AllowlistEntry, int, error) {
	norm, err := normEmails(emails)
	if err != nil {
		return nil, 0, err
	}
	note = strings.TrimSpace(note)
	if len(note) > 200 {
		return nil, 0, apperr.Invalid("note too long", apperr.Field("note", "too_long", "at most 200 characters"))
	}
	actor := audit.ActorFrom(ctx)
	now := s.d.Clock.Now()
	added := 0
	var out []AllowlistEntry
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		for _, e := range norm {
			var inserted bool
			if err := tx.QueryRow(ctx, `INSERT INTO identity.access_allowlist (email, note, added_by, created_at) VALUES ($1,$2,$3,$4)
				ON CONFLICT (email) DO UPDATE SET note = CASE WHEN EXCLUDED.note = '' THEN identity.access_allowlist.note ELSE EXCLUDED.note END
				RETURNING (xmax = 0)`, e, note, truncate(actor.String(), 200), now).Scan(&inserted); err != nil {
				return err
			}
			if inserted {
				added++
			}
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.access_allowlist.added", Resource: "identity.access_allowlist",
			ResourceID: "console", After: map[string]any{"emails": norm, "note": note, "new": added}}); err != nil {
			return err
		}
		var err error
		out, err = listAllowlist(ctx, tx, norm)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	for _, e := range norm {
		s.forgetEmail(ctx, e)
	}
	return out, added, nil
}

// AllowlistRemove takes emails off the list; their console sessions stop within the principal cache TTL.
func (s *service) AllowlistRemove(ctx context.Context, emails []string) (int, error) {
	norm, err := normEmails(emails)
	if err != nil {
		return 0, err
	}
	removed := 0
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM identity.access_allowlist WHERE email = ANY($1::citext[])`, norm)
		if err != nil {
			return err
		}
		removed = int(tag.RowsAffected())
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.access_allowlist.removed", Resource: "identity.access_allowlist",
			ResourceID: "console", Before: map[string]any{"emails": norm}, After: map[string]any{"removed": removed}})
	})
	if err != nil {
		return 0, err
	}
	for _, e := range norm {
		s.forgetEmail(ctx, e)
	}
	return removed, nil
}

// AllowlistList returns the whole list (oldest first) and whether it gates sign-in now.
func (s *service) AllowlistList(ctx context.Context) ([]AllowlistEntry, error) {
	var out []AllowlistEntry
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = listAllowlist(ctx, tx, nil)
		return err
	})
	return out, err
}

func listAllowlist(ctx context.Context, tx pgx.Tx, only []string) ([]AllowlistEntry, error) {
	q := `SELECT email::text, note, added_by, created_at FROM identity.access_allowlist`
	args := []any{}
	if only != nil {
		q += ` WHERE email = ANY($1::citext[])`
		args = append(args, only)
	}
	rows, err := tx.Query(ctx, q+` ORDER BY created_at, email`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AllowlistEntry{}
	for rows.Next() {
		var e AllowlistEntry
		if err := rows.Scan(&e.Email, &e.Note, &e.AddedBy, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func normEmails(emails []string) ([]string, error) {
	if len(emails) == 0 || len(emails) > 200 {
		return nil, apperr.Invalid("emails required", apperr.Field("emails", "required", "1-200 email addresses"))
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(emails))
	for i, e := range emails {
		e = normEmail(e)
		if !validEmail(e) {
			return nil, apperr.Invalid("invalid email", apperr.Field("emails", "invalid_email", "entry "+itoa(i+1)+" is not an email address"))
		}
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out, nil
}

// forgetEmail drops the cached principal states of the account with this email (if any).
func (s *service) forgetEmail(ctx context.Context, email string) {
	var id uuid.UUID
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM identity.users WHERE email=$1`, email).Scan(&id)
	})
	if err == nil {
		s.forgetUserAll(ctx, id)
	}
}

// forgetUserAll drops every cached principal state of a user (all tenants and none).
func (s *service) forgetUserAll(ctx context.Context, userID uuid.UUID) {
	var tenants []uuid.UUID
	_ = s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		mems, err := s.st.membershipsOfUser(ctx, tx, userID)
		for _, x := range mems {
			tenants = append(tenants, x.TenantID)
		}
		return err
	})
	for _, t := range append(tenants, uuid.Nil) {
		s.forgetPrincipal(ctx, userID, t)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func itoa(i int) string {
	const digits = "0123456789"
	if i < 10 {
		return digits[i : i+1]
	}
	return itoa(i/10) + digits[i%10:i%10+1]
}
