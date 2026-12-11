package closer_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeCatalogReview records what closer asked connect to flag.
type fakeCatalogReview struct {
	mu    sync.Mutex
	calls [][2]string
	refs  []contracts.ConnectionRef
}

func (f *fakeCatalogReview) FlagMetaCatalogUser(_ context.Context, userHash, ref string) ([]contracts.ConnectionRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, [2]string{userHash, ref})
	return f.refs, nil
}

// A data deletion request flags the person's Meta catalog connections (connect) for review, matched by the same user
// hash closer gives connect (MetaPrivacy.MetaUserHash); the request counts them, the status page says so, and the
// ops listing shows the request without the user id.
func TestMetaDeletionFlagsCatalogConnections(t *testing.T) {
	h := newHarness(t)
	ctx := h.ctx
	review := &fakeCatalogReview{refs: []contracts.ConnectionRef{{TenantID: h.env.Tenant}}}
	ports.Replace[contracts.MetaCatalogReview](h.env.Deps.Ports, contracts.MetaCatalogReview(review))
	mp := ports.MustGet[contracts.MetaPrivacy](h.env.Deps.Ports)
	userID := "10229876543210001"
	hash, err := mp.MetaUserHash(ctx, userID)
	if err != nil || len(hash) != 64 {
		t.Fatalf("user hash %q %v", hash, err)
	}
	if again, _ := mp.MetaUserHash(ctx, userID); again != hash {
		t.Fatal("the user hash is not stable")
	}
	if other, _ := mp.MetaUserHash(ctx, "10229876543210002"); other == hash {
		t.Fatal("two users share a hash")
	}
	if _, err := mp.MetaUserHash(ctx, ""); err == nil {
		t.Fatal("empty user id hashed")
	}
	good := channel.SignRequest(channel.SignedRequest{Algorithm: "HMAC-SHA256", UserID: userID, IssuedAt: h.env.Clock.Now().Unix()}, channel.SimulatorAppSecret)
	code, out := h.postSigned(t, closer.MetaDataDeletionPath, good)
	if code != 200 {
		t.Fatalf("callback %d %v", code, out)
	}
	conf := out["confirmation_code"].(string)
	h.env.RunJobs(t)
	// the current hash (keyed with OWLETLY_PII_PEPPER), then the legacy one (keyed with the app secret of the moment)
	// for catalogs connected before 2026-12-05; both flag the same connection, counted once
	if len(review.calls) != 2 || review.calls[0][0] != hash || review.calls[0][1] != conf ||
		review.calls[1][0] != legacyHash(channel.SimulatorAppSecret, userID) || review.calls[1][1] != conf {
		t.Fatalf("flag calls %+v (hash %s, code %s)", review.calls, hash, conf)
	}
	s := testkit.JSON[map[string]any](t, h.env.Do(t, "GET", closer.MetaDataDeletionPath+"/"+conf, "", nil, "Accept", "application/json"))
	if s["status"] != "completed" || s["catalog_flagged"] != float64(1) {
		t.Fatalf("status %v", s)
	}
	page := h.env.Do(t, "GET", closer.MetaDataDeletionPath+"/"+conf, "", nil)
	if !strings.Contains(page.Body.String(), "product catalog") {
		t.Fatalf("status page does not mention the catalog: %s", page.Body.String())
	}
	// review 2026-12-08 (P2i, NEW-16): connect disconnects the catalog at once, so the page says it was disconnected,
	// not that a review will disconnect it (Meta app review checks the deletion page against the behaviour)
	body := strings.Join(strings.Fields(page.Body.String()), " ")
	if !strings.Contains(body, "disconnected your access to it straight away") || strings.Contains(body, "reviews it with the shop and disconnects") {
		t.Fatalf("status page describes the old catalog review: %s", body)
	}
	list, err := mp.MetaDataDeletions(ctx, contracts.MetaDataDeletionQuery{Code: conf})
	if err != nil || len(list) != 1 || list[0].CatalogFlagged != 1 || list[0].ConfirmationCode != conf || list[0].Status != "completed" {
		t.Fatalf("ops listing %+v %v", list, err)
	}
	if all, _ := mp.MetaDataDeletions(ctx, contracts.MetaDataDeletionQuery{Status: "failed"}); len(all) != 0 {
		t.Fatalf("failed filter %+v", all)
	}
	if _, err := mp.MetaDataDeletions(ctx, contracts.MetaDataDeletionQuery{Status: "nope"}); err == nil {
		t.Fatal("bad status accepted")
	}
}

// legacyHash is the user hash as it was keyed before 2026-12-05 (with the Meta app secret).
func legacyHash(appSecret, userID string) string {
	m := hmac.New(sha256.New, []byte("owletly:meta:data-deletion:user:"+appSecret))
	m.Write([]byte(userID))
	return hex.EncodeToString(m.Sum(nil))
}

// pepperHash is the user hash since 2026-12-05: HMAC-SHA256(OWLETLY_PII_PEPPER, purpose label + id) (ADR-0010).
func pepperHash(pepper, userID string) string {
	m := hmac.New(sha256.New, []byte(pepper))
	m.Write([]byte("owletly:meta:user:v1|" + userID))
	return hex.EncodeToString(m.Sum(nil))
}

// The user hash connect keeps on a Meta catalog connection is keyed with OWLETLY_PII_PEPPER, not with the Meta app
// secret: rotating the app secret keeps matching the person's catalog (review finding: before, every catalog
// connected before a rotation became unmatchable). A catalog connected before the change keeps a hash keyed with the
// app secret of that time: a deletion request still matches it (legacy fallback) while that secret is configured.
func TestMetaUserHashSurvivesAppSecretRotation(t *testing.T) {
	h := newHarness(t)
	ctx := h.ctx
	review := &fakeCatalogReview{}
	ports.Replace[contracts.MetaCatalogReview](h.env.Deps.Ports, contracts.MetaCatalogReview(review))
	mp := ports.MustGet[contracts.MetaPrivacy](h.env.Deps.Ports)
	userID := "10229876543219999"
	stored, err := mp.MetaUserHash(ctx, userID) // what connect stored when the catalog was connected
	if err != nil {
		t.Fatal(err)
	}
	if stored != pepperHash(h.env.Deps.Config.PIIPepper, userID) {
		t.Fatalf("the user hash is not keyed with OWLETLY_PII_PEPPER: %s", stored)
	}
	if stored == legacyHash(channel.SimulatorAppSecret, userID) {
		t.Fatal("the user hash is still the app-secret hash")
	}
	// the operator rotates owletly's Meta app secret (closer's development fallback app here)
	rotated := "rotated-meta-app-secret-0123456789abcdef"
	if _, err := h.env.Deps.Settings.Set(ctx, nil, "closer", map[string]any{"meta_app_id": "1234567890", "meta_app_secret": rotated}, "test"); err != nil {
		t.Fatal(err)
	}
	if again, _ := mp.MetaUserHash(ctx, userID); again != stored {
		t.Fatalf("rotating the app secret changed the user hash: %s → %s", stored, again)
	}
	req := channel.SignRequest(channel.SignedRequest{Algorithm: "HMAC-SHA256", UserID: userID, IssuedAt: h.env.Clock.Now().Unix()}, rotated)
	code, out := h.postSigned(t, closer.MetaDataDeletionPath, req)
	if code != 200 {
		t.Fatalf("callback %d %v", code, out)
	}
	h.env.RunJobs(t)
	var hashes []string
	for _, c := range review.calls {
		hashes = append(hashes, c[0])
	}
	if len(hashes) != 2 || hashes[0] != stored || hashes[1] != legacyHash(rotated, userID) {
		t.Fatalf("flagged hashes %v; want the stored pepper hash %s first, then the legacy hash of the current secret", hashes, stored)
	}
	// legacy fallback: with no app secret at all no legacy hash is computed (nothing to match), the pepper hash still is
	for _, c := range review.calls {
		if c[0] == "" {
			t.Fatal("an empty hash was flagged")
		}
	}
}
