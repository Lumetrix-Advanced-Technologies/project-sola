package connect

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// The AI listing writer (ADR-0025 §5): one owletly product → channel-specific drafts (title, bullets, description,
// category hint, attributes) per selected connection and language (English, Bangla), from owletly-brain
// (POST /v1/listing/write; deterministic when no LLM is configured, facts-only guardrail) or owletly-core's own
// deterministic writer when brain is unreachable. The owner edits and approves a draft; publishing goes through
// connect's publish path (Publish → publishOne), which asks listingWriter() for the copy: the approved draft of that
// listing is applied, otherwise the product's own title and description are published unchanged. Platform data is
// used only to serve that merchant at inference time and never to train models (Shopify API terms 2026-02-27).

// ListingWriter drafts a channel listing from owletly's product data (called by publishOne before UpsertListing).
type ListingWriter interface {
	Draft(ctx context.Context, tenantID uuid.UUID, platform string, in commerce.ListingInput) (commerce.ListingInput, error)
}

func (s *service) listingWriter() ListingWriter { return approvedDraftWriter{s: s} }

// DraftStatus is one of the draft statuses below.
type DraftStatus = string

// Draft statuses.
const (
	draftDraft      DraftStatus = "draft"
	draftApproved   DraftStatus = "approved"
	draftPublished  DraftStatus = "published"
	draftRejected   DraftStatus = "rejected"
	draftSuperseded DraftStatus = "superseded"
)

// ListingDraft is one stored draft.
type ListingDraft struct {
	ID             uuid.UUID         `json:"id"`
	ConnectionID   uuid.UUID         `json:"connection_id"`
	Platform       string            `json:"platform"`
	ProductID      uuid.UUID         `json:"product_id"`
	Language       string            `json:"language" ts:"'bn' | 'en'"` // en | bn
	Status         DraftStatus       `json:"status"`                    // draft | approved | published | rejected | superseded
	Title          string            `json:"title"`
	Bullets        []string          `json:"bullets"`
	Description    string            `json:"description"`
	CategoryHint   string            `json:"category_hint"`
	Attributes     map[string]string `json:"attributes"`
	Warnings       []string          `json:"warnings"`
	Provider       string            `json:"provider"`
	Model          string            `json:"model,omitempty"`
	FallbackReason string            `json:"fallback_reason,omitempty"`
	Edited         bool              `json:"edited"`
	Stale          bool              `json:"stale"` // the product's facts changed since the draft was written
	Limits         brain.Limits      `json:"limits"`
	CreatedBy      string            `json:"created_by"`
	ApprovedBy     string            `json:"approved_by,omitempty"`
	ApprovedAt     *time.Time        `json:"approved_at,omitempty"`
	PublishedAt    *time.Time        `json:"published_at,omitempty"`
	PublishError   string            `json:"publish_error,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
	Version        int               `json:"version"`

	sourceHash string
	// training provenance and consent (beta D5, training.go), written once with the draft
	provenance, trainingConsent string
}

// GenerateInput is POST /listing-drafts/generate.
type GenerateInput struct {
	ProductIDs    []uuid.UUID `json:"product_ids" ts:"!"`
	ConnectionIDs []uuid.UUID `json:"connection_ids" ts:"!"`
	Languages     []string    `json:"languages" ts:"('bn' | 'en')[]"`               // default ["en", "bn"]
	Tone          string      `json:"tone" ts:"'friendly' | 'neutral' | 'premium'"` // neutral | friendly | premium
	// Async runs the generation as a listing job even for one product (several products, or a writer with an
	// LLM, always do; listing_jobs.go).
	Async bool `json:"async,omitempty"`
}

// DraftPatch is PATCH /listing-drafts/{id} (absent fields unchanged).
type DraftPatch struct {
	Title        *string   `json:"title"`
	Bullets      *[]string `json:"bullets"`
	Description  *string   `json:"description"`
	CategoryHint *string   `json:"category_hint"`
	// Attributes replaces the draft's per-channel attributes (run 4, 2026-12-05; keys are the channel's own names,
	// at most 30; an empty value drops a key). On publish they fill only the attributes the owner has not set in the
	// listing's channel details (PUT /connections/{id}/listings/{product_id}): the owner's values always win (D-836).
	Attributes *map[string]string `json:"attributes"`
	Version    *int               `json:"version"`
}

var draftAttrKeyRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_ .-]{0,60}$`)

// cleanDraftAttributes validates a draft's attributes patch.
func cleanDraftAttributes(in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	var fes []apperr.FieldError
	for k, v := range in {
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch {
		case !draftAttrKeyRe.MatchString(k):
			fes = append(fes, apperr.Field("attributes", "invalid", "attribute names are 1 to 61 letters, digits, spaces, . _ -"))
		case utf8.RuneCountInString(v) > 500:
			fes = append(fes, apperr.Field("attributes."+k, "length", "at most 500 characters"))
		case v != "":
			out[k] = v
		}
	}
	if len(out) > 30 {
		fes = append(fes, apperr.Field("attributes", "too_many", "at most 30 attributes"))
	}
	if len(fes) > 0 {
		return nil, apperr.Invalid("invalid attributes", fes...)
	}
	return out, nil
}

const draftCols = `id, connection_id, platform, product_id, language, status, title, bullets, description, category_hint, attributes,
	warnings, provider, model, fallback_reason, edited, created_by, approved_by, approved_at, published_at, publish_error,
	created_at, updated_at, version, source_hash`

func scanDraft(row pgx.Row) (ListingDraft, error) {
	var d ListingDraft
	var bullets, attrs, warns []byte
	err := row.Scan(&d.ID, &d.ConnectionID, &d.Platform, &d.ProductID, &d.Language, &d.Status, &d.Title, &bullets, &d.Description,
		&d.CategoryHint, &attrs, &warns, &d.Provider, &d.Model, &d.FallbackReason, &d.Edited, &d.CreatedBy, &d.ApprovedBy, &d.ApprovedAt,
		&d.PublishedAt, &d.PublishError, &d.CreatedAt, &d.UpdatedAt, &d.Version, &d.sourceHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, apperr.NotFound("listing draft", nil)
	}
	if err != nil {
		return d, err
	}
	_ = json.Unmarshal(bullets, &d.Bullets)
	_ = json.Unmarshal(attrs, &d.Attributes)
	_ = json.Unmarshal(warns, &d.Warnings)
	if d.Bullets == nil {
		d.Bullets = []string{}
	}
	if d.Attributes == nil {
		d.Attributes = map[string]string{}
	}
	if d.Warnings == nil {
		d.Warnings = []string{}
	}
	d.Limits, _ = brain.ChannelLimits(d.Platform)
	return d, nil
}

func getDraft(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (ListingDraft, error) {
	q := `SELECT ` + draftCols + ` FROM connect.listing_drafts WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanDraft(tx.QueryRow(ctx, q, id))
}

// --- facts ------------------------------------------------------------------------------------------------------------

// productFacts loads the template product and its variants as the writer's facts (no prices, no stock: the channel's
// own fields carry those) and a fingerprint of them (Stale).
func (s *service) productFacts(ctx context.Context, tid, productID uuid.UUID) (contracts.Product, brain.ListingProduct, string, error) {
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return contracts.Product{}, brain.ListingProduct{}, "", err
	}
	p, err := cat.GetProduct(ctx, tid, productID)
	if err != nil {
		return p, brain.ListingProduct{}, "", err
	}
	if p.ParentID != nil {
		if p, err = cat.GetProduct(ctx, tid, *p.ParentID); err != nil {
			return p, brain.ListingProduct{}, "", err
		}
	}
	facts := brain.ListingProduct{Name: p.Name, NameBN: p.NameBN, Description: p.Description, SKU: p.SKU, Category: p.Category,
		Attributes: map[string]string{}}
	for k, v := range p.Attributes {
		switch strings.ToLower(k) {
		case "brand":
			facts.Brand = v
		case "supplier_offer", "source":
		default:
			facts.Attributes[k] = v
		}
	}
	if p.VariantCount > 0 {
		vars, err := cat.ListVariants(ctx, tid, p.ID)
		if err != nil {
			return p, facts, "", err
		}
		for _, v := range vars {
			facts.Variants = append(facts.Variants, brain.ListingVariant{Label: variantLabel(v), Attributes: v.Attributes})
		}
	}
	b, _ := json.Marshal(facts)
	sum := sha256.Sum256(b)
	return p, facts, hex.EncodeToString(sum[:8]), nil
}

func (s *service) writer() brain.ListingWriter {
	if s.d.Integr != nil {
		if w, ok := s.d.Integr.Brain().(brain.ListingWriter); ok {
			return w
		}
	}
	return localWriter{}
}

type localWriter struct{}

func (localWriter) WriteListings(_ context.Context, req brain.ListingRequest) (brain.ListingResult, error) {
	res := brain.LocalListings(req)
	res.FallbackReason = "brain_client_without_listing_writer"
	return res, nil
}

// --- service ------------------------------------------------------------------------------------------------------------

func (s *service) listingAIOn(ctx context.Context, tid uuid.UUID) error {
	if !s.d.Flags.Enabled(ctx, tid, FlagListingAI) {
		return apperr.Forbidden("listing_ai_disabled", "the AI listing writer is switched off for this workspace")
	}
	return s.d.RefuseIfKilled(ctx, tid)
}

// generatePlan is a validated generate request.
type generatePlan struct {
	products  []uuid.UUID
	conns     []Connection
	cids      []uuid.UUID
	langs     []string
	platforms []string
	tone      string
}

// planGenerate validates a generate request (switches, limits, languages, tone, connections).
func (s *service) planGenerate(ctx context.Context, tid uuid.UUID, in GenerateInput) (generatePlan, error) {
	if err := s.listingAIOn(ctx, tid); err != nil {
		return generatePlan{}, err
	}
	cfg, err := s.openSettings(ctx, tid)
	if err != nil {
		return generatePlan{}, err
	}
	pids, cids := uniqueIDs(in.ProductIDs), uniqueIDs(in.ConnectionIDs)
	if len(pids) == 0 || len(pids) > cfg.ListingAI.MaxProducts {
		return generatePlan{}, apperr.Invalid("invalid products", apperr.Field("product_ids", "invalid", fmt.Sprintf("1 to %d product ids", cfg.ListingAI.MaxProducts)))
	}
	if len(cids) == 0 || len(cids) > cfg.ListingAI.MaxConnections {
		return generatePlan{}, apperr.Invalid("invalid connections", apperr.Field("connection_ids", "invalid", fmt.Sprintf("1 to %d connection ids", cfg.ListingAI.MaxConnections)))
	}
	langs := []string{}
	for _, l := range in.Languages {
		l = strings.ToLower(strings.TrimSpace(l))
		if l != "en" && l != "bn" {
			return generatePlan{}, apperr.Invalid("invalid language", apperr.Field("languages", "invalid", "en and / or bn"))
		}
		if !containsStr(langs, l) {
			langs = append(langs, l)
		}
	}
	if len(langs) == 0 {
		langs = []string{"en", "bn"}
	}
	switch in.Tone {
	case "", "neutral", "friendly", "premium":
	default:
		return generatePlan{}, apperr.Invalid("invalid tone", apperr.Field("tone", "invalid", "neutral, friendly or premium"))
	}
	conns := make([]Connection, 0, len(cids))
	platforms := []string{}
	for _, id := range cids {
		c, err := s.getConnection(ctx, tid, id)
		if err != nil {
			return generatePlan{}, err
		}
		if c.Status == StatusDisconnected {
			return generatePlan{}, apperr.Unprocessable("connection_disconnected", "connection "+id.String()+" is disconnected")
		}
		if _, ok := brain.ChannelLimits(c.Platform); !ok || !containsStr(c.Capabilities, string(commerce.CapCatalogWrite)) {
			return generatePlan{}, apperr.Unprocessable("listing_not_supported", c.Platform+" has no listings Owletly can write")
		}
		conns = append(conns, c)
		if !containsStr(platforms, c.Platform) {
			platforms = append(platforms, c.Platform)
		}
	}
	sort.Strings(platforms)
	return generatePlan{products: pids, conns: conns, cids: cids, langs: langs, platforms: platforms, tone: in.Tone}, nil
}

// GenerateDrafts writes drafts for products × connections × languages synchronously; earlier drafts of the same
// listing and language that were still drafts are superseded.
func (s *service) GenerateDrafts(ctx context.Context, tid uuid.UUID, in GenerateInput, actor string) ([]ListingDraft, error) {
	plan, err := s.planGenerate(ctx, tid, in)
	if err != nil {
		return nil, err
	}
	var out []ListingDraft
	for _, pid := range plan.products {
		ds, _, err := s.generateProduct(ctx, tid, plan, pid, actor)
		if err != nil {
			return nil, err
		}
		out = append(out, ds...)
	}
	if out == nil {
		out = []ListingDraft{}
	}
	return out, nil
}

// generateProduct writes one product's drafts (every connection × language of the plan) and returns them with the
// writer's provider.
func (s *service) generateProduct(ctx context.Context, tid uuid.UUID, plan generatePlan, pid uuid.UUID, actor string) ([]ListingDraft, string, error) {
	prod, facts, hash, err := s.productFacts(ctx, tid, pid)
	if err != nil {
		return nil, "", err
	}
	// WorkspaceID keys owletly-brain's per-workspace daily LLM budget (review 2026-12-11: it was never sent, so
	// every workspace's drafts shared one "unknown workspace" budget)
	res, err := s.writer().WriteListings(ctx, brain.ListingRequest{Product: facts, Channels: plan.platforms, Languages: plan.langs, Tone: plan.tone,
		WorkspaceID: tid.String()})
	if err != nil {
		return nil, "", err
	}
	byKey := map[string]brain.ListingDraft{}
	for _, d := range res.Drafts {
		byKey[d.Channel+"|"+d.Language] = d
	}
	// training provenance and consent (beta D5): asked before the transaction (closer reads its flag and the owner's
	// consent row in closer.training_consents; the catalog opens its own)
	optIn := s.trainingOptIn(ctx, tid)
	pids, err := s.productAndVariantIDs(ctx, tid, prod)
	if err != nil {
		return nil, "", err
	}
	now := s.now()
	var out []ListingDraft
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		out = nil
		platform, err := productPlatform(ctx, tx, prod, pids)
		if err != nil {
			return err
		}
		prov := contracts.ListingDraftProvenance(platform, res.Provider)
		for _, c := range plan.conns {
			for _, lang := range plan.langs {
				bd, ok := byKey[c.Platform+"|"+lang]
				if !ok {
					continue
				}
				d := ListingDraft{ID: ids.New(), ConnectionID: c.ID, Platform: c.Platform, ProductID: prod.ID, Language: lang, Status: draftDraft,
					Title: bd.Title, Bullets: bd.Bullets, Description: bd.Description, CategoryHint: bd.CategoryHint, Attributes: bd.Attributes,
					Warnings: bd.Warnings, Provider: res.Provider, Model: res.Model, FallbackReason: res.FallbackReason, CreatedBy: actor,
					CreatedAt: now, UpdatedAt: now, Version: 1, sourceHash: hash,
					provenance: prov, trainingConsent: contracts.TrainingConsentFor(prov, optIn)}
				if err := validateDraft(d); err != nil {
					d.Title = brain.Clip(d.Title, 300)
					d.Warnings = append(d.Warnings, "over_limit: "+apperr.From(err).Message)
				}
				if _, err := tx.Exec(ctx, `UPDATE connect.listing_drafts SET status='superseded', updated_at=$4, version=version+1
					WHERE connection_id=$1 AND product_id=$2 AND language=$3 AND status='draft'`, c.ID, prod.ID, lang, now); err != nil {
					return err
				}
				if err := insertDraft(ctx, tx, tid, d); err != nil {
					return err
				}
				stored, err := getDraft(ctx, tx, d.ID, false)
				if err != nil {
					return err
				}
				out = append(out, stored)
			}
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.listing_draft.generated", Resource: "connect.listing_draft",
			ResourceID: prod.ID.String(), After: map[string]any{"product_id": prod.ID, "connections": plan.cids, "languages": plan.langs,
				"provider": res.Provider, "fallback_reason": res.FallbackReason}})
	})
	if err != nil {
		return nil, "", err
	}
	return out, res.Provider, nil
}

func insertDraft(ctx context.Context, tx pgx.Tx, tid uuid.UUID, d ListingDraft) error {
	bullets, _ := json.Marshal(nonNilStrings(d.Bullets))
	attrs, _ := json.Marshal(nonNilMap(d.Attributes))
	warns, _ := json.Marshal(nonNilStrings(d.Warnings))
	if d.provenance == "" { // fail closed: a draft without a derived provenance is never consented
		d.provenance, d.trainingConsent = contracts.ProvenanceUnknown, contracts.TrainingNever
	}
	_, err := tx.Exec(ctx, `INSERT INTO connect.listing_drafts (id, tenant_id, connection_id, platform, product_id, language, status, title,
		bullets, description, category_hint, attributes, warnings, provider, model, fallback_reason, source_hash, created_by, created_at, updated_at,
		provenance, training_consent)
		VALUES ($1,$2,$3,$4,$5,$6,'draft',$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$18,$19,$20)`,
		d.ID, tid, d.ConnectionID, d.Platform, d.ProductID, d.Language, d.Title, bullets, brain.Clip(d.Description, 10000),
		brain.Clip(d.CategoryHint, 200), attrs, warns, d.Provider, d.Model, d.FallbackReason, d.sourceHash, d.CreatedBy, d.CreatedAt,
		d.provenance, d.trainingConsent)
	return err
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func nonNilMap(v map[string]string) map[string]string {
	if v == nil {
		return map[string]string{}
	}
	return v
}

func containsStr(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// validateDraft checks the channel's limits (owner edits must respect them too).
func validateDraft(d ListingDraft) error {
	l, ok := brain.ChannelLimits(d.Platform)
	if !ok {
		return apperr.Unprocessable("listing_not_supported", d.Platform+" has no listing copy")
	}
	var fes []apperr.FieldError
	if t := strings.TrimSpace(d.Title); t == "" || utf8.RuneCountInString(t) > l.Title {
		fes = append(fes, apperr.Field("title", "length", fmt.Sprintf("1 to %d characters on %s", l.Title, d.Platform)))
	}
	if len(d.Bullets) > l.Bullets {
		fes = append(fes, apperr.Field("bullets", "too_many", fmt.Sprintf("at most %d bullets on %s", l.Bullets, d.Platform)))
	}
	for i, b := range d.Bullets {
		if utf8.RuneCountInString(b) > l.Bullet || strings.TrimSpace(b) == "" {
			fes = append(fes, apperr.Field(fmt.Sprintf("bullets.%d", i), "length", fmt.Sprintf("1 to %d characters", l.Bullet)))
		}
	}
	if n := utf8.RuneCountInString(renderDescription(d.Platform, d.Description, d.Bullets)); n > l.Description {
		fes = append(fes, apperr.Field("description", "length", fmt.Sprintf("description and bullets together are %d characters; at most %d on %s", n, l.Description, d.Platform)))
	}
	if len(fes) > 0 {
		return apperr.Invalid("the draft exceeds "+d.Platform+"'s limits", fes...)
	}
	return nil
}

// renderDescription is the description as the channel receives it: HTML paragraphs and a bullet list on HTML
// channels (Daraz's bullets go to short_description instead), plain text with "• " lines elsewhere.
func renderDescription(platform, desc string, bullets []string) string {
	l, _ := brain.ChannelLimits(platform)
	desc = strings.TrimSpace(desc)
	if l.HTML {
		var b strings.Builder
		for _, p := range strings.Split(desc, "\n") {
			if p = strings.TrimSpace(p); p != "" {
				b.WriteString("<p>" + html.EscapeString(p) + "</p>")
			}
		}
		if platform != commerce.PlatformDaraz && len(bullets) > 0 {
			b.WriteString(bulletsHTML(bullets))
		}
		return b.String()
	}
	if len(bullets) == 0 {
		return desc
	}
	lines := make([]string, 0, len(bullets))
	for _, x := range bullets {
		lines = append(lines, "• "+x)
	}
	if desc == "" {
		return strings.Join(lines, "\n")
	}
	return desc + "\n\n" + strings.Join(lines, "\n")
}

func bulletsHTML(bullets []string) string {
	var b strings.Builder
	b.WriteString("<ul>")
	for _, x := range bullets {
		b.WriteString("<li>" + html.EscapeString(x) + "</li>")
	}
	b.WriteString("</ul>")
	return b.String()
}

func (s *service) ListDrafts(ctx context.Context, tid uuid.UUID, productID, connID *uuid.UUID, status string) ([]ListingDraft, error) {
	out := []ListingDraft{}
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+draftCols+` FROM connect.listing_drafts
			WHERE ($1::uuid IS NULL OR product_id = $1) AND ($2::uuid IS NULL OR connection_id = $2) AND ($3 = '' OR status = $3)
			ORDER BY created_at DESC, id DESC LIMIT 200`, productID, connID, status)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDraft(rows)
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	if err == nil {
		s.markStale(ctx, tid, out)
	}
	return out, err
}

// markStale flags drafts whose product facts changed since they were written.
func (s *service) markStale(ctx context.Context, tid uuid.UUID, ds []ListingDraft) {
	hashes := map[uuid.UUID]string{}
	for i := range ds {
		h, ok := hashes[ds[i].ProductID]
		if !ok {
			_, _, hh, err := s.productFacts(ctx, tid, ds[i].ProductID)
			if err != nil {
				continue
			}
			h, hashes[ds[i].ProductID] = hh, hh
		}
		ds[i].Stale = ds[i].sourceHash != "" && h != ds[i].sourceHash
	}
}

func (s *service) GetDraft(ctx context.Context, tid, id uuid.UUID) (ListingDraft, error) {
	var d ListingDraft
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		d, err = getDraft(ctx, tx, id, false)
		return err
	})
	if err == nil {
		one := []ListingDraft{d}
		s.markStale(ctx, tid, one)
		d = one[0]
	}
	return d, err
}

// EditDraft applies the owner's edits (draft and approved drafts; an approved draft goes back to draft for review).
// byPerson reports a signed-in person editing (signedInPerson): any other editor (an API key, an OAuth or MCP client,
// an agent) makes a first-party draft "model:api" and never consented (contracts.EditedProvenance, CF-06, beta D5).
func (s *service) EditDraft(ctx context.Context, tid, id uuid.UUID, in DraftPatch, actor string, byPerson bool) (ListingDraft, error) {
	var out ListingDraft
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		d, err := getDraft(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if d.Status != draftDraft && d.Status != draftApproved {
			return apperr.Conflict("draft_not_editable", "only drafts and approved drafts can be edited; generate a new draft (a published one stays live until another is published)")
		}
		if in.Version != nil && *in.Version != d.Version {
			return apperr.Conflict("version_conflict", "the draft changed meanwhile; reload it")
		}
		if in.Title != nil {
			d.Title = strings.TrimSpace(*in.Title)
		}
		if in.Bullets != nil {
			d.Bullets = nil
			for _, b := range *in.Bullets {
				d.Bullets = append(d.Bullets, strings.TrimSpace(b))
			}
		}
		if in.Description != nil {
			d.Description = strings.TrimSpace(*in.Description)
		}
		if in.CategoryHint != nil {
			d.CategoryHint = strings.TrimSpace(*in.CategoryHint)
		}
		if in.Attributes != nil {
			if d.Attributes, err = cleanDraftAttributes(*in.Attributes); err != nil {
				return err
			}
		}
		if err := validateDraft(d); err != nil {
			return err
		}
		bullets, _ := json.Marshal(nonNilStrings(d.Bullets))
		attrs, _ := json.Marshal(nonNilMap(d.Attributes))
		// the training provenance follows the editor (contracts.EditedProvenance): a first-party draft an outside client
		// rewrote is "model:api" and never consented; a person's edit and a platform's draft keep theirs (training.go)
		if _, err := tx.Exec(ctx, `UPDATE connect.listing_drafts SET title=$2, bullets=$3, description=$4, category_hint=$5, edited=true,
			status='draft', approved_by='', approved_at=NULL, updated_at=$6, version=version+1, attributes=$7,
			provenance = CASE WHEN $8 OR provenance <> $9 THEN provenance ELSE $10 END,
			training_consent = CASE WHEN $8 OR provenance <> $9 THEN training_consent ELSE $11 END WHERE id=$1`,
			id, d.Title, bullets, d.Description, brain.Clip(d.CategoryHint, 200), s.now(), attrs,
			byPerson, contracts.ProvenanceOwletly, contracts.EditedProvenance(contracts.ProvenanceOwletly, false), contracts.TrainingNever); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.listing_draft.edited", Resource: "connect.listing_draft",
			ResourceID: id.String(), After: map[string]any{"by": actor, "platform": d.Platform, "product_id": d.ProductID}}); err != nil {
			return err
		}
		out, err = getDraft(ctx, tx, id, false)
		return err
	})
	return out, err
}

// SetDraftStatus approves or rejects a draft. Approving supersedes the listing's previous approved / published draft.
func (s *service) SetDraftStatus(ctx context.Context, tid, id uuid.UUID, to, actor string) (ListingDraft, error) {
	var out ListingDraft
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		d, err := getDraft(ctx, tx, id, true)
		if err != nil {
			return err
		}
		now := s.now()
		switch to {
		case draftApproved:
			if d.Status != draftDraft {
				return apperr.Conflict("draft_not_approvable", "only a draft can be approved (this one is "+d.Status+")")
			}
			if err := validateDraft(d); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE connect.listing_drafts SET status='superseded', updated_at=$3, version=version+1
				WHERE connection_id=$1 AND product_id=$2 AND status IN ('approved','published')`, d.ConnectionID, d.ProductID, now); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE connect.listing_drafts SET status='approved', approved_by=$2, approved_at=$3, updated_at=$3,
				version=version+1 WHERE id=$1`, id, actor, now); err != nil {
				return err
			}
			// ids and the language only, never the draft's text (the autopilot's rule publish_approved_draft, track C4)
			if err := s.publish(ctx, tx, tid, contracts.EventConnectListingDraftApproved, id.String(), contracts.ListingDraftEvent{DraftID: id,
				ConnectionID: d.ConnectionID, Platform: d.Platform, ProductID: d.ProductID, Language: d.Language}); err != nil {
				return err
			}
		case draftRejected:
			if d.Status != draftDraft && d.Status != draftApproved {
				return apperr.Conflict("draft_not_rejectable", "only drafts and approved drafts can be rejected")
			}
			if _, err := tx.Exec(ctx, `UPDATE connect.listing_drafts SET status='rejected', updated_at=$2, version=version+1 WHERE id=$1`, id, now); err != nil {
				return err
			}
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.listing_draft." + to, Resource: "connect.listing_draft",
			ResourceID: id.String(), After: map[string]any{"by": actor, "platform": d.Platform, "product_id": d.ProductID, "language": d.Language}}); err != nil {
			return err
		}
		out, err = getDraft(ctx, tx, id, false)
		return err
	})
	return out, err
}

type draftCtxKey struct{}

// PublishDraft publishes an approved (or already published) draft through connect's publish path.
func (s *service) PublishDraft(ctx context.Context, tid, id uuid.UUID, actor string) (ListingDraft, error) {
	d, err := s.GetDraft(ctx, tid, id)
	if err != nil {
		return d, err
	}
	if d.Status != draftApproved && d.Status != draftPublished {
		return d, apperr.Conflict("draft_not_approved", "approve the draft before publishing it")
	}
	if err := s.listingAIOn(ctx, tid); err != nil {
		return d, err
	}
	_, perr := s.Publish(context.WithValue(ctx, draftCtxKey{}, &d), tid, d.ConnectionID, []uuid.UUID{d.ProductID}, TriggerManual)
	now := s.now()
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if perr != nil {
			_, err := tx.Exec(ctx, `UPDATE connect.listing_drafts SET publish_error=$2, updated_at=$3 WHERE id=$1`, id, cleanText(apperr.From(perr).Message, 300), now)
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.listing_drafts SET status='published', published_at=$2, publish_error='', updated_at=$2,
			version=version+1 WHERE id=$1`, id, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.listing_draft.published", Resource: "connect.listing_draft",
			ResourceID: id.String(), After: map[string]any{"by": actor, "platform": d.Platform, "product_id": d.ProductID, "connection_id": d.ConnectionID}})
	})
	if perr != nil {
		return d, perr
	}
	if err != nil {
		return d, err
	}
	return s.GetDraft(ctx, tid, id)
}

// --- the writer used by publishOne ------------------------------------------------------------------------------------

type approvedDraftWriter struct{ s *service }

// Draft applies the listing's owner-approved draft: the one being published (PublishDraft), else the approved /
// published draft of the connection holding this listing (matched by its external listing id), else, for a first
// publish, the only approved draft of that platform for the product. Nothing approved: the input is returned as is.
func (w approvedDraftWriter) Draft(ctx context.Context, tid uuid.UUID, platform string, in commerce.ListingInput) (commerce.ListingInput, error) {
	pid, err := uuid.Parse(in.Ref)
	if err != nil || !w.s.d.Flags.Enabled(ctx, tid, FlagListingAI) {
		return in, nil
	}
	if d, ok := ctx.Value(draftCtxKey{}).(*ListingDraft); ok && d != nil && d.ProductID == pid && d.Platform == platform {
		return applyDraft(platform, in, *d), nil
	}
	var found []ListingDraft
	err = w.s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+draftCols+` FROM connect.listing_drafts d
			WHERE d.platform = $1 AND d.product_id = $2 AND d.status IN ('approved','published')
			  AND ($3 = '' OR EXISTS (SELECT 1 FROM connect.listing_links l WHERE l.connection_id = d.connection_id AND l.external_listing_id = $3))
			ORDER BY d.approved_at DESC NULLS LAST LIMIT 2`, platform, pid, in.ExternalID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDraft(rows)
			if err != nil {
				return err
			}
			found = append(found, d)
		}
		return rows.Err()
	})
	if err != nil || len(found) == 0 || (in.ExternalID == "" && len(found) > 1) {
		return in, nil
	}
	return applyDraft(platform, in, found[0]), nil
}

// applyDraft puts a draft's copy on the listing input; the owner's channel category and attributes are never
// overwritten (Daraz highlights fill short_description only when the owner has not set it).
func applyDraft(platform string, in commerce.ListingInput, d ListingDraft) commerce.ListingInput {
	in.Title = d.Title
	in.Description = renderDescription(platform, d.Description, d.Bullets)
	fill := len(d.Attributes) > 0 || (platform == commerce.PlatformDaraz && len(d.Bullets) > 0)
	if !fill {
		return in
	}
	attrs := map[string]string{}
	for k, v := range in.Attributes {
		attrs[k] = v
	}
	// the draft's attributes fill only what the owner's channel details leave empty (the owner's values win)
	for k, v := range d.Attributes {
		if strings.TrimSpace(attrs[k]) == "" && strings.TrimSpace(v) != "" {
			attrs[k] = v
		}
	}
	if platform == commerce.PlatformDaraz && len(d.Bullets) > 0 && strings.TrimSpace(attrs["short_description"]) == "" {
		attrs["short_description"] = bulletsHTML(d.Bullets)
	}
	in.Attributes = attrs
	return in
}

// --- HTTP -----------------------------------------------------------------------------------------------------------------

func (m *Module) listListingDrafts(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	pid, err := httpx.QueryUUID(r, "product_id")
	if err != nil {
		return err
	}
	cid, err := httpx.QueryUUID(r, "connection_id")
	if err != nil {
		return err
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	switch status {
	case "", draftDraft, draftApproved, draftPublished, draftRejected, draftSuperseded:
	default:
		return apperr.Invalid("invalid filter", apperr.Field("status", "invalid", "draft, approved, published, rejected or superseded"))
	}
	v, err := m.svc.ListDrafts(r.Context(), tid, pid, cid, status)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": v, "enabled": m.d.Flags.Enabled(r.Context(), tid, FlagListingAI)})
}

func (m *Module) generateListingDrafts(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	var in GenerateInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	actor := audit.ActorFrom(r.Context()).String()
	if generateAsJob(len(uniqueIDs(in.ProductIDs)), in.Async, m.svc.writerUsesLLM(r.Context())) { // listing_jobs.go
		job, err := m.svc.StartListingJob(r.Context(), tid, in, actor)
		if err != nil {
			return err
		}
		return httpx.JSON(w, http.StatusAccepted, map[string]any{"data": []ListingDraft{}, "job": job})
	}
	v, err := m.svc.GenerateDrafts(r.Context(), tid, in, actor)
	if err != nil {
		return err
	}
	return httpx.Created(w, map[string]any{"data": v})
}

func (m *Module) getListingDraft(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	v, err := m.svc.GetDraft(r.Context(), tid, id)
	return httpx.Reply(w, v, err)
}

func (m *Module) patchListingDraft(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in DraftPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.EditDraft(r.Context(), tid, id, in, audit.ActorFrom(r.Context()).String(), signedInPerson(r.Context()))
	return httpx.Reply(w, v, err)
}

func (m *Module) setDraftStatus(to string) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		tid, err := tenant(r)
		if err != nil {
			return err
		}
		id, err := idParam(r)
		if err != nil {
			return err
		}
		v, err := m.svc.SetDraftStatus(r.Context(), tid, id, to, audit.ActorFrom(r.Context()).String())
		return httpx.Reply(w, v, err)
	}
}

func (m *Module) approveListingDraft(w http.ResponseWriter, r *http.Request) error {
	return m.setDraftStatus(draftApproved)(w, r)
}

func (m *Module) rejectListingDraft(w http.ResponseWriter, r *http.Request) error {
	return m.setDraftStatus(draftRejected)(w, r)
}

func (m *Module) publishListingDraft(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	v, err := m.svc.PublishDraft(r.Context(), tid, id, audit.ActorFrom(r.Context()).String())
	return httpx.Reply(w, v, err)
}
