package crm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// store holds crm's SQL. Every method takes the caller's transaction, which
// is always a tenant transaction (db.InTenantTx / InTenantReadTx): RLS scopes
// every statement to that tenant, and tenant_id is written explicitly on
// insert so WITH CHECK holds. All SQL is parameterised.
type store struct{}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // only static, marshal-safe types reach here
	}
	return b
}

// escapeLike escapes LIKE/ILIKE wildcards (backslash is the default escape).
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// ---------------------------------------------------------------------------
// contacts
// ---------------------------------------------------------------------------

const contactCols = `c.id, c.kind, c.name, coalesce(c.phone_e164, ''), coalesce(c.phone_hmac, ''), coalesce(c.email::text, ''),
	c.addresses, coalesce(c.district, ''), c.tags, c.lifecycle, coalesce(c.source_channel, ''), coalesce(c.locale, ''),
	c.marketing_opt_in, c.opted_in_at, c.owner_user_id, c.notes, coalesce(c.avatar_url, ''),
	c.orders_count, c.delivered_count, c.refused_count, c.returned_count, c.cancelled_count, c.ltv_minor, c.currency,
	c.last_order_at, c.first_seen_at, c.risk_score, coalesce(c.risk_decision, ''), c.risk_assessed_at,
	c.merged_into_id, c.archived_at, c.anonymized_at, c.version, c.created_at, c.updated_at, coalesce(c.pepper_version, 0)`

func scanContact(row pgx.Row) (Contact, error) {
	var c Contact
	var addrs []byte
	var riskScore *int
	var riskDecision string
	var riskAt *time.Time
	err := row.Scan(&c.ID, &c.Kind, &c.Name, &c.Phone, &c.phoneHMAC, &c.Email,
		&addrs, &c.District, &c.Tags, &c.Lifecycle, &c.SourceChannel, &c.Locale,
		&c.MarketingOptIn, &c.OptedInAt, &c.OwnerUserID, &c.Notes, &c.AvatarURL,
		&c.Stats.OrdersCount, &c.Stats.DeliveredCount, &c.Stats.RefusedCount, &c.Stats.ReturnedCount, &c.Stats.CancelledCount,
		&c.Stats.LTVMinor, &c.Stats.Currency, &c.Stats.LastOrderAt, &c.FirstSeenAt, &riskScore, &riskDecision, &riskAt,
		&c.MergedIntoID, &c.ArchivedAt, &c.AnonymizedAt, &c.Version, &c.CreatedAt, &c.UpdatedAt, &c.pepperVersion)
	if err != nil {
		return c, err
	}
	c.Stats.Currency = strings.TrimSpace(c.Stats.Currency)
	c.Stats.fillRate()
	if err := json.Unmarshal(addrs, &c.Addresses); err != nil {
		return c, err
	}
	if c.Addresses == nil {
		c.Addresses = []ContactAddress{}
	}
	if c.Tags == nil {
		c.Tags = []string{}
	}
	if riskScore != nil && riskAt != nil {
		c.Risk = &Risk{Score: *riskScore, Decision: riskDecision, AssessedAt: *riskAt}
	}
	return c, nil
}

func collectContacts(rows pgx.Rows, err error) ([]Contact, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Contact{}
	for rows.Next() {
		c, err := scanContact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func lockClause(forUpdate bool) string {
	if forUpdate {
		return " FOR UPDATE"
	}
	return ""
}

func (store) contactByID(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Contact, error) {
	c, err := scanContact(tx.QueryRow(ctx, `SELECT `+contactCols+` FROM crm.contacts c WHERE c.id = $1`+lockClause(forUpdate), id))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, errContactNotFound.WithMessage("contact %s not found", id)
	}
	return c, err
}

func (store) contactByPhone(ctx context.Context, tx pgx.Tx, e164 string, forUpdate bool) (Contact, error) {
	c, err := scanContact(tx.QueryRow(ctx, `SELECT `+contactCols+` FROM crm.contacts c WHERE c.phone_e164 = $1`+lockClause(forUpdate), e164))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, errContactNotFound
	}
	return c, err
}

// contactByHMAC returns the live contact with phone_hmac (most recent
// first). Erased contacts keep their phone_hmac (shield continuity) but are
// never matched: linking new orders to them would re-identify the subject.
func (store) contactByHMAC(ctx context.Context, tx pgx.Tx, hmac string) (Contact, error) {
	c, err := scanContact(tx.QueryRow(ctx, `SELECT `+contactCols+` FROM crm.contacts c
		WHERE c.phone_hmac = $1 AND c.merged_into_id IS NULL AND c.anonymized_at IS NULL ORDER BY c.created_at DESC LIMIT 1`, hmac))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, errContactNotFound
	}
	return c, err
}

// resolveContactID follows merged_into_id pointers to the surviving contact.
func (store) resolveContactID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (uuid.UUID, error) {
	cur := id
	for i := 0; i < maxMergeChain; i++ {
		var next *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT merged_into_id FROM crm.contacts WHERE id = $1`, cur).Scan(&next)
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, errContactNotFound.WithMessage("contact %s not found", id)
		}
		if err != nil {
			return uuid.Nil, err
		}
		if next == nil {
			return cur, nil
		}
		cur = *next
	}
	return cur, nil
}

// insertContact inserts c; when c has a phone that another contact already
// holds, nothing is inserted and inserted=false (ON CONFLICT DO NOTHING keeps
// an enclosing transaction usable — port calls may join the caller's tx).
func (store) insertContact(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c Contact) (bool, error) {
	var pv any
	if c.phoneHMAC != "" {
		pv = c.pepperVersion
	}
	tag, err := tx.Exec(ctx, `INSERT INTO crm.contacts (id, tenant_id, kind, name, phone_e164, phone_hmac, pepper_version, email,
			addresses, district, tags, lifecycle, source_channel, locale, marketing_opt_in, opted_in_at, owner_user_id, notes,
			avatar_url, currency, first_seen_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$22)
		ON CONFLICT (tenant_id, phone_e164) WHERE phone_e164 IS NOT NULL DO NOTHING`,
		c.ID, tenantID, c.Kind, c.Name, nullStr(c.Phone), nullStr(c.phoneHMAC), pv, nullStr(c.Email),
		mustJSON(c.Addresses), nullStr(c.District), c.Tags, c.Lifecycle, nullStr(c.SourceChannel), nullStr(c.Locale),
		c.MarketingOptIn, c.OptedInAt, c.OwnerUserID, c.Notes, nullStr(c.AvatarURL), c.Stats.Currency, c.FirstSeenAt, c.CreatedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// updateContact writes every user-editable field of c. bumpVersion is false
// for system writes (event consumers) so a user's PATCH with a version does
// not conflict with background stats/tag updates it did not see.
func (store) updateContact(ctx context.Context, tx pgx.Tx, c Contact, now time.Time, bumpVersion bool) (int, error) {
	var pv any
	if c.phoneHMAC != "" {
		pv = c.pepperVersion
	}
	bump := 0
	if bumpVersion {
		bump = 1
	}
	var v int
	err := tx.QueryRow(ctx, `UPDATE crm.contacts SET kind=$2, name=$3, phone_e164=$4, phone_hmac=$5, pepper_version=$6, email=$7,
			addresses=$8, district=$9, tags=$10, lifecycle=$11, source_channel=$12, locale=$13, marketing_opt_in=$14,
			opted_in_at=$15, owner_user_id=$16, notes=$17, avatar_url=$18, archived_at=$19, version=version+$20, updated_at=$21
		WHERE id=$1 RETURNING version`,
		c.ID, c.Kind, c.Name, nullStr(c.Phone), nullStr(c.phoneHMAC), pv, nullStr(c.Email),
		mustJSON(c.Addresses), nullStr(c.District), c.Tags, c.Lifecycle, nullStr(c.SourceChannel), nullStr(c.Locale), c.MarketingOptIn,
		c.OptedInAt, c.OwnerUserID, c.Notes, nullStr(c.AvatarURL), c.ArchivedAt, bump, now).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errContactNotFound
	}
	return v, err
}

func (store) setFirstSeen(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE crm.contacts SET first_seen_at = least(first_seen_at, $2) WHERE id=$1`, id, at)
	return err
}

func (store) setRisk(ctx context.Context, tx pgx.Tx, id uuid.UUID, score int, decision string, at time.Time, tags []string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE crm.contacts SET risk_score=$2, risk_decision=$3, risk_assessed_at=$4, tags=$5, updated_at=$6 WHERE id=$1`,
		id, score, nullStr(decision), at, tags, now)
	return err
}

// tombstone turns a merged duplicate into a pointer to the winner: PII that
// now lives on the winner is cleared (phone frees the unique slot).
func (store) tombstone(ctx context.Context, tx pgx.Tx, id, winner uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE crm.contacts SET merged_into_id=$2, archived_at=coalesce(archived_at, $3), phone_e164=NULL,
			email=NULL, addresses='[]', district=NULL, tags='{}', notes='', avatar_url=NULL, marketing_opt_in=false, opted_in_at=NULL,
			orders_count=0, delivered_count=0, refused_count=0, returned_count=0, cancelled_count=0, ltv_minor=0, last_order_at=NULL,
			version=version+1, updated_at=$3
		WHERE id=$1`, id, winner, now)
	return err
}

// anonymize erases a contact's PII (data-subject erasure). phone_hmac and the
// non-identifying stats are kept (security.md §6.5, ADR-0010).
func (store) anonymize(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, now time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE crm.contacts SET name='Erased contact', phone_e164=NULL, email=NULL, addresses='[]', district=NULL,
			tags='{}', notes='', avatar_url=NULL, locale=NULL, marketing_opt_in=false, opted_in_at=NULL, owner_user_id=NULL,
			anonymized_at=coalesce(anonymized_at, $2), archived_at=coalesce(archived_at, $2), version=version+1, updated_at=$2
		WHERE id = ANY($1)`, ids, now); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM crm.channel_identities WHERE contact_id = ANY($1)`, ids); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE crm.activities SET subject='[erased]', body='', updated_at=$2 WHERE contact_id = ANY($1)`, ids, now); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE crm.deals SET title='[erased]', notes='', source='{}', updated_at=$2 WHERE contact_id = ANY($1)`, ids, now); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE crm.timeline_events SET summary='[erased]', data='{}' WHERE contact_id = ANY($1)`, ids)
	return err
}

// mergedInto lists tombstones pointing (directly) at id.
func (store) mergedInto(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM crm.contacts WHERE merged_into_id = $1`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// repoint moves every child row of the duplicates to the winner.
func (store) repoint(ctx context.Context, tx pgx.Tx, dups []uuid.UUID, winner uuid.UUID, now time.Time) (map[string]int64, error) {
	out := map[string]int64{}
	for _, q := range []struct {
		name, sql string
		touch     bool
	}{
		{"identities", `UPDATE crm.channel_identities SET contact_id=$2, updated_at=$3 WHERE contact_id = ANY($1)`, true},
		{"deals", `UPDATE crm.deals SET contact_id=$2, updated_at=$3 WHERE contact_id = ANY($1)`, true},
		{"activities", `UPDATE crm.activities SET contact_id=$2, updated_at=$3 WHERE contact_id = ANY($1)`, true},
		{"timeline", `UPDATE crm.timeline_events SET contact_id=$2 WHERE contact_id = ANY($1)`, false},
		{"order_facts", `UPDATE crm.order_facts SET contact_id=$2, updated_at=$3 WHERE contact_id = ANY($1)`, true},
	} {
		args := []any{dups, winner}
		if q.touch {
			args = append(args, now)
		}
		tag, err := tx.Exec(ctx, q.sql, args...)
		if err != nil {
			return nil, err
		}
		out[q.name] = tag.RowsAffected()
	}
	return out, nil
}

// contactFilter narrows GET /contacts.
type contactFilter struct {
	Q               string
	Tags            []string // all must match
	Lifecycle       Lifecycle
	Kind            Kind
	OwnerID         *uuid.UUID
	Channel         string
	IncludeArchived bool
}

type contactCursor struct {
	CreatedAt time.Time `json:"c"`
	ID        uuid.UUID `json:"i"`
}

func phoneDigits(q string) (string, bool) {
	var b strings.Builder
	for _, r := range q {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= '০' && r <= '৯':
			b.WriteRune('0' + (r - '০'))
		case r == ' ' || r == '-' || r == '+' || r == '(' || r == ')':
		default:
			return "", false
		}
	}
	return b.String(), b.Len() >= 4
}

// searchConds builds the WHERE conditions for a contact filter (constant SQL,
// values as parameters).
func searchConds(f contactFilter, a *sqlArgs) []string {
	conds := []string{"c.merged_into_id IS NULL"}
	if !f.IncludeArchived {
		conds = append(conds, "c.archived_at IS NULL")
	}
	if q := strings.TrimSpace(f.Q); q != "" {
		if e164, err := contracts.NormalizePhone(q); err == nil {
			conds = append(conds, "c.phone_e164 = "+a.add(e164))
		} else if d, ok := phoneDigits(q); ok {
			if strings.HasPrefix(d, "880") {
				d = d[3:]
			}
			d = strings.TrimPrefix(d, "0")
			conds = append(conds, "c.phone_e164 LIKE "+a.add("%"+d+"%"))
		} else {
			pat := a.add("%" + escapeLike(q) + "%")
			tag := a.add(strings.ToLower(strings.Join(strings.Fields(q), "-")))
			conds = append(conds, "(c.name ILIKE "+pat+" OR c.email::text ILIKE "+pat+" OR "+tag+" = ANY(c.tags))")
		}
	}
	if len(f.Tags) > 0 {
		conds = append(conds, "c.tags @> "+a.add(f.Tags)+"::text[]")
	}
	if f.Lifecycle != "" {
		conds = append(conds, "c.lifecycle = "+a.add(string(f.Lifecycle)))
	}
	if f.Kind != "" {
		conds = append(conds, "c.kind = "+a.add(string(f.Kind)))
	}
	if f.OwnerID != nil {
		conds = append(conds, "c.owner_user_id = "+a.add(*f.OwnerID))
	}
	if f.Channel != "" {
		conds = append(conds, "EXISTS (SELECT 1 FROM crm.channel_identities ci WHERE ci.contact_id = c.id AND ci.channel = "+a.add(f.Channel)+")")
	}
	return conds
}

func (store) listContacts(ctx context.Context, tx pgx.Tx, conds []string, a *sqlArgs, after *contactCursor, limit int) ([]Contact, error) {
	if after != nil {
		conds = append(conds, "(c.created_at, c.id) < ("+a.add(after.CreatedAt)+"::timestamptz, "+a.add(after.ID)+"::uuid)")
	}
	q := `SELECT ` + contactCols + ` FROM crm.contacts c WHERE ` + strings.Join(conds, " AND ") +
		` ORDER BY c.created_at DESC, c.id DESC LIMIT ` + a.add(limit)
	return collectContacts(tx.Query(ctx, q, a.args...))
}

func (store) countContacts(ctx context.Context, tx pgx.Tx, where string, a *sqlArgs) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM crm.contacts c WHERE `+where, a.args...).Scan(&n)
	return n, err
}

// TagCount is one row of GET /tags.
type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

func (store) tagCounts(ctx context.Context, tx pgx.Tx, limit int) ([]TagCount, error) {
	rows, err := tx.Query(ctx, `SELECT t, count(*) FROM crm.contacts c, unnest(c.tags) AS t
		WHERE c.merged_into_id IS NULL AND c.archived_at IS NULL GROUP BY t ORDER BY count(*) DESC, t LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TagCount{}
	for rows.Next() {
		var tc TagCount
		if err := rows.Scan(&tc.Tag, &tc.Count); err != nil {
			return nil, err
		}
		out = append(out, tc)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// channel identities
// ---------------------------------------------------------------------------

const identityCols = `id, contact_id, channel, external_id, account_id, profile, last_seen_at, created_at, updated_at`

func scanIdentity(row pgx.Row) (Identity, error) {
	var x Identity
	var prof []byte
	err := row.Scan(&x.ID, &x.ContactID, &x.Channel, &x.ExternalID, &x.AccountID, &prof, &x.LastSeenAt, &x.CreatedAt, &x.UpdatedAt)
	if err != nil {
		return x, err
	}
	return x, json.Unmarshal(prof, &x.Profile)
}

func (store) identitiesOf(ctx context.Context, tx pgx.Tx, contactIDs ...uuid.UUID) ([]Identity, error) {
	rows, err := tx.Query(ctx, `SELECT `+identityCols+` FROM crm.channel_identities WHERE contact_id = ANY($1) ORDER BY created_at, id`, contactIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Identity{}
	for rows.Next() {
		x, err := scanIdentity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (store) identityByExternal(ctx context.Context, tx pgx.Tx, ch contracts.Channel, ext string, forUpdate bool) (Identity, error) {
	x, err := scanIdentity(tx.QueryRow(ctx, `SELECT `+identityCols+` FROM crm.channel_identities WHERE channel=$1 AND external_id=$2`+lockClause(forUpdate), ch, ext))
	if errors.Is(err, pgx.ErrNoRows) {
		return x, apperr.NotFound("channel identity", nil)
	}
	return x, err
}

func (store) identityByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Identity, error) {
	x, err := scanIdentity(tx.QueryRow(ctx, `SELECT `+identityCols+` FROM crm.channel_identities WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return x, apperr.NotFound("channel identity", id)
	}
	return x, err
}

// insertIdentity inserts x unless (channel, external_id) exists (inserted=false).
func (store) insertIdentity(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, x Identity) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO crm.channel_identities (id, tenant_id, contact_id, channel, external_id, account_id, profile,
			last_seen_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$9) ON CONFLICT (tenant_id, channel, external_id) DO NOTHING`,
		x.ID, tenantID, x.ContactID, x.Channel, x.ExternalID, x.AccountID, mustJSON(x.Profile), x.LastSeenAt, x.CreatedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (store) updateIdentity(ctx context.Context, tx pgx.Tx, x Identity, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE crm.channel_identities SET contact_id=$2, account_id=$3, profile=$4, last_seen_at=$5, updated_at=$6 WHERE id=$1`,
		x.ID, x.ContactID, x.AccountID, mustJSON(x.Profile), x.LastSeenAt, now)
	return err
}

func (store) deleteIdentity(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM crm.channel_identities WHERE id=$1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return apperr.NotFound("channel identity", id)
	}
	return err
}

// lockKey serialises concurrent work on one natural key inside a tenant
// transaction (released at commit/rollback).
func (store) lockKey(ctx context.Context, tx pgx.Tx, key string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key)
	return err
}
