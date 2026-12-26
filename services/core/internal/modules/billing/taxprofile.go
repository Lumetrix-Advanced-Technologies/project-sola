package billing

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// A workspace's tax profile is the buyer side of Owletly's subscription invoices: legal name, address and
// registration id (BIN in Bangladesh, ABN in Australia, a tax id elsewhere) and the declarations the tax decision
// relies on (business or consumer, VAT withholding entity, Australian establishment). They are the customer's own
// statements, kept as tax evidence on every invoice snapshot; the owner edits them, an operator may record a
// review. Changes apply to invoices issued afterwards only.

// TaxProfile is billing.tax_profiles.
type TaxProfile struct {
	LegalName      string         `json:"legal_name"`
	Address        string         `json:"address"`
	TaxID          string         `json:"tax_id"`
	BusinessStatus BusinessStatus `json:"business_status"` // unknown | business | consumer
	// WithholdingEntity (Bangladesh): the workspace deducts VAT at source (VDS) — any limited company, or turnover of
	// Tk 10 crore or more (VAT & SD Act 2012 s.2(21)). It then pays invoices net of VAT plus a Mushak-6.6 certificate.
	WithholdingEntity bool `json:"withholding_entity"`
	// AustralianEstablishment (outside Australia): the subscription is used by, or provided to, an entity in
	// Australia (a branch, a subsidiary's staff) — s.38-190(3); the export treatment then does not apply.
	AustralianEstablishment bool       `json:"australian_establishment"`
	DeclaredAt              *time.Time `json:"declared_at,omitempty"`
	OperatorReviewedAt      *time.Time `json:"operator_reviewed_at,omitempty"`
	OperatorReviewedBy      string     `json:"operator_reviewed_by,omitempty" ts:"-"`
	OperatorNote            string     `json:"operator_note,omitempty"`
	UpdatedAt               *time.Time `json:"updated_at,omitempty"`
	// WithholdingReview is the operator's review of the withholding declaration (withholding.go, P2-07): "" (waiting),
	// approved (invoices net of VAT) or rejected. Cleared when the declaration or the BIN changes.
	WithholdingReview     string     `json:"withholding_review" ts:"-"`
	WithholdingReviewedAt *time.Time `json:"withholding_reviewed_at,omitempty" ts:"-"`
	WithholdingReviewedBy string     `json:"withholding_reviewed_by,omitempty" ts:"-"`
	WithholdingReviewNote string     `json:"withholding_review_note,omitempty" ts:"-"`
}

// TaxProfileInput is PUT /v1/billing/tax-profile (and the checkout's optional tax_profile).
type TaxProfileInput struct {
	LegalName               *string         `json:"legal_name"`
	Address                 *string         `json:"address"`
	TaxID                   *string         `json:"tax_id"`
	BusinessStatus          *BusinessStatus `json:"business_status"`
	WithholdingEntity       *bool           `json:"withholding_entity"`
	AustralianEstablishment *bool           `json:"australian_establishment"`
}

func (in TaxProfileInput) empty() bool {
	return in.LegalName == nil && in.Address == nil && in.TaxID == nil && in.BusinessStatus == nil &&
		in.WithholdingEntity == nil && in.AustralianEstablishment == nil
}

// apply merges the input into p and validates it.
func (in TaxProfileInput) apply(p TaxProfile) (TaxProfile, error) {
	var fes []apperr.FieldError
	str := func(dst *string, v *string, field string, maxLen int) {
		if v == nil {
			return
		}
		x := strings.TrimSpace(*v)
		if len(x) > maxLen {
			fes = append(fes, apperr.Field(field, "too_long", "at most "+strconv.Itoa(maxLen)+" characters"))
			return
		}
		*dst = x
	}
	str(&p.LegalName, in.LegalName, "legal_name", 200)
	str(&p.Address, in.Address, "address", 500)
	str(&p.TaxID, in.TaxID, "tax_id", 60)
	if in.BusinessStatus != nil {
		switch v := strings.TrimSpace(*in.BusinessStatus); v {
		case StatusBusiness, StatusConsumer, StatusUnknownBuyer:
			p.BusinessStatus = v
		default:
			fes = append(fes, apperr.Field("business_status", "invalid", "business | consumer | unknown"))
		}
	}
	if in.WithholdingEntity != nil {
		p.WithholdingEntity = *in.WithholdingEntity
	}
	if in.AustralianEstablishment != nil {
		p.AustralianEstablishment = *in.AustralianEstablishment
	}
	if p.TaxID != "" && !taxIDRe(p.TaxID) {
		fes = append(fes, apperr.Field("tax_id", "invalid", "letters, digits, spaces, '-', '/' and '.' only"))
	}
	if len(fes) > 0 {
		return p, apperr.Invalid("invalid tax profile", fes...)
	}
	return p, nil
}

// taxIDRe validates loosely (BIN / ABN formats are not confirmed: never reject on format alone beyond junk).
func taxIDRe(s string) bool {
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r == ' ', r == '-', r == '/', r == '.':
		default:
			return false
		}
	}
	return true
}

const taxProfileCols = `legal_name, address, tax_id, business_status, withholding_entity, australian_establishment, declared_at,
	operator_reviewed_at, coalesce(operator_reviewed_by, ''), coalesce(operator_note, ''), updated_at,
	withholding_review, withholding_reviewed_at, withholding_reviewed_by, withholding_review_note`

// taxProfile loads the tenant's profile (a zero profile with status unknown when it has none).
func (store) taxProfile(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, lock bool) (TaxProfile, bool, error) {
	q := `SELECT ` + taxProfileCols + ` FROM billing.tax_profiles WHERE tenant_id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	var p TaxProfile
	var updated time.Time
	err := tx.QueryRow(ctx, q, tenantID).Scan(&p.LegalName, &p.Address, &p.TaxID, &p.BusinessStatus, &p.WithholdingEntity,
		&p.AustralianEstablishment, &p.DeclaredAt, &p.OperatorReviewedAt, &p.OperatorReviewedBy, &p.OperatorNote, &updated,
		&p.WithholdingReview, &p.WithholdingReviewedAt, &p.WithholdingReviewedBy, &p.WithholdingReviewNote)
	if errors.Is(err, pgx.ErrNoRows) {
		return TaxProfile{BusinessStatus: StatusUnknownBuyer}, false, nil
	}
	if err != nil {
		return TaxProfile{}, false, err
	}
	p.UpdatedAt = &updated
	return p, true, nil
}

// saveTaxProfile upserts the profile.
func (store) saveTaxProfile(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p TaxProfile, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO billing.tax_profiles (id, tenant_id, legal_name, address, tax_id, business_status,
		withholding_entity, australian_establishment, declared_at, operator_reviewed_at, operator_reviewed_by, operator_note,
		version, created_at, updated_at, withholding_review, withholding_reviewed_at, withholding_reviewed_by, withholding_review_note)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,1,$13,$13,$14,$15,$16,$17)
		ON CONFLICT (tenant_id) DO UPDATE SET legal_name=EXCLUDED.legal_name, address=EXCLUDED.address, tax_id=EXCLUDED.tax_id,
		business_status=EXCLUDED.business_status, withholding_entity=EXCLUDED.withholding_entity,
		australian_establishment=EXCLUDED.australian_establishment, declared_at=EXCLUDED.declared_at,
		operator_reviewed_at=EXCLUDED.operator_reviewed_at, operator_reviewed_by=EXCLUDED.operator_reviewed_by,
		operator_note=EXCLUDED.operator_note, version=billing.tax_profiles.version + 1, updated_at=EXCLUDED.updated_at,
		withholding_review=EXCLUDED.withholding_review, withholding_reviewed_at=EXCLUDED.withholding_reviewed_at,
		withholding_reviewed_by=EXCLUDED.withholding_reviewed_by, withholding_review_note=EXCLUDED.withholding_review_note`,
		ids.New(), tenantID, p.LegalName, p.Address, p.TaxID, orStr(p.BusinessStatus, StatusUnknownBuyer), p.WithholdingEntity,
		p.AustralianEstablishment, p.DeclaredAt, p.OperatorReviewedAt, nullStr(p.OperatorReviewedBy), nullStr(p.OperatorNote), now,
		p.WithholdingReview, p.WithholdingReviewedAt, truncate(p.WithholdingReviewedBy, 200), truncate(p.WithholdingReviewNote, 500))
	return err
}

// TaxProfileView is GET /v1/billing/tax-profile: the profile plus what the workspace's market asks for.
type TaxProfileView struct {
	TaxProfile
	Country string `json:"country"`
	// IDLabel is the registration id's name in the workspace's country (BIN, ABN, Tax ID).
	IDLabel string `json:"id_label"`
	// Asks lists the declarations that matter for this workspace (withholding_entity in Bangladesh;
	// business_status and australian_establishment for customers of the international rail outside Australia).
	Asks []string `json:"asks"`
	// Complete: everything the next invoice's tax decision and tax invoice need is given.
	Complete bool     `json:"complete"`
	Missing  []string `json:"missing"`
	Notes    []string `json:"notes"`
}

// profileView builds the view for a workspace in country. wallets are the usable wallets of the Bangladesh rail
// (usableWallets): the withholding note names only those, like the collection notice (BUG-0993); nil words "bKash".
func profileView(p TaxProfile, country string, wallets []string) TaxProfileView {
	cc := strings.ToUpper(country)
	v := TaxProfileView{TaxProfile: p, Country: cc, IDLabel: orStr(taxpack.For(cc).Registration.IDLabel, "Tax ID"),
		Asks: []string{"legal_name", "address", "tax_id"}, Missing: []string{}, Notes: []string{}}
	switch {
	case cc == countrypack.CodeBD:
		v.Asks = append(v.Asks, "withholding_entity")
		v.Notes = append(v.Notes,
			"Your BIN, legal name and address appear on Owletly's Mushak-6.3 tax invoice; you need them on the invoice to claim input VAT credit, and they are required above Tk 25,000.",
			"If your company withholds VAT at source (any limited company, or turnover of Tk 10 crore or more), declare it with your BIN: once Owletly has checked it you pay invoices net of VAT by "+
				walletList(wallets, false)+" and record each invoice's Mushak-6.6 certificate within 30 days of paying.")
		if p.WithholdingEntity && p.WithholdingReview == "" {
			v.Notes = append(v.Notes, "Your VAT withholding declaration waits for Owletly's check of your BIN; until then invoices carry the full VAT.")
		}
		if p.WithholdingEntity && p.WithholdingReview == WithholdingRejected {
			v.Notes = append(v.Notes, "Owletly could not accept your VAT withholding declaration ("+orStr(p.WithholdingReviewNote, "contact support")+"); invoices carry the full VAT.")
		}
	case cc != "AU":
		v.Asks = append(v.Asks, "business_status", "australian_establishment")
		v.Notes = append(v.Notes,
			"Owletly's international subscriptions are invoiced by the Owletly team's Australian entity. Business customers outside Australia whose subscription is not used by an entity in Australia are invoiced GST-free (export); otherwise Australian GST applies.",
			"Owletly does not calculate VAT or GST of your own country: as a business you usually account for it yourself (reverse charge). Check with your adviser.")
	default:
		v.Notes = append(v.Notes, "Your ABN or business name appears on Owletly's tax invoice (required on invoices of A$1,000 or more).")
	}
	for _, a := range v.Asks {
		switch a {
		case "legal_name":
			if p.LegalName == "" {
				v.Missing = append(v.Missing, a)
			}
		case "address":
			if p.Address == "" && cc == countrypack.CodeBD {
				v.Missing = append(v.Missing, a)
			}
		case "tax_id":
			if p.TaxID == "" {
				v.Missing = append(v.Missing, a)
			}
		case "business_status":
			if p.BusinessStatus == "" || p.BusinessStatus == StatusUnknownBuyer {
				v.Missing = append(v.Missing, a)
			}
		}
	}
	v.Complete = len(v.Missing) == 0
	return v
}

// getTaxProfile is GET /v1/billing/tax-profile.
func (s *service) getTaxProfile(ctx context.Context, tenantID uuid.UUID) (TaxProfileView, error) {
	return s.taxProfileView(ctx, tenantID, nil)
}

// taxProfileView builds GET /v1/billing/tax-profile. wallets, when not nil, are the usable wallets of the Bangladesh
// rail the caller holds already (viewOf); nil looks them up for a Bangladeshi workspace.
func (s *service) taxProfileView(ctx context.Context, tenantID uuid.UUID, wallets []string) (TaxProfileView, error) {
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return TaxProfileView{}, err
	}
	var p TaxProfile
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		p, _, err = s.st.taxProfile(ctx, tx, tenantID, false)
		return err
	})
	if err != nil {
		return TaxProfileView{}, err
	}
	if wallets == nil {
		if wallets, err = s.usableWallets(ctx, tenantID, prof.Pack.Country); err != nil {
			return TaxProfileView{}, err
		}
	}
	return profileView(p, prof.Pack.Country, wallets), nil
}

// usableWallets lists the wallets of the Bangladesh rail that can take a payment for the workspace now (the list
// viewOf gives collectionNotice; an ops kill flag such as billing.provider.nagad removes one). Nil outside Bangladesh.
func (s *service) usableWallets(ctx context.Context, tenantID uuid.UUID, country string) ([]string, error) {
	if !strings.EqualFold(country, countrypack.CodeBD) {
		return nil, nil
	}
	cfg, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, p := range s.payProviders(ctx, cfg, tenantID, countrypack.RailBkash) {
		if p.Usable {
			out = append(out, p.Name)
		}
	}
	return out, nil
}

// putTaxProfile is PUT /v1/billing/tax-profile (owner): merges the input, audited. A declaration change clears an
// operator review (it reviewed other facts).
func (s *service) putTaxProfile(ctx context.Context, tenantID uuid.UUID, in TaxProfileInput) (TaxProfileView, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return TaxProfileView{}, err
	}
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return TaxProfileView{}, err
	}
	var out TaxProfile
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, _, err := s.st.taxProfile(ctx, tx, tenantID, true)
		if err != nil {
			return err
		}
		next, err := in.apply(cur)
		if err != nil {
			return err
		}
		now := s.now()
		if next.BusinessStatus != cur.BusinessStatus || next.AustralianEstablishment != cur.AustralianEstablishment {
			next.OperatorReviewedAt, next.OperatorReviewedBy, next.OperatorNote = nil, "", ""
		}
		// P2-07: a withholding declaration needs the BIN; changing it (or the BIN) waits for a new operator review
		if err := checkWithholdingDeclaration(prof.Pack.Country, &cur, &next); err != nil {
			return err
		}
		next.DeclaredAt = &now
		if err := s.st.saveTaxProfile(ctx, tx, tenantID, next, now); err != nil {
			return err
		}
		out = next
		tid := tenantID
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tid, Action: "billing.tax_profile.updated", Resource: "billing.tax_profile",
			ResourceID: tenantID.String(), Before: cur, After: next})
	})
	if err != nil {
		return TaxProfileView{}, err
	}
	wallets, err := s.usableWallets(ctx, tenantID, prof.Pack.Country)
	if err != nil {
		return TaxProfileView{}, err
	}
	return profileView(out, prof.Pack.Country, wallets), nil
}

// reviewTaxProfile is ops action billing.review_tax_profile: records an operator's review of the customer's
// declarations (e.g. a consumer abroad allowed to subscribe, or export evidence checked).
func (s *service) reviewTaxProfile(ctx context.Context, tenantID uuid.UUID, note string, clear bool) (TaxProfile, error) {
	var out TaxProfile
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, _, err := s.st.taxProfile(ctx, tx, tenantID, true)
		if err != nil {
			return err
		}
		next := cur
		now := s.now()
		if clear {
			next.OperatorReviewedAt, next.OperatorReviewedBy, next.OperatorNote = nil, "", ""
		} else {
			next.OperatorReviewedAt, next.OperatorReviewedBy, next.OperatorNote = &now, audit.ActorFrom(ctx).String(), strings.TrimSpace(note)
		}
		if err := s.st.saveTaxProfile(ctx, tx, tenantID, next, now); err != nil {
			return err
		}
		out = next
		tid := tenantID
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tid, Action: "billing.tax_profile.reviewed", Resource: "billing.tax_profile",
			ResourceID: tenantID.String(), Before: cur, After: next})
	})
	return out, err
}
