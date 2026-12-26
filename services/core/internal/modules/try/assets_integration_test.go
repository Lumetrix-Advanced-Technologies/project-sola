package try_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/try"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

const (
	glbURL  = "https://cdn.dhakathreads.test/models/hoodie.glb"
	usdzURL = "https://cdn.dhakathreads.test/models/hoodie.usdz"
	spinURL = "https://cdn.dhakathreads.test/360/hoodie.jpg"
)

func TestAssetLifecycle(t *testing.T) {
	h := setup(t)

	// create: starts "processing" and a validation job is queued
	rec := h.api(t, "admin", "POST", "/assets", map[string]any{
		"product_id": h.hoodie.ID, "kind": "glb", "name": " Hoodie 3D ", "url": "HTTPS://CDN.dhakathreads.test/models/hoodie.glb#x",
		"poster_url": "https://cdn.dhakathreads.test/models/hoodie.jpg",
		"metadata":   map[string]any{"anchor": "floor", "scale": 1.2, "offset": map[string]any{"x": 0, "y": 0.1, "z": 0}, "rotation": map[string]any{"x": 0, "y": 90, "z": 0}},
	})
	a := testkit.StatusJSON[try.Asset](t, rec, 201)
	if a.Status != try.StatusProcessing || a.Version != 1 || a.Name != "Hoodie 3D" || a.URL != glbURL || a.Position != 0 {
		t.Fatalf("created asset = %+v", a)
	}
	if a.PosterURL == nil || *a.PosterURL != "https://cdn.dhakathreads.test/models/hoodie.jpg" || a.Metadata.Anchor != "floor" || *a.Metadata.Scale != 1.2 || a.Metadata.Rotation.Y != 90 {
		t.Fatalf("poster/metadata lost: %+v", a)
	}
	if got := h.events(t, "try.asset"); len(got) != 0 {
		t.Fatalf("no event until the check passes, got %+v", got)
	}

	// the job probes the URL and promotes the asset; try.asset.published carries the catalog payload
	if n := h.env.RunJobs(t, try.JobValidateAsset); n != 1 {
		t.Fatalf("validation jobs run = %d, want 1", n)
	}
	got := testkit.StatusJSON[try.Asset](t, h.api(t, "viewer", "GET", "/assets/"+a.ID.String(), nil), 200)
	if got.Status != try.StatusReady || got.SizeBytes == nil || *got.SizeBytes != 2_000_000 || got.ContentType != "model/gltf-binary" || got.CheckedAt == nil {
		t.Fatalf("after validation = %+v", got)
	}
	ev := h.events(t, "try.asset.")
	if len(ev) != 1 || ev[0].Type != "try.asset.published" || ev[0].Subject != a.ID.String() {
		t.Fatalf("events = %+v", ev)
	}
	for k, want := range map[string]any{"asset_id": a.ID.String(), "product_id": h.hoodie.ID.String(), "kind": "glb"} {
		if ev[0].Data[k] != want {
			t.Errorf("try.asset.published payload %s = %v, want %v (payload %v)", k, ev[0].Data[k], want, ev[0].Data)
		}
	}
	if probed := h.prober.probed(); len(probed) != 1 || probed[0] != glbURL {
		t.Fatalf("probed %v", probed)
	}
	req := h.prober.calls[0]
	if req.Kind != "glb" || req.MaxBytes != 20*1024*1024 || req.Timeout != 8*time.Second {
		t.Fatalf("probe request = %+v: the size cap and timeout come from the settings", req)
	}

	// a no-op edit (name only) keeps the verdict and does not re-probe or re-publish
	p := testkit.StatusJSON[try.Asset](t, h.api(t, "admin", "PATCH", "/assets/"+a.ID.String(), map[string]any{"name": "Hoodie (black)", "position": 3}), 200)
	if p.Status != try.StatusReady || p.Name != "Hoodie (black)" || p.Position != 3 || p.Version != 2 {
		t.Fatalf("patched = %+v", p)
	}
	h.env.RunJobs(t, try.JobValidateAsset)
	if n := len(h.events(t, "try.asset.")); n != 1 {
		t.Fatalf("events after a name edit = %d, want 1", n)
	}

	// a URL change sends it back through validation
	p = testkit.StatusJSON[try.Asset](t, h.api(t, "admin", "PATCH", "/assets/"+a.ID.String(), map[string]any{"url": "https://cdn.dhakathreads.test/models/hoodie-v2.glb"}), 200)
	if p.Status != try.StatusProcessing || p.SizeBytes != nil || p.CheckedAt != nil || p.Version != 3 {
		t.Fatalf("after a URL change = %+v", p)
	}
	h.env.RunJobs(t, try.JobValidateAsset)
	if p := testkit.StatusJSON[try.Asset](t, h.api(t, "viewer", "GET", "/assets/"+a.ID.String(), nil), 200); p.Status != try.StatusReady {
		t.Fatalf("revalidated = %+v", p)
	}
	if n := count(h.events(t, "try.asset."), "try.asset.published"); n != 2 {
		t.Fatalf("published events = %d, want 2 (processing -> ready twice)", n)
	}

	// clearing the poster with an explicit null
	p = testkit.StatusJSON[try.Asset](t, h.api(t, "admin", "PATCH", "/assets/"+a.ID.String(), map[string]any{"poster_url": nil}), 200)
	if p.PosterURL != nil {
		t.Fatalf("poster not cleared: %+v", p.PosterURL)
	}

	// delete
	testkit.Status(t, h.api(t, "admin", "DELETE", "/assets/"+a.ID.String(), nil), 204)
	testkit.Problem(t, h.api(t, "viewer", "GET", "/assets/"+a.ID.String(), nil), 404, "not_found")
	testkit.Problem(t, h.api(t, "admin", "DELETE", "/assets/"+a.ID.String(), nil), 404, "not_found")
}

func TestAssetValidationRejects(t *testing.T) {
	h := setup(t)
	good := map[string]any{"product_id": h.hoodie.ID, "kind": "glb", "url": glbURL}
	with := func(kv map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range good {
			out[k] = v
		}
		for k, v := range kv {
			if v == nil {
				delete(out, k)
				continue
			}
			out[k] = v
		}
		return out
	}
	cases := []struct {
		name  string
		body  map[string]any
		field string
		code  string
	}{
		{"missing product", with(map[string]any{"product_id": nil}), "product_id", "required"},
		{"unknown product", with(map[string]any{"product_id": uuid.NewString()}), "product_id", "not_found"},
		{"bad kind", with(map[string]any{"kind": "mp4"}), "kind", "invalid"},
		{"missing kind", with(map[string]any{"kind": nil}), "kind", "invalid"},
		{"missing url", with(map[string]any{"url": nil}), "url", "required"},
		{"http url", with(map[string]any{"url": "http://cdn.dhakathreads.test/a.glb"}), "url", "url_scheme"},
		{"private ip", with(map[string]any{"url": "https://10.0.0.5/a.glb"}), "url", "url_host"},
		{"metadata ip", with(map[string]any{"url": "https://169.254.169.254/latest"}), "url", "url_host"},
		{"wrong extension", with(map[string]any{"url": "https://cdn.dhakathreads.test/a.usdz"}), "url", "url_extension"},
		{"poster not image", with(map[string]any{"poster_url": "https://cdn.dhakathreads.test/a.glb"}), "poster_url", "url_extension"},
		{"bad anchor", with(map[string]any{"metadata": map[string]any{"anchor": "ceiling"}}), "metadata.anchor", "invalid"},
		{"scale out of range", with(map[string]any{"metadata": map[string]any{"scale": 500}}), "metadata.scale", "out_of_range"},
		{"negative position", with(map[string]any{"position": -1}), "position", "out_of_range"},
		{"long name", with(map[string]any{"name": strings.Repeat("n", 121)}), "name", "too_long"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.api(t, "admin", "POST", "/assets", tc.body)
			testkit.Problem(t, rec, 400, "validation_failed")
			if !strings.Contains(rec.Body.String(), `"`+tc.field+`"`) || !strings.Contains(rec.Body.String(), `"`+tc.code+`"`) {
				t.Fatalf("expected field %s code %s in %s", tc.field, tc.code, rec.Body.String())
			}
		})
	}
	// unknown JSON members are rejected, not silently dropped (the metadata document is a closed contract)
	testkit.Status(t, h.api(t, "admin", "POST", "/assets", with(map[string]any{"metadata": map[string]any{"evil": 1}})), 400)
	testkit.Status(t, h.api(t, "admin", "POST", "/assets", with(map[string]any{"status": "ready"})), 400)
	if n := h.queryInt(t, `SELECT count(*) FROM try.assets`); n != 0 {
		t.Fatalf("%d assets were stored by rejected requests", n)
	}
}

func TestAssetUniquenessLimitsAndKinds(t *testing.T) {
	h := setup(t)
	h.createAsset(t, h.hoodie.ID, "glb", glbURL)

	// the same file twice as the same kind -> 409; as another kind it is fine (a glb can also be a face overlay)
	testkit.Problem(t, h.api(t, "admin", "POST", "/assets", map[string]any{"product_id": h.hoodie.ID, "kind": "glb", "url": glbURL}), 409, "asset_exists")
	testkit.Status(t, h.api(t, "admin", "POST", "/assets", map[string]any{"product_id": h.hoodie.ID, "kind": "face_overlay", "url": glbURL}), 201)
	// another product may use the same URL
	testkit.Status(t, h.api(t, "admin", "POST", "/assets", map[string]any{"product_id": h.jacket.ID, "kind": "glb", "url": glbURL}), 201)

	// positions are assigned in order when omitted
	a2 := h.createAsset(t, h.hoodie.ID, "usdz", usdzURL)
	if a2.Position != 2 {
		t.Fatalf("auto position = %d, want 2 (after 0 and 1)", a2.Position)
	}

	// max_assets_per_product
	h.set(t, map[string]any{"max_assets_per_product": 3})
	testkit.Problem(t, h.api(t, "admin", "POST", "/assets", map[string]any{"product_id": h.hoodie.ID, "kind": "image360", "url": spinURL}), 422, "asset_limit")

	// a URL edit that collides with a sibling of the same kind is a conflict too
	b := h.createAsset(t, h.jacket.ID, "usdz", usdzURL)
	c := h.createAsset(t, h.jacket.ID, "usdz", "https://cdn.dhakathreads.test/models/other.usdz")
	testkit.Problem(t, h.api(t, "admin", "PATCH", "/assets/"+c.ID.String(), map[string]any{"url": usdzURL}), 409, "asset_exists")
	_ = b
}

func TestAssetKindsAreSettingControlled(t *testing.T) {
	h := setup(t)
	h.set(t, map[string]any{"enabled_kinds": []any{"glb", "image360"}})
	rec := h.api(t, "admin", "POST", "/assets", map[string]any{"product_id": h.hoodie.ID, "kind": "usdz", "url": usdzURL})
	testkit.Status(t, rec, 400)
	if !strings.Contains(rec.Body.String(), "kind_disabled") {
		t.Fatalf("body: %s", rec.Body.String())
	}
	testkit.Status(t, h.api(t, "admin", "POST", "/assets", map[string]any{"product_id": h.hoodie.ID, "kind": "glb", "url": glbURL}), 201)
}

func TestAssetHostAllowlist(t *testing.T) {
	h := setup(t)
	h.set(t, map[string]any{"asset_host_allowlist": []any{"*.dhakathreads.test", "assets.partner.test"}})
	body := func(u string) map[string]any {
		return map[string]any{"product_id": h.hoodie.ID, "kind": "glb", "url": u}
	}
	testkit.Status(t, h.api(t, "admin", "POST", "/assets", body("https://cdn.dhakathreads.test/a.glb")), 201)
	testkit.Status(t, h.api(t, "admin", "POST", "/assets", body("https://assets.partner.test/a.glb")), 201)
	rec := h.api(t, "admin", "POST", "/assets", body("https://evil.test/a.glb"))
	testkit.Status(t, rec, 400)
	if !strings.Contains(rec.Body.String(), "url_host_not_allowed") {
		t.Fatalf("body: %s", rec.Body.String())
	}
	// the allowlist is passed to the checker too
	h.env.RunJobs(t, try.JobValidateAsset)
	for _, c := range h.prober.calls {
		if len(c.Allow) != 2 {
			t.Fatalf("probe request lacks the allowlist: %+v", c)
		}
	}
}

func TestAssetProbeFailureAndRetry(t *testing.T) {
	h := setup(t)

	// permanent failure: failed at once, with a reason, and try.asset.failed
	bad := "https://cdn.dhakathreads.test/models/missing.glb"
	h.prober.on(bad, failed(try.ReasonContentType, 200, false))
	a := h.createAsset(t, h.hoodie.ID, "glb", bad)
	h.env.RunJobs(t, try.JobValidateAsset)
	got := testkit.StatusJSON[try.Asset](t, h.api(t, "viewer", "GET", "/assets/"+a.ID.String(), nil), 200)
	if got.Status != try.StatusFailed || !strings.HasPrefix(got.StatusReason, try.ReasonContentType) {
		t.Fatalf("asset = %+v", got)
	}
	ev := h.events(t, "try.asset.failed")
	if len(ev) != 1 || ev[0].Data["asset_id"] != a.ID.String() || ev[0].Data["product_id"] != h.hoodie.ID.String() || ev[0].Data["reason"] != try.ReasonContentType {
		t.Fatalf("failed event = %+v", ev)
	}

	// transient failure: retried by the queue, then ready
	flaky := "https://cdn.dhakathreads.test/models/flaky.glb"
	ok := try.ProbeResult{OK: true, Status: 200, ContentType: "model/gltf-binary"}
	h.prober.on(flaky, failed(try.ReasonTimeout, 0, true), failed("http_503", 503, true), ok)
	f := h.createAsset(t, h.jacket.ID, "glb", flaky)
	for i := 0; i < 3; i++ {
		h.env.RunJobs(t, try.JobValidateAsset)
		h.advance(10 * time.Minute) // past the queue's backoff
	}
	got = testkit.StatusJSON[try.Asset](t, h.api(t, "viewer", "GET", "/assets/"+f.ID.String(), nil), 200)
	if got.Status != try.StatusReady {
		t.Fatalf("flaky asset = %+v after retries", got)
	}
	if n := len(h.prober.probed()); n != 1+3 {
		t.Fatalf("probe calls = %d, want 4 (1 + 3 attempts)", n)
	}
	if n := count(h.events(t, "try.asset."), "try.asset.failed"); n != 1 {
		t.Fatalf("a transient failure that heals must not publish try.asset.failed (got %d failed events)", n)
	}

	// persistent transient failure: the last attempt fails the asset instead of leaving it processing forever
	down := "https://cdn.dhakathreads.test/models/down.usdz"
	h.prober.on(down, failed(try.ReasonTimeout, 0, true))
	d := h.createAsset(t, h.jacket.ID, "usdz", down)
	for i := 0; i < 6; i++ {
		h.env.RunJobs(t, try.JobValidateAsset)
		h.advance(30 * time.Minute)
	}
	got = testkit.StatusJSON[try.Asset](t, h.api(t, "viewer", "GET", "/assets/"+d.ID.String(), nil), 200)
	if got.Status != try.StatusFailed || !strings.HasPrefix(got.StatusReason, try.ReasonTimeout) {
		t.Fatalf("persistently unreachable asset = %+v", got)
	}
}

func TestAssetEditedWhileProbing(t *testing.T) {
	// The probe takes seconds, and the validation job still holds the queue's unique key while it runs, so the
	// validation job a concurrent URL edit asks for is deduplicated away. The verdict about the OLD url must
	// not mark the new url ready, and the new url must still get checked (it must not stay "processing").
	h := setup(t)
	a := h.createAsset(t, h.hoodie.ID, "glb", glbURL)
	newURL := "https://cdn.dhakathreads.test/models/replacement.glb"
	h.prober.on(glbURL, failed("http_404", 404, false)) // the old url is dead; the new one is fine
	h.prober.hook = func(req try.ProbeRequest) {
		if req.URL == glbURL {
			testkit.Status(t, h.api(t, "admin", "PATCH", "/assets/"+a.ID.String(), map[string]any{"url": newURL}), 200)
		}
	}
	h.env.RunJobs(t, try.JobValidateAsset)

	got := testkit.StatusJSON[try.Asset](t, h.api(t, "viewer", "GET", "/assets/"+a.ID.String(), nil), 200)
	if got.Status != try.StatusReady || got.URL != newURL {
		t.Fatalf("asset = %+v, want ready on the new url", got)
	}
	if probed := h.prober.probed(); len(probed) != 2 || probed[0] != glbURL || probed[1] != newURL {
		t.Fatalf("probed %v: the old url, then the new one in the same run", probed)
	}
	if n := count(h.events(t, "try.asset."), "try.asset.failed"); n != 0 {
		t.Fatalf("the stale verdict about the old url published %d failed event(s)", n)
	}
	if n := count(h.events(t, "try.asset."), "try.asset.published"); n != 1 {
		t.Fatalf("published events = %d, want 1", n)
	}
}

func TestAssetOptimisticLock(t *testing.T) {
	h := setup(t)
	a := h.createAsset(t, h.hoodie.ID, "glb", glbURL)
	testkit.Status(t, h.api(t, "admin", "PATCH", "/assets/"+a.ID.String(), map[string]any{"name": "one", "version": 1}), 200)
	testkit.Problem(t, h.api(t, "admin", "PATCH", "/assets/"+a.ID.String(), map[string]any{"name": "two", "version": 1}), 409, "version_conflict")
	testkit.Status(t, h.api(t, "admin", "PATCH", "/assets/"+a.ID.String(), map[string]any{"name": "two", "version": 2}), 200)
	// PATCH validates what it receives
	rec := h.api(t, "admin", "PATCH", "/assets/"+a.ID.String(), map[string]any{"metadata": map[string]any{"anchor": "face"}})
	testkit.Status(t, rec, 400)
	rec = h.api(t, "admin", "PATCH", "/assets/"+a.ID.String(), map[string]any{"kind": "usdz"})
	testkit.Status(t, rec, 400) // the kind is fixed for life: it is not a PATCH field
}

func TestAssetProbingOff(t *testing.T) {
	h := setup(t)
	h.set(t, map[string]any{"probe_assets": false})
	a := h.createAsset(t, h.hoodie.ID, "glb", glbURL)
	if a.Status != try.StatusReady || a.CheckedAt == nil {
		t.Fatalf("with probing off an asset is ready at once: %+v", a)
	}
	if got := count(h.events(t, "try.asset."), "try.asset.published"); got != 1 {
		t.Fatalf("published events = %d, want 1", got)
	}
	if n := h.env.RunJobs(t, try.JobValidateAsset); n != 0 {
		t.Fatalf("%d validation jobs ran with probing off", n)
	}
	if len(h.prober.probed()) != 0 {
		t.Fatal("the checker was called with probing off")
	}
	// the explicit validate endpoint says so instead of pretending
	testkit.Problem(t, h.api(t, "admin", "POST", "/assets/"+a.ID.String()+"/validate", nil), 422, "probe_disabled")
	// a URL edit stays ready too
	p := testkit.StatusJSON[try.Asset](t, h.api(t, "admin", "PATCH", "/assets/"+a.ID.String(), map[string]any{"url": "https://cdn.dhakathreads.test/models/new.glb"}), 200)
	if p.Status != try.StatusReady {
		t.Fatalf("edited with probing off = %+v", p)
	}
}

func TestAssetPendingJobWhenProbingIsSwitchedOff(t *testing.T) {
	// an operator turns probing off while checks are queued: the queued assets are promoted without a network call
	h := setup(t)
	a := h.createAsset(t, h.hoodie.ID, "glb", glbURL)
	if a.Status != try.StatusProcessing {
		t.Fatalf("setup: %+v", a)
	}
	h.set(t, map[string]any{"probe_assets": false})
	h.env.RunJobs(t, try.JobValidateAsset)
	got := testkit.StatusJSON[try.Asset](t, h.api(t, "viewer", "GET", "/assets/"+a.ID.String(), nil), 200)
	if got.Status != try.StatusReady || len(h.prober.probed()) != 0 {
		t.Fatalf("asset = %+v probes %v", got, h.prober.probed())
	}
	if n := count(h.events(t, "try.asset."), "try.asset.published"); n != 1 {
		t.Fatalf("published events = %d, want 1", n)
	}
}

func TestAssetValidateEndpoint(t *testing.T) {
	h := setup(t)
	a := h.readyAsset(t, h.hoodie.ID, "glb", glbURL)

	// the origin goes away: an on-demand check flips ready -> failed and says why
	h.prober.on(glbURL, failed("http_404", 404, false))
	rec := h.api(t, "admin", "POST", "/assets/"+a.ID.String()+"/validate", nil)
	var out struct {
		Asset try.Asset `json:"asset"`
		Probe struct {
			OK     bool   `json:"ok"`
			Status int    `json:"http_status"`
			Reason string `json:"reason"`
		} `json:"probe"`
	}
	out = testkit.StatusJSON[struct {
		Asset try.Asset `json:"asset"`
		Probe struct {
			OK     bool   `json:"ok"`
			Status int    `json:"http_status"`
			Reason string `json:"reason"`
		} `json:"probe"`
	}](t, rec, 200)
	if out.Asset.Status != try.StatusFailed || out.Probe.OK || out.Probe.Reason != "http_404" || out.Probe.Status != 404 {
		t.Fatalf("validate = %+v", out)
	}
	// an on-demand check does not retry transient errors: it fails the asset (the caller is waiting for a verdict)
	h.prober.on(glbURL, failed(try.ReasonTimeout, 0, true))
	out2 := testkit.StatusJSON[struct {
		Asset try.Asset `json:"asset"`
	}](t, h.api(t, "admin", "POST", "/assets/"+a.ID.String()+"/validate", nil), 200)
	if out2.Asset.Status != try.StatusFailed {
		t.Fatalf("validate on a timeout = %+v", out2.Asset)
	}
	// and heals when the origin comes back
	h.prober.on(glbURL, try.ProbeResult{OK: true, Status: 200, ContentType: "model/gltf-binary"})
	out3 := testkit.StatusJSON[struct {
		Asset try.Asset `json:"asset"`
	}](t, h.api(t, "admin", "POST", "/assets/"+a.ID.String()+"/validate", nil), 200)
	if out3.Asset.Status != try.StatusReady {
		t.Fatalf("validate after recovery = %+v", out3.Asset)
	}
	if n := count(h.events(t, "try.asset."), "try.asset.published"); n != 2 {
		t.Fatalf("published events = %d, want 2 (first ready + recovery)", n)
	}
	testkit.Problem(t, h.api(t, "admin", "POST", "/assets/"+uuid.NewString()+"/validate", nil), 404, "not_found")
}

func TestAssetListFiltersAndPaging(t *testing.T) {
	h := setup(t)
	var ids []uuid.UUID
	for i, kind := range []string{"glb", "usdz", "image360", "glb"} {
		prod := h.hoodie.ID
		if i == 3 {
			prod = h.jacket.ID
		}
		ext := map[string]string{"glb": ".glb", "usdz": ".usdz", "image360": ".jpg"}[kind]
		a := h.createAsset(t, prod, kind, "https://cdn.dhakathreads.test/m/"+kind+string(rune('a'+i))+ext)
		ids = append(ids, a.ID)
		h.advance(time.Second)
	}
	h.env.RunJobs(t, try.JobValidateAsset)

	list := func(q string) httpx.Page[try.Asset] {
		return testkit.StatusJSON[httpx.Page[try.Asset]](t, h.api(t, "viewer", "GET", "/assets"+q, nil), 200)
	}
	if got := list("").Data; len(got) != 4 || got[0].ID != ids[3] || got[3].ID != ids[0] {
		t.Fatalf("default order must be newest first: %v", got)
	}
	if got := list("?product_id=" + h.jacket.ID.String()).Data; len(got) != 1 || got[0].ID != ids[3] {
		t.Fatalf("product filter: %v", got)
	}
	if got := list("?kind=glb").Data; len(got) != 2 {
		t.Fatalf("kind filter: %v", got)
	}
	if got := list("?status=ready").Data; len(got) != 4 {
		t.Fatalf("status filter: %v", got)
	}
	if got := list("?status=failed").Data; len(got) != 0 {
		t.Fatalf("status filter: %v", got)
	}
	// keyset paging walks every row exactly once
	seen := map[uuid.UUID]bool{}
	cursor := ""
	for i := 0; i < 5; i++ {
		q := "?limit=3"
		if cursor != "" {
			q += "&cursor=" + cursor
		}
		pg := list(q)
		for _, a := range pg.Data {
			if seen[a.ID] {
				t.Fatalf("asset %s listed twice", a.ID)
			}
			seen[a.ID] = true
		}
		if pg.NextCursor == "" {
			break
		}
		cursor = pg.NextCursor
	}
	if len(seen) != 4 {
		t.Fatalf("paging saw %d assets, want 4", len(seen))
	}
	for _, bad := range []string{"?kind=mp4", "?status=bogus", "?product_id=nope", "?cursor=!!!", "?limit=0", "?limit=999"} {
		if rec := h.api(t, "viewer", "GET", "/assets"+bad, nil); rec.Code != 400 {
			t.Errorf("GET /assets%s = %d, want 400", bad, rec.Code)
		}
	}
}

func TestAssetPermissions(t *testing.T) {
	h := setup(t)
	a := h.createAsset(t, h.hoodie.ID, "glb", glbURL)
	create := map[string]any{"product_id": h.hoodie.ID, "kind": "usdz", "url": usdzURL}

	type call struct{ method, path string }
	writes := []call{{"POST", "/assets"}, {"PATCH", "/assets/" + a.ID.String()}, {"DELETE", "/assets/" + a.ID.String()}, {"POST", "/assets/" + a.ID.String() + "/validate"}}
	reads := []call{{"GET", "/assets"}, {"GET", "/assets/" + a.ID.String()}, {"GET", "/share-links"}, {"GET", "/sessions"}, {"GET", "/analytics"}, {"GET", "/meta"}}

	// no credential
	for _, c := range append(append([]call{}, writes...), reads...) {
		if rec := h.env.Do(t, c.method, apiBase+c.path, "", create); rec.Code != 401 {
			t.Errorf("%s %s without a token = %d, want 401", c.method, c.path, rec.Code)
		}
	}
	// viewer reads everything, writes nothing; warehouse and sales hold no try.* write permission either
	for _, role := range []string{"viewer", "warehouse", "sales", "accountant"} {
		for _, c := range writes {
			if rec := h.api(t, role, c.method, c.path, create); rec.Code != 403 {
				t.Errorf("%s %s %s = %d, want 403", role, c.method, c.path, rec.Code)
			}
		}
		for _, c := range reads {
			if rec := h.api(t, role, c.method, c.path, nil); rec.Code != 200 {
				t.Errorf("%s %s %s = %d, want 200", role, c.method, c.path, rec.Code)
			}
		}
	}
	// the marketer role owns try.*
	testkit.Status(t, h.api(t, "marketer", "POST", "/assets", create), 201)
	// created_by records who did it
	got := testkit.StatusJSON[httpx.Page[try.Asset]](t, h.api(t, "viewer", "GET", "/assets", nil), 200)
	for _, a := range got.Data {
		if a.CreatedBy == "" {
			t.Errorf("asset %s has no created_by", a.ID)
		}
	}
}

func TestAssetsAreTenantIsolated(t *testing.T) {
	h := setup(t)
	a := h.createAsset(t, h.hoodie.ID, "glb", glbURL)
	l := h.shareLink(t, h.hoodie.ID, nil)
	h.visit(t, l.Token, map[string]any{"type": "view"}, uaIPhone)

	other := testkit.NewTenant(t, h.env.DB)
	tok := h.env.TokenFor(t, other, uuid.New(), "owner")
	do := func(method, path string) int {
		var body any
		switch {
		case method == "PATCH":
			body = map[string]any{"name": "x"}
		case method == "POST":
			body = map[string]any{"reason": "x"}
		}
		return h.env.Do(t, method, apiBase+path, tok, body).Code
	}
	if page := testkit.StatusJSON[httpx.Page[try.Asset]](t, h.env.Do(t, "GET", apiBase+"/assets", tok, nil), 200); len(page.Data) != 0 {
		t.Fatalf("tenant leak: %d assets", len(page.Data))
	}
	if page := testkit.StatusJSON[httpx.Page[try.ShareLink]](t, h.env.Do(t, "GET", apiBase+"/share-links", tok, nil), 200); len(page.Data) != 0 {
		t.Fatalf("tenant leak: %d links", len(page.Data))
	}
	if page := testkit.StatusJSON[httpx.Page[try.Session]](t, h.env.Do(t, "GET", apiBase+"/sessions", tok, nil), 200); len(page.Data) != 0 {
		t.Fatalf("tenant leak: %d sessions", len(page.Data))
	}
	for _, c := range []struct{ m, p string }{{"GET", "/assets/" + a.ID.String()}, {"PATCH", "/assets/" + a.ID.String()}, {"DELETE", "/assets/" + a.ID.String()},
		{"GET", "/share-links/" + l.ID.String()}, {"POST", "/share-links/" + l.ID.String() + "/revoke"}} {
		if got := do(c.m, c.p); got != 404 {
			t.Errorf("other tenant %s %s = %d, want 404", c.m, c.p, got)
		}
	}
	// the other tenant's analytics are empty, and the other tenant cannot attach assets to our product
	an := testkit.StatusJSON[try.Analytics](t, h.env.Do(t, "GET", apiBase+"/analytics", tok, nil), 200)
	if an.Totals.Views != 0 || len(an.Products) != 0 {
		t.Fatalf("analytics leak: %+v", an.Totals)
	}

	// and the database itself enforces it: outside a tenant transaction the runtime role sees nothing
	var n int
	err := h.env.DB.InTenantReadTx(context.Background(), other, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM try.assets) + (SELECT count(*) FROM try.share_links) + (SELECT count(*) FROM try.sessions)`).Scan(&n)
	})
	if err != nil || n != 0 {
		t.Fatalf("RLS: other tenant sees %d rows (err %v)", n, err)
	}
}
