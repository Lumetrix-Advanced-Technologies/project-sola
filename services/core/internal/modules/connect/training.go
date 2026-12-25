package connect

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/deid"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Training provenance and consent on AI listing drafts (beta D5; D-746, D-1685, CF-06; closer/training.go has the
// programme). A draft is first-party only when its product's facts are the merchant's own (not imported from a channel
// listing, a channel-led catalog or a supplier offer) and Owletly wrote it itself (its templates or its self-hosted
// model, contracts.WriterProvenance); it is consented when the workspace is opted in as the draft is written.

// signedInPerson reports whether a person signed in as themselves made the request: not an API key, an OAuth or MCP
// client or an agent principal (they are all identity.api_keys rows), and not a call without a caller. Text such a
// caller writes is not Owletly's own (contracts.WriterAPI).
func signedInPerson(ctx context.Context) bool {
	p, ok := httpx.PrincipalFrom(ctx)
	return ok && !p.IsAPIKey() && p.UserID != uuid.Nil
}

// trainingOptIn asks closer whether the workspace is opted in now; false when closer is not installed.
func (s *service) trainingOptIn(ctx context.Context, tenantID uuid.UUID) bool {
	p, err := ports.Get[contracts.TrainingPolicy](s.d.Ports)
	if err != nil {
		return false
	}
	return p.TrainingOptIn(ctx, tenantID)
}

// productAndVariantIDs is the product and its variants (the listing links name either).
func (s *service) productAndVariantIDs(ctx context.Context, tid uuid.UUID, prod contracts.Product) ([]uuid.UUID, error) {
	ids := []uuid.UUID{prod.ID}
	if prod.VariantCount == 0 {
		return ids, nil
	}
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil, err
	}
	vars, err := cat.ListVariants(ctx, tid, prod.ID)
	if err != nil {
		return nil, err
	}
	for _, v := range vars {
		ids = append(ids, v.ID)
	}
	return ids, nil
}

var platformIDRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,40}$`)

// productPlatform is the platform a product's facts were imported from, "" when they are the merchant's own: a supplier
// offer's product carries the attribute "source" (connect's supplier import), a channel listing's product was created
// from it (match_method created) or belongs to a connection whose catalog the channel leads (catalog_source channel).
func productPlatform(ctx context.Context, tx pgx.Tx, prod contracts.Product, productIDs []uuid.UUID) (string, error) {
	if src := strings.ToLower(strings.TrimSpace(prod.Attributes["source"])); src != "" {
		if !platformIDRe.MatchString(src) {
			return contracts.ProvenanceUnknown, nil
		}
		return src, nil
	}
	var platform string
	err := tx.QueryRow(ctx, `SELECT c.platform FROM connect.listing_links l JOIN connect.connections c ON c.id = l.connection_id
		 WHERE l.product_id = ANY($1) AND (l.match_method = $2 OR coalesce(c.settings->>'catalog_source', 'owletly') = 'channel')
		 ORDER BY l.created_at LIMIT 1`, productIDs, MatchCreated).Scan(&platform)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return platform, err
}

// trainingPort implements contracts.ListingTrainingSource.
type trainingPort struct{ s *service }

var _ contracts.ListingTrainingSource = trainingPort{}

// maxTrainingPage bounds one TrainingRecords call.
const maxTrainingPage = 1000

// TrainingRecords returns the workspace's consented first-party listing drafts (rejected and superseded ones left out):
// the target channel, language, status, whether the owner edited it, and the copy (catalog text; e-mails, links, phone
// numbers and codes removed should any appear).
func (p trainingPort) TrainingRecords(ctx context.Context, tenantID uuid.UUID, q contracts.TrainingQuery) ([]contracts.TrainingRecord, error) {
	if q.Limit <= 0 || q.Limit > maxTrainingPage {
		q.Limit = maxTrainingPage
	}
	if !p.s.trainingOptIn(ctx, tenantID) {
		return nil, nil
	}
	var out []contracts.TrainingRecord
	err := p.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, created_at, provenance, training_consent, platform, language, status, edited, provider,
				title, bullets, description, category_hint
			  FROM connect.listing_drafts
			 WHERE training_consent = 'granted' AND provenance = 'owletly' AND status IN ('draft', 'approved', 'published')
			   AND created_at >= $1 AND created_at < $2 AND (created_at, id) > ($3, $4)
			 ORDER BY created_at, id LIMIT $5`, q.Since, q.Until, q.AfterAt, q.AfterID, q.Limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				r                              contracts.TrainingRecord
				platform, lang, status, writer string
				title, description, category   string
				edited                         bool
				rawBullets                     []byte
			)
			if err := rows.Scan(&r.ID, &r.CreatedAt, &r.Provenance, &r.Consent, &platform, &lang, &status, &edited, &writer,
				&title, &rawBullets, &description, &category); err != nil {
				return err
			}
			var bullets []string
			_ = json.Unmarshal(rawBullets, &bullets)
			for i := range bullets {
				bullets[i] = deid.Text(bullets[i])
			}
			if bullets == nil {
				bullets = []string{}
			}
			r.Kind = contracts.TrainingKindListingDraft
			r.Fields = map[string]any{"channel": platform, "language": lang, "status": status, "edited": edited, "writer": writer,
				"title": deid.Text(title), "bullets": bullets, "description": deid.Text(description), "category_hint": deid.Text(category)}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}
