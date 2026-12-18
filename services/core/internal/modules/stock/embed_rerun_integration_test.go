package stock_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/modules/stock"
)

// editingBrain records every text sent to Embed and runs during() inside the first call: an edit that commits
// while the stock.embed_product job runs (after it read the product text, before it stores the vector).
type editingBrain struct {
	brain.Client
	mu     sync.Mutex
	texts  [][]string
	during func()
}

func (b *editingBrain) Embed(ctx context.Context, texts []string) (brain.Embeddings, error) {
	b.mu.Lock()
	b.texts = append(b.texts, append([]string(nil), texts...))
	d := b.during
	b.during = nil
	b.mu.Unlock()
	if d != nil {
		d()
	}
	return b.Client.Embed(ctx, texts)
}

// BUG-0120: the per-product embed job was unique-keyed without Coalesce, so a product edit committed while the job
// ran (it had already read the old text) was swallowed: EnqueueTx returned the running job's id and queued nothing.
// The embedding stayed computed from the old name and nothing ever re-embedded it, so semantic search kept matching
// the old product text. The edit must now give exactly one follow-up run that embeds the new text.
func TestEmbedJobRerunsForAnEditMadeWhileItRuns(t *testing.T) {
	h := newHarness(t)
	p := h.product(t, "EMB-120", 900, map[string]any{"name": "Cotton tant saree"})

	rec := &editingBrain{Client: h.env.Deps.Integr.Brain()}
	rec.during = func() {
		call[stock.ProductDetail](t, h, "PATCH", "/v1/stock/products/"+p.ID.String(), h.owner,
			map[string]any{"version": p.Version, "name": "Silk katan saree"}, 200)
	}
	h.env.Deps.Integr.SetBrain(rec)

	if n := h.env.RunJobs(t, stock.JobEmbedProduct); n != 2 {
		t.Fatalf("embed executions = %d, want the run and exactly one follow-up for the edit made during it", n)
	}
	if len(rec.texts) != 2 || len(rec.texts[1]) != 1 {
		t.Fatalf("embed calls = %q", rec.texts)
	}
	if !strings.Contains(rec.texts[0][0], "Cotton tant saree") || !strings.Contains(rec.texts[1][0], "Silk katan saree") {
		t.Fatalf("embedded texts = %q, want the old name then the new one", rec.texts)
	}

	// the stored embedding is the new text's, not the one the first run computed
	var stored string
	if err := h.env.DB.InTenantReadTx(ctx, h.env.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT content_hash FROM stock.product_embeddings WHERE product_id = $1`, p.ID).Scan(&stored)
	}); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(rec.texts[1][0]))
	if want := hex.EncodeToString(sum[:]); stored != want {
		t.Fatalf("stored content hash %s, want the edited text's %s", stored, want)
	}

	// nothing more is queued: one edit, one follow-up
	if n := h.env.RunJobs(t, stock.JobEmbedProduct); n != 0 {
		t.Fatalf("%d further embed executions, want none", n)
	}
}
