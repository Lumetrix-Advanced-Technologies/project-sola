package try

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/linktoken"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// SeedNamespace is the UUIDv5 namespace of the demo ids. Asset id = uuid.NewSHA1(SeedNamespace,
// "<tenant_id>:try-asset:<key>"), link id = "...:try-link:<key>", session id = "...:try-session:<link key>:<n>",
// so the seeder is idempotent and other seeders (or tests) can derive the same ids.
var SeedNamespace = uuid.MustParse("7a1b9c2e-4d6f-5e08-8b3a-747279736565")

// SeedAssetID is the deterministic id of a demo asset.
func SeedAssetID(tenantID uuid.UUID, key string) uuid.UUID {
	return uuid.NewSHA1(SeedNamespace, []byte(tenantID.String()+":try-asset:"+key))
}

// SeedLinkID is the deterministic id of a demo share link.
func SeedLinkID(tenantID uuid.UUID, key string) uuid.UUID {
	return uuid.NewSHA1(SeedNamespace, []byte(tenantID.String()+":try-link:"+key))
}

func seedSessionID(tenantID uuid.UUID, linkKey string, n int) uuid.UUID {
	return uuid.NewSHA1(SeedNamespace, []byte(fmt.Sprintf("%s:try-session:%s:%d", tenantID, linkKey, n)))
}

// crm's demo phones (kb/architecture/modules/crm.md: SeedPhone): +880 + operator cycling 17,18,19,15,16,13
// + "115000" + NN. Re-derived here because modules do not import each other.
var seedOperators = []string{"17", "18", "19", "15", "16", "13"}

func demoPhone(n int) string {
	return fmt.Sprintf("+880%s115000%02d", seedOperators[(n-1)%len(seedOperators)], n)
}

// seedJitter is a deterministic pseudo-random number in [0, mod) derived from a key.
func seedJitter(mod int, parts ...any) int {
	h := fnv.New32a()
	_, _ = fmt.Fprint(h, parts...)
	return int(h.Sum32() % uint32(mod))
}

const (
	sampleModelViewer = "https://modelviewer.dev/shared-assets/models/"
	sampleKhronos     = "https://raw.githubusercontent.com/KhronosGroup/glTF-Sample-Assets/main/Models/"

	seedActiveTTL   = 30 * 24 * time.Hour
	seedHistoryTTL  = 7 * 24 * time.Hour
	seedHistoryDays = 28
	seedHistoryLink = 16 // history links on top of the four demo links
	seedDemoNote    = "Demo placeholder model: replace it with a real scan of the product."
)

// seedAsset is one demo asset. The URLs are public sample models (modelviewer.dev shared assets and the
// Khronos glTF-Sample-Assets repository), checked by HEAD request when this seed was written; the seeder
// itself never touches the network (rows are inserted as already checked).
type seedAsset struct {
	key, kind, name, url, poster, contentType string
	size                                      int64
	meta                                      AssetMetadata
	status, reason                            string
}

// seedCatalogEntry is a demo product (by SKU, resolved through the Catalog port) with its assets.
type seedCatalogEntry struct {
	sku    string
	label  string
	assets []seedAsset
	// threeD is true when the page can show a 3D viewer, which drives the demo AR / rotation numbers.
	threeD bool
}

var seedEntries = []seedCatalogEntry{
	{sku: "DT-JKT-001", label: "Puffer Jacket", threeD: true, assets: []seedAsset{
		{key: "jacket-glb", kind: KindGLB, name: "Puffer jacket 3D", url: sampleModelViewer + "Astronaut.glb", contentType: "model/gltf-binary", size: 2869044,
			meta: AssetMetadata{Anchor: "floor", Scale: fptr(1), ARScale: "auto", Source: "modelviewer.dev shared assets", Note: seedDemoNote}},
		{key: "jacket-usdz", kind: KindUSDZ, name: "Puffer jacket (iPhone AR)", url: sampleModelViewer + "Astronaut.usdz", contentType: "model/vnd.usdz+zip", size: 2145297,
			meta: AssetMetadata{Anchor: "floor", ARScale: "auto", Source: "modelviewer.dev shared assets", Note: seedDemoNote}},
	}},
	{sku: "DT-HOOD-001", label: "Fleece Hoodie", threeD: true, assets: []seedAsset{
		{key: "hoodie-glb", kind: KindGLB, name: "Fleece hoodie 3D", url: sampleModelViewer + "NeilArmstrong.glb", poster: sampleModelViewer + "NeilArmstrong.webp",
			contentType: "model/gltf-binary", size: 8947140,
			meta: AssetMetadata{Anchor: "floor", Scale: fptr(1), ARScale: "auto", Source: "modelviewer.dev shared assets", Note: seedDemoNote}},
		// a broken CDN link, so the console shows what a failed check looks like
		{key: "hoodie-360", kind: KindImage360, name: "Hoodie 360 spin (black)", url: "https://cdn.dhakathreads.example/360/hoodie-black-36.jpg",
			status: StatusFailed, reason: "http_404: the server answered 404 Not Found",
			meta: AssetMetadata{Frames: 36, Note: "Upload pending: the CDN folder was renamed."}},
	}},
	{sku: "DT-3PC-002", label: "Embroidered Georgette Three-Piece", threeD: true, assets: []seedAsset{
		{key: "threepiece-glb", kind: KindGLB, name: "Three-piece 3D", url: sampleKhronos + "Corset/glTF-Binary/Corset.glb",
			poster: sampleKhronos + "Corset/screenshot/screenshot.jpg", contentType: "application/octet-stream", size: 13491364,
			meta: AssetMetadata{Anchor: "floor", Scale: fptr(1), ARScale: "auto", Source: "Khronos glTF-Sample-Assets", Note: seedDemoNote}},
	}},
	{sku: "DT-HJB-001", label: "Jersey Hijab", assets: []seedAsset{
		// a face overlay: served to customers only once the horizon flag try.face_ar is on for the workspace
		{key: "hijab-face", kind: KindFaceOverlay, name: "Hijab face try-on", url: sampleKhronos + "SunglassesKhronos/glTF-Binary/SunglassesKhronos.glb",
			poster: sampleKhronos + "SunglassesKhronos/screenshot/screenshot.jpg", contentType: "application/octet-stream", size: 371188,
			meta: AssetMetadata{Anchor: "face", Scale: fptr(1), Offset: &Vec3{}, Rotation: &Vec3{}, Source: "Khronos glTF-Sample-Assets",
				Note: "Placeholder overlay (sunglasses model) for the face-tracking horizon."}},
	}},
}

func fptr(f float64) *float64 { return &f }

// seedLinkSpec is one demo share link.
type seedLinkSpec struct {
	key     string
	entry   int // index into seedEntries
	phoneNo int // crm demo contact number, 0 = none
	channel contracts.Channel
	// active demo links are created a few days ago with a 30-day life and renewed on re-seed when they lapse;
	// history links live 7 days, some are revoked.
	active  bool
	daysAgo int
	revoked bool
}

func seedLinkSpecs() []seedLinkSpec {
	specs := []seedLinkSpec{
		{key: "demo-jacket-messenger", entry: 0, phoneNo: 1, channel: contracts.ChannelMessenger, active: true, daysAgo: 1},
		{key: "demo-hoodie-whatsapp", entry: 1, phoneNo: 4, channel: contracts.ChannelWhatsApp, active: true, daysAgo: 2},
		{key: "demo-threepiece-instagram", entry: 2, phoneNo: 2, channel: contracts.ChannelInstagram, active: true, daysAgo: 3},
		{key: "demo-hijab-web", entry: 3, channel: contracts.ChannelWeb, active: true, daysAgo: 1},
	}
	channels := []contracts.Channel{contracts.ChannelMessenger, contracts.ChannelWhatsApp, contracts.ChannelInstagram, contracts.ChannelMessenger, contracts.ChannelWeb}
	for i := 0; i < seedHistoryLink; i++ {
		s := seedLinkSpec{key: fmt.Sprintf("hist-%02d", i+1), entry: i % len(seedEntries), channel: channels[i%len(channels)],
			daysAgo: 2 + (i*7+seedJitter(5, "d", i))%(seedHistoryDays-1), revoked: i%6 == 5}
		if i%5 != 4 {
			s.phoneNo = 5 + i
		}
		specs = append(specs, s)
	}
	return specs
}

// seedSession builds the k-th demo visit of a link. All numbers derive from the keys, so a re-seed produces
// the same rows.
func seedSession(tenantID uuid.UUID, spec seedLinkSpec, entry seedCatalogEntry, linkID, productID uuid.UUID, k int, window [2]time.Time) Session {
	pick := func(what string, mod int) int { return seedJitter(mod, spec.key, k, what) }
	span := window[1].Sub(window[0])
	if span < 0 {
		span = 0
	}
	started := window[0].Add(time.Duration(float64(span) * float64(pick("t", 1000)) / 1000))
	device := DeviceMobile
	switch r := pick("dev", 100); {
	case r >= 84:
		device = DeviceDesktop
	case r >= 72:
		device = DeviceTablet
	}
	os := OSAndroid
	switch device {
	case DeviceMobile:
		if pick("os", 100) < 42 {
			os = OSiOS
		}
	case DeviceTablet:
		if pick("os", 100) < 55 {
			os = OSiOS
		}
	default:
		switch r := pick("os", 100); {
		case r < 55:
			os = OSWindows
		case r < 85:
			os = OSMacOS
		default:
			os = OSLinux
		}
	}
	s := Session{ID: seedSessionID(tenantID, spec.key, k), LinkID: linkID, ProductID: productID, StartedAt: started, Device: device, OS: os}
	dur := 18000 + pick("dur", 120000)
	if entry.threeD {
		s.Rotations = 1 + pick("rot", 9)
		if device != DeviceDesktop && pick("ar", 100) < 38 {
			s.ARLaunched, s.ARLaunches = true, 1+pick("arn", 2)
			dur += 30000
		}
	}
	ctaProb := 30
	if s.ARLaunched {
		ctaProb = 52
	}
	if pick("cta", 100) < ctaProb {
		s.CTAClicked, s.CTAClicks = true, 1+pick("ctan", 2)
		if pick("conv", 100) < 44 {
			at := started.Add(time.Duration(8+pick("convt", 50)) * time.Minute)
			s.Converted, s.ConvertedAt = true, &at
		}
	}
	s.DurationMS = dur
	s.LastEventAt = started.Add(time.Duration(dur) * time.Millisecond)
	return s
}

// Seed implements module.Seeder (tenant "Dhaka Threads Ltd."): the store name on the page, 3D / AR assets for
// four products, four clickable demo share links (their URLs are printed to the seed log) and about four
// weeks of visit history so the funnel in the console has shape. Idempotent: every row has a deterministic
// id, existing rows are left alone, and the demo links are renewed in place when they lapse. The seeder
// publishes no events and never touches the network.
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	if err := m.seedSettings(ctx, d, tenantID); err != nil {
		return err
	}
	cfg, err := m.svc.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	cat, err := ports.Get[contracts.Catalog](d.Ports)
	if err != nil {
		d.Log.Warn("try seed: no catalog provider (is stock registered?); skipping demo assets and links")
		return nil
	}
	now := d.Clock.Now()

	// products by SKU
	productIDs := make([]uuid.UUID, len(seedEntries))
	found := 0
	for i, e := range seedEntries {
		p, err := cat.GetProductBySKU(ctx, tenantID, e.sku)
		if err != nil {
			if apperr.IsNotFound(err) {
				d.Log.Warn("try seed: demo product missing from the catalog; skipping it", "sku", e.sku)
				continue
			}
			return fmt.Errorf("try seed: product %s: %w", e.sku, err)
		}
		productIDs[i] = p.ID
		found++
	}
	if found == 0 {
		d.Log.Warn("try seed: none of the demo products exist (seed stock first); skipping demo assets and links")
		return nil
	}

	// assets
	assets := 0
	err = d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		for i, e := range seedEntries {
			if productIDs[i] == uuid.Nil {
				continue
			}
			for pos, sa := range e.assets {
				a := Asset{ID: SeedAssetID(tenantID, sa.key), ProductID: productIDs[i], Kind: sa.kind, Name: sa.name, URL: sa.url, Metadata: sa.meta,
					Status: StatusReady, StatusReason: sa.reason, ContentType: sa.contentType, Position: pos, Version: 1, CreatedBy: "seed",
					CreatedAt: now.AddDate(0, 0, -seedHistoryDays), UpdatedAt: now.AddDate(0, 0, -seedHistoryDays)}
				if sa.poster != "" {
					p := sa.poster
					a.PosterURL = &p
				}
				if sa.size > 0 {
					sz := sa.size
					a.SizeBytes = &sz
				}
				checked := a.CreatedAt
				a.CheckedAt = &checked
				if sa.status != "" {
					a.Status = sa.status
				}
				if err := m.svc.st.insertAssetIfMissing(ctx, tx, tenantID, a); err != nil {
					return fmt.Errorf("asset %s: %w", sa.key, err)
				}
				assets++
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("try seed: %w", err)
	}

	// links and visit history
	var contacts contracts.Contacts
	if c, err := ports.Get[contracts.Contacts](d.Ports); err == nil {
		contacts = c
	}
	contactID := func(n int) *uuid.UUID {
		if contacts == nil || n <= 0 {
			return nil
		}
		c, err := contacts.FindByPhone(ctx, tenantID, demoPhone(n))
		if err != nil {
			return nil
		}
		id := c.ID
		return &id
	}
	sessions, links := 0, 0
	for _, spec := range seedLinkSpecs() {
		if productIDs[spec.entry] == uuid.Nil {
			continue
		}
		n, url, err := m.seedLink(ctx, d, tenantID, cfg, spec, productIDs[spec.entry], contactID(spec.phoneNo), now)
		if err != nil {
			return fmt.Errorf("try seed: link %s: %w", spec.key, err)
		}
		sessions += n
		links++
		if spec.active {
			d.Log.Info("try demo link", "name", spec.key, "product", seedEntries[spec.entry].label, "url", url)
		}
	}

	// start the per-tenant clean-up chain
	if err := d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error { return m.svc.scheduleMaintenance(ctx, tx, tenantID) }); err != nil {
		return fmt.Errorf("try seed: maintenance: %w", err)
	}
	d.Log.Info("try demo data", "assets", assets, "links", links, "visits", sessions)
	return nil
}

// seedSettings gives the demo tenant its brand on the customer page (only when nobody set one).
func (m *Module) seedSettings(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	cur, err := d.Settings.Get(ctx, &tenantID, ModuleID)
	if err != nil {
		return err
	}
	if _, ok := cur["viewer_theme"]; ok {
		return nil
	}
	// the shop's own accent, the one its checkout pages use (checkout's seeded logo_color): one shop, one colour
	// on every shopper page (BUG-0624)
	cur["viewer_theme"] = map[string]any{"brand_name": "Dhaka Threads", "primary": "#F26B0F"}
	_, err = d.Settings.Set(ctx, &tenantID, ModuleID, cur, "seed")
	return err
}

// seedLink creates (or renews) one demo link and its visits. It returns the number of visits inserted and the
// link's current URL.
func (m *Module) seedLink(ctx context.Context, d *module.Deps, tenantID uuid.UUID, cfg Settings, spec seedLinkSpec, productID uuid.UUID,
	contact *uuid.UUID, now time.Time) (int, string, error) {
	id := SeedLinkID(tenantID, spec.key)
	entry := seedEntries[spec.entry]
	url := ""
	inserted := 0
	err := d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := m.svc.st.getLink(ctx, tx, id, true)
		switch {
		case err == nil:
			// already seeded; a lapsed demo link gets a new life (and so a new URL)
			if spec.active && cur.StateAt(now) != LinkActive {
				expires := now.Add(seedActiveTTL).Truncate(time.Second)
				token := m.svc.sign.Token(id, tenantID, expires)
				if err := m.svc.st.renewLink(ctx, tx, id, expires, linktoken.Hash(token), now); err != nil {
					return err
				}
				cur.ExpiresAt = expires
			}
			if cur.StateAt(now) == LinkActive {
				url = m.svc.linkURL(cfg, m.svc.sign.Token(id, tenantID, cur.ExpiresAt.Truncate(time.Second)))
			}
			return nil
		case !apperr.IsNotFound(err) && !errors.Is(err, pgx.ErrNoRows):
			return err
		}

		ttl := seedHistoryTTL
		if spec.active {
			ttl = seedActiveTTL
		}
		created := clock.StartOfDayDhaka(now).AddDate(0, 0, -spec.daysAgo).Add(time.Duration(10+seedJitter(12, spec.key, "h"))*time.Hour +
			time.Duration(seedJitter(60, spec.key, "m"))*time.Minute).UTC()
		expires := created.Add(ttl).Truncate(time.Second)
		l := ShareLink{ID: id, ProductID: productID, ContactID: contact, Label: "Demo: " + entry.label, Channel: string(spec.channel),
			ExpiresAt: expires, CreatedBy: "seed", CreatedAt: created, UpdatedAt: created}
		l.TokenHash = linktoken.Hash(m.svc.sign.Token(id, tenantID, expires))
		// visits happen between the day the link was sent and the day it stopped working (or now)
		end := expires
		if spec.revoked {
			at := created.Add(26 * time.Hour)
			l.RevokedAt, l.RevokedReason = &at, "customer asked for a new link"
			end = at
		}
		if end.After(now) {
			end = now.Add(-time.Minute)
		}
		n := 2 + seedJitter(4, spec.key, "n")
		if spec.active {
			n = seedJitter(3, spec.key, "n") // demo links start nearly fresh: 0 to 2 visits
		}
		var first, last time.Time
		var sess []Session
		for k := 0; k < n; k++ {
			s := seedSession(tenantID, spec, entry, id, productID, k, [2]time.Time{created.Add(20 * time.Minute), end})
			if !s.StartedAt.Before(now) {
				continue
			}
			if first.IsZero() || s.StartedAt.Before(first) {
				first = s.StartedAt
			}
			if s.StartedAt.After(last) {
				last = s.StartedAt
			}
			sess = append(sess, s)
		}
		if len(sess) > 0 {
			l.OpenedAt, l.LastViewedAt, l.ViewsCount = &first, &last, len(sess)
			l.UpdatedAt = last
		}
		if err := m.svc.st.insertLink(ctx, tx, tenantID, l); err != nil {
			return err
		}
		for _, s := range sess {
			if err := m.svc.st.insertSession(ctx, tx, tenantID, s); err != nil {
				return err
			}
			inserted++
		}
		if l.StateAt(now) == LinkActive {
			url = m.svc.linkURL(cfg, m.svc.sign.Token(id, tenantID, expires))
		}
		return nil
	})
	return inserted, url, err
}
