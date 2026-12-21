package try_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/try"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// jobStatuses lists the statuses of the jobs of a kind.
func (h *harness) jobStatuses(t *testing.T, kind string) []string {
	t.Helper()
	var out []string
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT status FROM platform.jobs WHERE kind = $1 ORDER BY created_at, id`, kind)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("jobs: %v", err)
	}
	return out
}

// owner runs SQL as the database owner (bypasses RLS): tests use it to put rows into states the API cannot.
func (h *harness) owner(t *testing.T, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, testkit.URL(h.env.DB))
	if err != nil {
		t.Fatalf("owner connection: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("owner sql: %v", err)
	}
}

func TestValidateJobSurvivesDeletedAsset(t *testing.T) {
	h := setup(t)
	a := h.createAsset(t, h.hoodie.ID, "glb", glbURL)
	testkit.Status(t, h.api(t, "admin", "DELETE", "/assets/"+a.ID.String(), nil), 204)
	if n := h.env.RunJobs(t, try.JobValidateAsset); n != 1 {
		t.Fatalf("jobs run = %d", n)
	}
	if got := h.jobStatuses(t, try.JobValidateAsset); len(got) != 1 || got[0] != "done" {
		t.Fatalf("job statuses = %v: a deleted asset is nothing to retry", got)
	}
	if len(h.prober.probed()) != 0 {
		t.Fatal("a deleted asset was probed")
	}
}

func TestJobsRejectMalformedPayloads(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	tenant := h.tenant
	for _, j := range []jobs.Job{
		{Kind: try.JobValidateAsset, TenantID: &tenant, Payload: []byte(`{}`)},
		{Kind: try.JobValidateAsset, TenantID: &tenant, Payload: []byte(`{"asset_id": "nope"}`)},
		{Kind: try.JobValidateAsset, Payload: []byte(`{"asset_id": "` + uuid.NewString() + `"}`)}, // no tenant
		{Kind: try.JobMaintenance, Payload: []byte(`{}`)},                                         // no tenant
	} {
		if _, err := h.env.Deps.Jobs.Enqueue(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	h.env.RunJobs(t, try.JobValidateAsset, try.JobMaintenance)
	for _, kind := range []string{try.JobValidateAsset, try.JobMaintenance} {
		for _, s := range h.jobStatuses(t, kind) {
			if s != "dead" {
				t.Errorf("%s job status = %s, want dead (a malformed job can never succeed; retrying it is noise)", kind, s)
			}
		}
	}
}

func TestExperienceTheRowWinsOverTheToken(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)
	testkit.Status(t, h.experience(t, l.Token), 200)

	// the row says the link ended earlier than the token claims (an operator shortened it in the database)
	h.owner(t, `UPDATE try.share_links SET expires_at = $2 WHERE id = $1`, l.ID, h.env.Clock.Now().Add(-time.Minute))
	wantProblem(t, h.experience(t, l.Token), 404, "link_expired")
	wantProblem(t, h.pub(t, "POST", "/experiences/"+l.Token+"/events", map[string]any{"type": "view"}), 404, "link_expired")

	// a row whose stored hash does not match the presented token is not that link (defence in depth on top of the MAC);
	// the same link re-derived under a listed secret is accepted only for the row's own expiry (BUG-1001: a link
	// shown again after a rotation), so a correctly signed token of another expiry stays refused
	l2 := h.shareLink(t, h.hoodie.ID, nil)
	h.owner(t, `UPDATE try.share_links SET token_hash = $2, expires_at = expires_at - interval '1 hour' WHERE id = $1`, l2.ID,
		hashHex("something else"))
	wantProblem(t, h.experience(t, l2.Token), 404, "link_not_found")
}

func TestConsumersIgnoreEmptyAndMalformedEvents(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)

	h.publish(t, "crm.contact.merged", map[string]any{"winner_id": uuid.New(), "merged_ids": []uuid.UUID{}}) // nothing to repoint
	h.publish(t, "crm.contact.merged", map[string]any{"merged_ids": []uuid.UUID{uuid.New()}})                // no winner: undecodable intent
	h.publish(t, "crm.contact.archived", map[string]any{"reason": "erasure"})                                // no contact
	h.publish(t, "checkout.link.completed", map[string]any{"conversation_id": 42})                           // wrong type
	h.env.Drain(t)

	if g := jsonOf[try.ShareLink](t, h.api(t, "admin", "GET", "/share-links/"+l.ID.String(), nil), 200); g.State != try.LinkActive {
		t.Fatalf("a malformed event damaged a link: %+v", g)
	}
	var dead int
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.inbox WHERE consumer LIKE 'try\_\_%' AND status = 'dead'`).Scan(&dead)
	})
	if err != nil || dead != 3 {
		t.Fatalf("dead letters = %d (err %v), want 3 (no winner, no contact, wrong type)", dead, err)
	}
}

func TestPublicRoutesNeverTrustTheBodyForTheTenant(t *testing.T) {
	// the tenant comes from the signed token only: a body or header naming another tenant changes nothing
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)
	other := testkit.NewTenant(t, h.env.DB)
	rec := h.pub(t, "POST", "/experiences/"+l.Token+"/events", map[string]any{"type": "view"}, "User-Agent", uaIPhone, "X-Tenant-ID", other.String())
	testkit.Status(t, rec, 200)
	if n := h.queryInt(t, `SELECT count(*) FROM try.sessions`); n != 1 {
		t.Fatalf("sessions in the link's tenant = %d, want 1", n)
	}
	var elsewhere int
	err := h.env.DB.InTenantReadTx(context.Background(), other, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM try.sessions`).Scan(&elsewhere)
	})
	if err != nil || elsewhere != 0 {
		t.Fatalf("sessions in the other tenant = %d (err %v)", elsewhere, err)
	}
}
