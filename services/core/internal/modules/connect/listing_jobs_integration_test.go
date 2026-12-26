package connect_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The AI listing writer as a job (follow-up, 2026-12-04): several products (or async, or an LLM writer) answer 202
// with a job whose progress the console polls; the job writes product by product, saves progress after each, resumes
// where it stopped and isolates workspaces; one product with the deterministic writer stays synchronous (201).
func TestListingDraftJobs(t *testing.T) {
	w := newWorld(t)
	mk := func(sku, name string) uuid.UUID {
		return testkit.JSON[struct {
			ID uuid.UUID `json:"id"`
		}](t, w.call("POST", "/v1/stock/products", map[string]any{"sku": sku, "name": name, "list_price_minor": 150000, "cost_minor": 60000,
			"description": "Hand-stitched.", "attributes": map[string]string{"material": "Cotton"}}, 201)).ID
	}
	a, b, c := mk("JOB-A", "Cotton Panjabi"), mk("JOB-B", "Silk Saree"), mk("JOB-C", "Linen Kurta")
	shop := w.connectPlatform("shopify")
	w.settle()
	type answer struct {
		Data []connect.ListingDraft `json:"data"`
		Job  *connect.ListingJob    `json:"job"`
	}
	// one product, no LLM: synchronous as before
	one := testkit.JSON[answer](t, w.call("POST", "/v1/connect/listing-drafts/generate", map[string]any{"product_ids": []uuid.UUID{a},
		"connection_ids": []uuid.UUID{shop}, "languages": []string{"en"}}, 201))
	if len(one.Data) != 1 || one.Job != nil {
		t.Fatalf("sync path %+v", one)
	}
	// mistakes are answered at once, not as a failed job
	if rec := w.env.Do(t, "POST", "/v1/connect/listing-drafts/generate", w.owner, map[string]any{"product_ids": []uuid.UUID{a, uuid.New()},
		"connection_ids": []uuid.UUID{shop}}); rec.Code != 404 {
		t.Fatalf("unknown product in a job request: %d", rec.Code)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/listing-drafts/generate", w.owner, map[string]any{"product_ids": []uuid.UUID{a, b},
		"connection_ids": []uuid.UUID{shop}, "languages": []string{"fr"}}); rec.Code != 400 {
		t.Fatalf("bad language in a job request: %d", rec.Code)
	}

	// three products: a job
	res := testkit.JSON[answer](t, w.call("POST", "/v1/connect/listing-drafts/generate", map[string]any{"product_ids": []uuid.UUID{a, b, c},
		"connection_ids": []uuid.UUID{shop}, "languages": []string{"en", "bn"}}, 202))
	if res.Job == nil || len(res.Data) != 0 || res.Job.Status != connect.ListingJobQueued || res.Job.Total != 3 || res.Job.Done != 0 {
		t.Fatalf("job answer %+v", res)
	}
	path := "/v1/connect/listing-jobs/" + res.Job.ID.String()
	// an earlier attempt finished product b already: the job resumes with the others
	must.NoErr(t, w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE connect.listing_jobs SET status='running', done=1, done_product_ids=ARRAY[$2::uuid] WHERE id=$1`, res.Job.ID, b)
		return err
	}))
	if n := w.env.RunJobs(t, connect.JobGenerateListings); n != 1 {
		t.Fatalf("job runs %d", n)
	}
	job := testkit.JSON[connect.ListingJob](t, w.call("GET", path, nil, 200))
	if job.Status != connect.ListingJobSucceeded || job.Done != 3 || job.Failed != 0 || job.Drafts != 4 || job.Progress != 1 ||
		job.Provider == "" || job.FinishedAt == nil || job.StartedAt == nil || len(job.Errors) != 0 {
		t.Fatalf("finished job %+v", job)
	}
	drafts := testkit.JSON[answer](t, w.call("GET", "/v1/connect/listing-drafts?status=draft", nil, 200)).Data
	per := map[uuid.UUID]int{}
	for _, d := range drafts {
		per[d.ProductID]++
	}
	if per[a] != 2 || per[c] != 2 || per[b] != 0 { // a: the job's en + bn superseded the synchronous en draft
		t.Fatalf("drafts per product %v", per)
	}
	// async for one product; listed; another workspace cannot see it
	one = testkit.JSON[answer](t, w.call("POST", "/v1/connect/listing-drafts/generate", map[string]any{"product_ids": []uuid.UUID{c},
		"connection_ids": []uuid.UUID{shop}, "async": true}, 202))
	if one.Job == nil || one.Job.Total != 1 {
		t.Fatalf("async one %+v", one)
	}
	list := testkit.Data[connect.ListingJob](t, w.call("GET", "/v1/connect/listing-jobs?status=queued", nil, 200))
	if len(list) != 1 || list[0].ID != one.Job.ID {
		t.Fatalf("queued jobs %+v", list)
	}
	if rec := w.env.Do(t, "GET", "/v1/connect/listing-jobs?status=nope", w.owner, nil); rec.Code != 400 {
		t.Fatalf("bad status filter %d", rec.Code)
	}
	other := testkit.NewTenant(t, w.env.DB)
	var seen int
	if err := w.env.DB.InTenantReadTx(w.ctx, other, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.listing_jobs`).Scan(&seen)
	}); err != nil || seen != 0 {
		t.Fatalf("another workspace sees %d listing jobs (%v)", seen, err)
	}
	if rec := w.env.Do(t, "GET", "/v1/connect/listing-jobs/"+uuid.NewString(), w.owner, nil); rec.Code != 404 {
		t.Fatalf("unknown job: %d", rec.Code)
	}
	var forced bool
	if err := w.env.DB.Pool().QueryRow(w.ctx, `SELECT relforcerowsecurity FROM pg_class WHERE oid='connect.listing_jobs'::regclass`).Scan(&forced); err != nil || !forced {
		t.Fatalf("listing_jobs RLS forced %v (%v)", forced, err)
	}
	// the writer switched off while a job waits: the job fails with the reason, nothing is written
	w.flag(connect.FlagListingAI, false)
	w.env.RunJobs(t, connect.JobGenerateListings)
	if j := testkit.JSON[connect.ListingJob](t, w.call("GET", "/v1/connect/listing-jobs/"+one.Job.ID.String(), nil, 200)); j.Status != connect.ListingJobFailed ||
		len(j.Errors) != 1 || j.Errors[0].Code != "listing_ai_disabled" {
		t.Fatalf("job with the writer off %+v", j)
	}
}

func TestGenerateAsJobDecision(t *testing.T) {
	for _, c := range []struct {
		products   int
		async, llm bool
		want       bool
	}{{1, false, false, false}, {1, true, false, true}, {2, false, false, true}, {1, false, true, true}} {
		if got := connect.GenerateAsJob(c.products, c.async, c.llm); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
