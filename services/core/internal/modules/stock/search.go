package stock

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// Hybrid search (kb/architecture/modules/stock.md §5):
//
//	score = exact code/SKU/barcode match → 2.0 (always first)
//	      | trigram only (no vector)    → trgm
//	      | hybrid                       → (1 − w)·trgm + w·max(cosine, 0),  w = search_vector_weight
//
// trgm = greatest(similarity / word_similarity over name, name_bn, sku; 0.6 for a substring hit; 0.7 for a SKU
// prefix). The query vector comes from owletly-brain /v1/embed (offline fallback: the core hashed embedder) and is
// compared only with embeddings of the same model (D-038). Vector search is skipped when the flag
// stock.vector_search is off or embedding the query fails — search never fails because the AI service is down.

const embedBatch = 32

// SearchResult is one product hit.
type SearchResult struct {
	Product
	Score        float64         `json:"score"`
	TrigramScore float64         `json:"trigram_score"`
	VectorScore  *float64        `json:"vector_score"`
	ExactMatch   bool            `json:"exact_match"`
	Quote        contracts.Quote `json:"quote"`
}

// SearchResponse is GET /search.
type SearchResponse struct {
	Query string         `json:"query"`
	Mode  string         `json:"mode" ts:"'hybrid' | 'trigram'"` // hybrid | trigram
	Model string         `json:"model,omitempty"`
	Data  []SearchResult `json:"data"`
}

func vectorLiteral(v []float32) string {
	var b strings.Builder
	b.Grow(len(v) * 10)
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			x = 0
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', 7, 32))
	}
	b.WriteByte(']')
	return b.String()
}

// queryVector embeds q (nil when vector search is off or unavailable).
func (s *service) queryVector(ctx context.Context, tenantID uuid.UUID, q string) (*string, string) {
	if !s.flag(ctx, tenantID, FlagVectorSearch) || s.d.Integr == nil || s.d.Integr.Brain() == nil {
		return nil, ""
	}
	ectx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	emb, err := s.d.Integr.Brain().Embed(ectx, []string{q})
	if err != nil || len(emb.Vectors) != 1 || len(emb.Vectors[0]) != 384 {
		if err != nil {
			s.d.Log.Warn("stock: query embedding failed; trigram search only", "err", err)
		}
		return nil, ""
	}
	v := vectorLiteral(emb.Vectors[0])
	return &v, emb.Model
}

// Search runs the hybrid product search and quotes every hit.
func (s *service) Search(ctx context.Context, tenantID uuid.UUID, q string, limit int) (SearchResponse, error) {
	q = strings.TrimSpace(q)
	resp := SearchResponse{Query: q, Mode: "trigram", Data: []SearchResult{}}
	if q == "" {
		return resp, apperr.Invalid("invalid search", apperr.Field("q", "required", "q is required"))
	}
	if len([]rune(q)) > 200 {
		q = string([]rune(q)[:200])
	}
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 100)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return resp, err
	}
	vec, model := s.queryVector(ctx, tenantID, q)
	if vec != nil {
		resp.Mode, resp.Model = "hybrid", model
	}
	inc(s.searchTotal, resp.Mode)
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		hits, err := s.st.searchProducts(ctx, tx, q, vec, model, clamp01(cfg.SearchVectorWeight), cfg.SearchMinSimilarity,
			cfg.SearchVectorMinSim, limit)
		if err != nil {
			return err
		}
		ids := make([]uuid.UUID, 0, len(hits))
		for _, h := range hits {
			ids = append(ids, h.ID)
		}
		products, err := s.st.productsByIDs(ctx, tx, ids)
		if err != nil {
			return err
		}
		list := make([]Product, 0, len(products))
		for _, p := range products {
			list = append(list, p)
		}
		quotes, err := s.quoteMany(ctx, tx, cfg, list, nil, s.now())
		if err != nil {
			return err
		}
		for _, h := range hits {
			p, ok := products[h.ID]
			if !ok {
				continue
			}
			r := SearchResult{Product: p, Score: round4(h.Combined), TrigramScore: round4(h.Trigram), ExactMatch: h.Exact, Quote: quotes[p.ID]}
			if h.HasVec {
				v := round4(h.Vector)
				r.VectorScore = &v
			}
			resp.Data = append(resp.Data, r)
		}
		return nil
	})
	return resp, err
}

func clamp01(x float64) float64 { return math.Max(0, math.Min(1, x)) }

func round4(x float64) float64 { return math.Round(x*10000) / 10000 }

// embedText is the text embedded for a product: names, codes, category, attributes, description.
func embedText(p Product, variants []Product) string {
	parts := []string{p.Name}
	if p.NameBN != "" {
		parts = append(parts, p.NameBN)
	}
	if p.CategoryName != "" {
		parts = append(parts, p.CategoryName)
	}
	if len(p.Codes) > 0 {
		parts = append(parts, strings.Join(p.Codes, " "))
	}
	attrs := map[string]map[string]bool{}
	add := func(m map[string]string) {
		for k, v := range m {
			if attrs[k] == nil {
				attrs[k] = map[string]bool{}
			}
			attrs[k][v] = true
		}
	}
	add(p.Attributes)
	for _, v := range variants {
		add(v.Attributes)
	}
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		vals := make([]string, 0, len(attrs[k]))
		for v := range attrs[k] {
			vals = append(vals, v)
		}
		sort.Strings(vals)
		parts = append(parts, k+": "+strings.Join(vals, ", "))
	}
	if p.Description != "" {
		d := p.Description
		if len([]rune(d)) > 1000 {
			d = string([]rune(d)[:1000])
		}
		parts = append(parts, d)
	}
	return strings.Join(parts, "\n")
}

func contentHash(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

// EmbedResult reports an embedding run.
type EmbedResult struct {
	Embedded int    `json:"embedded"`
	Skipped  int    `json:"skipped"` // unchanged content and model
	Model    string `json:"model"`
}

// embedProducts (re)computes embeddings for products (templates/standalone; variants embed into their template).
// force recomputes even when the content hash and model are unchanged.
func (s *service) embedProducts(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID, force bool) (EmbedResult, error) {
	var res EmbedResult
	if s.d.Integr == nil || s.d.Integr.Brain() == nil {
		return res, apperr.Unavailable("brain_unavailable", "the embedding service is not configured")
	}
	type item struct {
		p    Product
		text string
		hash string
	}
	var items []item
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		products, err := s.st.productsByIDs(ctx, tx, ids)
		if err != nil {
			return err
		}
		for _, id := range ids {
			p, ok := products[id]
			if !ok || p.ArchivedAt != nil {
				continue
			}
			if p.ParentID != nil {
				continue
			}
			variants, err := s.st.listVariants(ctx, tx, p.ID, false)
			if err != nil {
				return err
			}
			text := embedText(p, variants)
			items = append(items, item{p: p, text: text, hash: contentHash(text)})
		}
		return nil
	})
	if err != nil || len(items) == 0 {
		return res, err
	}
	texts := make([]string, len(items))
	for i, it := range items {
		texts[i] = it.text
	}
	ectx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	emb, err := s.d.Integr.Brain().Embed(ectx, texts)
	if err != nil {
		inc(s.embedTotal, "error")
		return res, apperr.Unavailable("embedding_failed", "could not compute embeddings").Wrap(err)
	}
	if len(emb.Vectors) != len(items) {
		inc(s.embedTotal, "error")
		return res, apperr.Unavailable("embedding_failed", fmt.Sprintf("embedder returned %d vectors for %d texts", len(emb.Vectors), len(items)))
	}
	res.Model = emb.Model
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		for i, it := range items {
			if len(emb.Vectors[i]) != 384 {
				return apperr.Unavailable("embedding_failed", fmt.Sprintf("embedding dimension %d, want 384", len(emb.Vectors[i])))
			}
			model, hash, err := s.st.embeddingHash(ctx, tx, it.p.ID)
			if err != nil {
				return err
			}
			if !force && model == emb.Model && hash == it.hash {
				res.Skipped++
				inc(s.embedTotal, "skipped")
				continue
			}
			if err := s.st.upsertEmbedding(ctx, tx, tenantID, it.p.ID, vectorLiteral(emb.Vectors[i]), emb.Model, it.hash, now); err != nil {
				return err
			}
			res.Embedded++
			inc(s.embedTotal, "ok")
		}
		return nil
	})
	return res, err
}

// ReindexEmbeddings embeds every live top-level product in batches (ops action stock.reindex_embeddings).
func (s *service) ReindexEmbeddings(ctx context.Context, tenantID uuid.UUID, force bool) (EmbedResult, error) {
	var total EmbedResult
	after := uuid.Nil
	for {
		batch, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Product, error) { return s.st.embedCandidates(ctx, tx, after, embedBatch) })
		if err != nil {
			return total, err
		}
		if len(batch) == 0 {
			return total, nil
		}
		ids := make([]uuid.UUID, len(batch))
		for i, p := range batch {
			ids[i] = p.ID
		}
		res, err := s.embedProducts(ctx, tenantID, ids, force)
		if err != nil {
			return total, err
		}
		total.Embedded += res.Embedded
		total.Skipped += res.Skipped
		total.Model = res.Model
		after = batch[len(batch)-1].ID
	}
}
