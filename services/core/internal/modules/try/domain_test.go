package try

import (
	"encoding/json"
	"io/fs"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
)

func fieldCodes(fes []apperr.FieldError) map[string]string {
	out := map[string]string{}
	for _, f := range fes {
		out[f.Field] = f.Code
	}
	return out
}

func TestKinds(t *testing.T) {
	for _, k := range Kinds {
		if !KindValid(k) {
			t.Errorf("KindValid(%q) = false", k)
		}
	}
	for _, k := range []string{"", "GLB", "gltf", "video", " glb"} {
		if KindValid(k) {
			t.Errorf("KindValid(%q) = true", k)
		}
	}
	overlay := map[string]bool{KindFaceOverlay: true, KindWristOverlay: true, KindEarOverlay: true}
	for _, k := range Kinds {
		if IsOverlayKind(k) != overlay[k] {
			t.Errorf("IsOverlayKind(%q) = %v", k, IsOverlayKind(k))
		}
	}
	if len(Anchors(KindImage360)) != 0 || len(Anchors(KindGLB)) != 2 {
		t.Errorf("anchors: 360=%v glb=%v", Anchors(KindImage360), Anchors(KindGLB))
	}
	// Anchors returns a copy: callers cannot corrupt the table
	a := Anchors(KindGLB)
	a[0] = "ceiling"
	if Anchors(KindGLB)[0] != "floor" {
		t.Error("Anchors leaked the internal slice")
	}
}

func TestValidateAssetURL(t *testing.T) {
	long := "https://cdn.shop.example/" + strings.Repeat("a", 2100) + ".glb"
	tests := []struct {
		name  string
		raw   string
		kind  string
		role  urlRole
		allow []string
		want  string // normalised URL when ok
		code  string // error code when rejected
	}{
		{name: "plain glb", raw: "https://cdn.shop.example/models/hoodie.glb", kind: KindGLB, want: "https://cdn.shop.example/models/hoodie.glb"},
		{name: "host lower-cased, fragment dropped, query kept", raw: "HTTPS://CDN.Shop.EXAMPLE/m/a.glb?sig=abc#top", kind: KindGLB, want: "https://cdn.shop.example/m/a.glb?sig=abc"},
		{name: "surrounding space trimmed", raw: "  https://cdn.shop.example/a.usdz ", kind: KindUSDZ, want: "https://cdn.shop.example/a.usdz"},
		{name: "trailing dot host", raw: "https://cdn.shop.example./a.glb", kind: KindGLB, want: "https://cdn.shop.example/a.glb"},
		{name: "explicit 443 is normalised away", raw: "https://cdn.shop.example:443/a.glb", kind: KindGLB, want: "https://cdn.shop.example/a.glb"},
		{name: "no extension (signed url) ok", raw: "https://cdn.shop.example/download/8f3a", kind: KindGLB, want: "https://cdn.shop.example/download/8f3a"},
		{name: "image360 jpg", raw: "https://cdn.shop.example/spin.JPG", kind: KindImage360, want: "https://cdn.shop.example/spin.JPG"},
		{name: "overlay png", raw: "https://cdn.shop.example/glasses.png", kind: KindFaceOverlay, want: "https://cdn.shop.example/glasses.png"},
		{name: "overlay glb", raw: "https://cdn.shop.example/glasses.glb", kind: KindEarOverlay, want: "https://cdn.shop.example/glasses.glb"},
		{name: "poster jpg", raw: "https://cdn.shop.example/p.jpg", kind: KindGLB, role: rolePoster, want: "https://cdn.shop.example/p.jpg"},
		{name: "allowlist exact", raw: "https://cdn.shop.example/a.glb", kind: KindGLB, allow: []string{"cdn.shop.example"}, want: "https://cdn.shop.example/a.glb"},
		{name: "allowlist wildcard", raw: "https://eu.cdn.shop.example/a.glb", kind: KindGLB, allow: []string{"*.shop.example"}, want: "https://eu.cdn.shop.example/a.glb"},

		{name: "empty", raw: "", kind: KindGLB, code: "required"},
		{name: "blank", raw: "   ", kind: KindGLB, code: "required"},
		{name: "http", raw: "http://cdn.shop.example/a.glb", kind: KindGLB, code: "url_scheme"},
		{name: "ftp", raw: "ftp://cdn.shop.example/a.glb", kind: KindGLB, code: "url_scheme"},
		{name: "javascript", raw: "javascript:alert(1)", kind: KindGLB, code: "invalid"},
		{name: "data uri", raw: "data:model/gltf-binary;base64,AAAA", kind: KindGLB, code: "invalid"},
		{name: "scheme-less", raw: "cdn.shop.example/a.glb", kind: KindGLB, code: "url_scheme"},
		{name: "credentials", raw: "https://user:pw@cdn.shop.example/a.glb", kind: KindGLB, code: "url_credentials"},
		{name: "user only", raw: "https://user@cdn.shop.example/a.glb", kind: KindGLB, code: "url_credentials"},
		{name: "odd port", raw: "https://cdn.shop.example:8443/a.glb", kind: KindGLB, code: "url_port"},
		{name: "ipv4 literal", raw: "https://203.0.113.9/a.glb", kind: KindGLB, code: "url_host"},
		{name: "loopback ip", raw: "https://127.0.0.1/a.glb", kind: KindGLB, code: "url_host"},
		{name: "metadata ip", raw: "https://169.254.169.254/latest/meta-data", kind: KindGLB, code: "url_host"},
		{name: "ipv6 literal", raw: "https://[::1]/a.glb", kind: KindGLB, code: "url_host"},
		{name: "localhost", raw: "https://localhost/a.glb", kind: KindGLB, code: "url_host"},
		{name: "single label", raw: "https://intranet/a.glb", kind: KindGLB, code: "url_host"},
		{name: ".local", raw: "https://printer.local/a.glb", kind: KindGLB, code: "url_host"},
		{name: ".internal", raw: "https://models.internal/a.glb", kind: KindGLB, code: "url_host"},
		{name: ".localhost", raw: "https://a.localhost/a.glb", kind: KindGLB, code: "url_host"},
		{name: "underscore host", raw: "https://my_cdn.shop.example/a.glb", kind: KindGLB, code: "url_host"},
		{name: "unicode host", raw: "https://বাজার.com/a.glb", kind: KindGLB, code: "url_host"},
		{name: "hyphen edge label", raw: "https://-cdn.shop.example/a.glb", kind: KindGLB, code: "url_host"},
		{name: "empty label", raw: "https://cdn..shop.example/a.glb", kind: KindGLB, code: "url_host"},
		{name: "not in allowlist", raw: "https://evil.example/a.glb", kind: KindGLB, allow: []string{"cdn.shop.example"}, code: "url_host_not_allowed"},
		{name: "wildcard needs a subdomain", raw: "https://shop.example/a.glb", kind: KindGLB, allow: []string{"*.shop.example"}, code: "url_host_not_allowed"},
		{name: "suffix lookalike", raw: "https://evilshop.example/a.glb", kind: KindGLB, allow: []string{"*.shop.example"}, code: "url_host_not_allowed"},
		{name: "wrong extension glb", raw: "https://cdn.shop.example/a.usdz", kind: KindGLB, code: "url_extension"},
		{name: "html as model", raw: "https://cdn.shop.example/a.html", kind: KindGLB, code: "url_extension"},
		{name: "model as 360", raw: "https://cdn.shop.example/a.glb", kind: KindImage360, code: "url_extension"},
		{name: "poster must be image", raw: "https://cdn.shop.example/a.glb", kind: KindGLB, role: rolePoster, code: "url_extension"},
		{name: "space inside", raw: "https://cdn.shop.example/my model.glb", kind: KindGLB, code: "invalid"},
		{name: "newline inside", raw: "https://cdn.shop.example/a.glb\nHost: x", kind: KindGLB, code: "invalid"},
		{name: "too long", raw: long, kind: KindGLB, code: "too_long"},
		{name: "opaque", raw: "https:cdn.shop.example/a.glb", kind: KindGLB, code: "invalid"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, fe := ValidateAssetURL("url", tc.raw, tc.kind, tc.role, tc.allow)
			if tc.code != "" {
				if fe == nil {
					t.Fatalf("accepted %q as %q, want error %s", tc.raw, got, tc.code)
				}
				if fe.Code != tc.code {
					t.Fatalf("code = %s (%s), want %s", fe.Code, fe.Message, tc.code)
				}
				if fe.Field != "url" {
					t.Fatalf("field = %q", fe.Field)
				}
				return
			}
			if fe != nil {
				t.Fatalf("rejected %q: %s (%s)", tc.raw, fe.Code, fe.Message)
			}
			if got != tc.want {
				t.Fatalf("normalised = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHostAllowed(t *testing.T) {
	tests := []struct {
		host  string
		allow []string
		want  bool
	}{
		{"cdn.shop.example", []string{"cdn.shop.example"}, true},
		{"CDN.shop.example", []string{"cdn.SHOP.example"}, true},
		{"a.b.shop.example", []string{"*.shop.example"}, true},
		{"shop.example", []string{"*.shop.example"}, false},
		{"xshop.example", []string{"*.shop.example"}, false},
		{"cdn.shop.example", []string{" ", ""}, false},
		{"cdn.shop.example", nil, false},
		{"cdn.shop.example", []string{"other.example", "*.shop.example"}, true},
	}
	for _, tc := range tests {
		if got := hostAllowed(tc.host, tc.allow); got != tc.want {
			t.Errorf("hostAllowed(%q, %v) = %v, want %v", tc.host, tc.allow, got, tc.want)
		}
	}
}

func fptrT(f float64) *float64 { return &f }

func TestAssetMetadataValidate(t *testing.T) {
	big := strings.Repeat("x", 201)
	tests := []struct {
		name string
		kind string
		m    AssetMetadata
		want map[string]string // field -> code; nil = valid
	}{
		{name: "empty ok", kind: KindGLB},
		{name: "full glb", kind: KindGLB, m: AssetMetadata{Anchor: "wall", Scale: fptrT(1.5), Offset: &Vec3{0, 0.1, -0.2}, Rotation: &Vec3{0, 90, 0}, ARScale: "fixed", Credit: "NASA"}},
		{name: "face overlay anchor", kind: KindFaceOverlay, m: AssetMetadata{Anchor: "eyes"}},
		{name: "ear anchor", kind: KindEarOverlay, m: AssetMetadata{Anchor: "both_ears"}},
		{name: "wrist anchor", kind: KindWristOverlay, m: AssetMetadata{Anchor: "left_wrist"}},
		{name: "360 frames", kind: KindImage360, m: AssetMetadata{Frames: 36}},
		{name: "scale lower bound", kind: KindGLB, m: AssetMetadata{Scale: fptrT(0.01)}},
		{name: "scale upper bound", kind: KindGLB, m: AssetMetadata{Scale: fptrT(100)}},
		{name: "rotation bound", kind: KindGLB, m: AssetMetadata{Rotation: &Vec3{360, -360, 0}}},

		{name: "wrong anchor for kind", kind: KindGLB, m: AssetMetadata{Anchor: "face"}, want: map[string]string{"metadata.anchor": "invalid"}},
		{name: "360 has no anchor", kind: KindImage360, m: AssetMetadata{Anchor: "floor"}, want: map[string]string{"metadata.anchor": "not_allowed"}},
		{name: "wrist anchor on face", kind: KindFaceOverlay, m: AssetMetadata{Anchor: "left_wrist"}, want: map[string]string{"metadata.anchor": "invalid"}},
		{name: "scale too small", kind: KindGLB, m: AssetMetadata{Scale: fptrT(0)}, want: map[string]string{"metadata.scale": "out_of_range"}},
		{name: "scale too big", kind: KindGLB, m: AssetMetadata{Scale: fptrT(100.1)}, want: map[string]string{"metadata.scale": "out_of_range"}},
		{name: "scale NaN", kind: KindGLB, m: AssetMetadata{Scale: fptrT(math.NaN())}, want: map[string]string{"metadata.scale": "out_of_range"}},
		{name: "offset too far", kind: KindGLB, m: AssetMetadata{Offset: &Vec3{X: 10.5}}, want: map[string]string{"metadata.offset": "out_of_range"}},
		{name: "offset inf", kind: KindGLB, m: AssetMetadata{Offset: &Vec3{Y: math.Inf(1)}}, want: map[string]string{"metadata.offset": "out_of_range"}},
		{name: "rotation too far", kind: KindGLB, m: AssetMetadata{Rotation: &Vec3{Z: -361}}, want: map[string]string{"metadata.rotation": "out_of_range"}},
		{name: "frames on glb", kind: KindGLB, m: AssetMetadata{Frames: 12}, want: map[string]string{"metadata.frames": "not_allowed"}},
		{name: "frames too few", kind: KindImage360, m: AssetMetadata{Frames: 1}, want: map[string]string{"metadata.frames": "out_of_range"}},
		{name: "frames too many", kind: KindImage360, m: AssetMetadata{Frames: 361}, want: map[string]string{"metadata.frames": "out_of_range"}},
		{name: "ar_scale on overlay", kind: KindFaceOverlay, m: AssetMetadata{ARScale: "auto"}, want: map[string]string{"metadata.ar_scale": "not_allowed"}},
		{name: "ar_scale bad value", kind: KindUSDZ, m: AssetMetadata{ARScale: "huge"}, want: map[string]string{"metadata.ar_scale": "invalid"}},
		{name: "credit too long", kind: KindGLB, m: AssetMetadata{Credit: big}, want: map[string]string{"metadata.credit": "too_long"}},
		{name: "several errors at once", kind: KindGLB, m: AssetMetadata{Anchor: "x", Scale: fptrT(-1), Frames: 5},
			want: map[string]string{"metadata.anchor": "invalid", "metadata.scale": "out_of_range", "metadata.frames": "not_allowed"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := fieldCodes(tc.m.Validate(tc.kind))
			if len(got) != len(tc.want) {
				t.Fatalf("errors = %v, want %v", got, tc.want)
			}
			for f, c := range tc.want {
				if got[f] != c {
					t.Fatalf("errors = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestAssetMetadataSizeCap(t *testing.T) {
	// 200-rune strings pass the per-field cap; four of them plus overhead stay far below the document cap, so
	// the document cap can only be hit by a metadata struct that grows new free-text fields: guard the limit
	// itself by feeding a doc that is over it.
	m := AssetMetadata{Credit: strings.Repeat("é", 200), License: strings.Repeat("é", 200), Source: strings.Repeat("é", 200), Note: strings.Repeat("é", 200)}
	if fes := m.Validate(KindGLB); len(fes) != 0 {
		t.Fatalf("four full 200-rune fields should fit: %v", fes)
	}
	b, _ := json.Marshal(m)
	if len(b) >= maxMetadataBytes {
		t.Fatalf("worst-case metadata is %d bytes, over the %d cap: the cap would reject legal input", len(b), maxMetadataBytes)
	}
}

func TestAssetMetadataRejectsUnknownKeys(t *testing.T) {
	// the metadata document is a closed contract with the viewer: the HTTP layer decodes with unknown fields
	// rejected, so the struct must round-trip exactly the documented keys
	b, err := json.Marshal(AssetMetadata{Anchor: "floor", Scale: fptrT(2), Offset: &Vec3{1, 2, 3}, Rotation: &Vec3{}})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"anchor", "scale", "offset", "rotation"} {
		if _, ok := m[k]; !ok {
			t.Errorf("metadata JSON lacks %q: %s", k, b)
		}
	}
	dec := json.NewDecoder(strings.NewReader(`{"anchor":"floor","evil":1}`))
	dec.DisallowUnknownFields()
	var back AssetMetadata
	if err := dec.Decode(&back); err == nil {
		t.Error("an unknown metadata key was accepted")
	}
}

func TestContentTypeAcceptable(t *testing.T) {
	tests := []struct {
		kind, ct string
		want     bool
	}{
		{KindGLB, "model/gltf-binary", true},
		{KindGLB, "application/octet-stream", true},
		{KindGLB, "binary/octet-stream", true},
		{KindGLB, "", true},
		{KindGLB, "model/gltf-binary; charset=binary", true},
		{KindGLB, "text/html; charset=utf-8", false},
		{KindGLB, "application/json", false},
		{KindGLB, "application/xml", false},
		{KindGLB, "image/png", false},
		{KindGLB, "video/mp4", false},
		{KindUSDZ, "model/vnd.usdz+zip", true},
		{KindUSDZ, "text/plain", false},
		{KindImage360, "image/jpeg", true},
		{KindImage360, "image/webp", true},
		{KindImage360, "application/octet-stream", true},
		{KindImage360, "model/gltf-binary", false},
		{KindImage360, "text/html", false},
		{KindFaceOverlay, "image/png", true},
		{KindFaceOverlay, "model/gltf-binary", true},
		{KindFaceOverlay, "video/webm", false},
		{KindEarOverlay, "audio/mpeg", false},
		{KindGLB, "garbage;;;=", true}, // an unparsable header is tolerated (CDNs send odd things)
	}
	for _, tc := range tests {
		if got := ContentTypeAcceptable(tc.kind, tc.ct); got != tc.want {
			t.Errorf("ContentTypeAcceptable(%s, %q) = %v, want %v", tc.kind, tc.ct, got, tc.want)
		}
	}
}

func TestEventInputValidate(t *testing.T) {
	i64 := func(v int64) *int64 { return &v }
	tests := []struct {
		name string
		in   EventInput
		bad  []string
	}{
		{"view", EventInput{Type: "view"}, nil},
		{"ar_launch with duration", EventInput{Type: "ar_launch", DurationMS: i64(1500)}, nil},
		{"rotate", EventInput{Type: "rotate"}, nil},
		{"cta_click", EventInput{Type: "cta_click"}, nil},
		{"heartbeat", EventInput{Type: "heartbeat", DurationMS: i64(0)}, nil},
		{"max duration", EventInput{Type: "view", DurationMS: i64(maxDurationMS)}, nil},
		{"unknown type", EventInput{Type: "purchase"}, []string{"type"}},
		{"empty type", EventInput{}, []string{"type"}},
		{"negative duration", EventInput{Type: "view", DurationMS: i64(-1)}, []string{"duration_ms"}},
		{"huge duration", EventInput{Type: "view", DurationMS: i64(maxDurationMS + 1)}, []string{"duration_ms"}},
		{"nil session id", EventInput{Type: "view", SessionID: &uuid.UUID{}}, []string{"session_id"}},
		{"two problems", EventInput{Type: "x", DurationMS: i64(-5)}, []string{"type", "duration_ms"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.in.Validate()
			if len(tc.bad) == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			ae := apperr.From(err)
			if ae.Kind != apperr.KindInvalid {
				t.Fatalf("kind = %v, want invalid; err=%v", ae.Kind, err)
			}
			got := map[string]bool{}
			for _, f := range ae.Fields {
				got[f.Field] = true
			}
			for _, f := range tc.bad {
				if !got[f] {
					t.Fatalf("missing field error %q in %v", f, ae.Fields)
				}
			}
			if len(got) != len(tc.bad) {
				t.Fatalf("field errors = %v, want %v", got, tc.bad)
			}
		})
	}
}

func TestClampDuration(t *testing.T) {
	start := time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		reported int64
		elapsed  time.Duration
		capMS    int64
		want     int64
	}{
		{"honest", 20000, 30 * time.Second, 0, 20000},
		{"negative", -5, time.Minute, 0, 0},
		{"zero", 0, time.Minute, 0, 0},
		{"timer a little ahead is tolerated", 32000, 30 * time.Second, 0, 32000},
		{"forged: 1h reported after 10s", 3600000, 10 * time.Second, 0, 15000},
		{"capped by max session", 600000, 10 * time.Minute, 120000, 120000},
		{"cap beats elapsed", 90000, time.Hour, 60000, 60000},
		{"clock went backwards", 5000, -time.Hour, 0, 0},
		{"just the slack when nothing elapsed", 99999, 0, 0, durationSlackMS},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := clampDuration(tc.reported, start, start.Add(tc.elapsed), tc.capMS); got != tc.want {
				t.Fatalf("clampDuration = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestApplyEvent(t *testing.T) {
	start := time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC)
	now := start.Add(40 * time.Second)
	i64 := func(v int64) *int64 { return &v }
	s := Session{StartedAt: start, LastEventAt: start}

	s = applyEvent(s, EvView, i64(1000), start.Add(time.Second), 0)
	if s.DurationMS != 1000 || s.ARLaunches != 0 || s.Rotations != 0 || s.CTAClicks != 0 {
		t.Fatalf("view: %+v", s)
	}
	// a repeated view changes nothing but the duration: a client retry cannot double count
	s2 := applyEvent(s, EvView, i64(1000), start.Add(2*time.Second), 0)
	if s2.ARLaunches != s.ARLaunches || s2.Rotations != s.Rotations || s2.CTAClicks != s.CTAClicks || s2.DurationMS != 1000 {
		t.Fatalf("repeated view changed counters: %+v", s2)
	}
	s = applyEvent(s, EvARLaunch, i64(5000), now, 0)
	s = applyEvent(s, EvARLaunch, nil, now, 0)
	s = applyEvent(s, EvRotate, nil, now, 0)
	s = applyEvent(s, EvRotate, nil, now, 0)
	s = applyEvent(s, EvRotate, nil, now, 0)
	s = applyEvent(s, EvCTAClick, nil, now, 0)
	if !s.ARLaunched || s.ARLaunches != 2 || s.Rotations != 3 || !s.CTAClicked || s.CTAClicks != 1 {
		t.Fatalf("counters: %+v", s)
	}
	if s.DurationMS != 5000 {
		t.Fatalf("duration = %d, want 5000", s.DurationMS)
	}
	// the duration never shrinks
	s = applyEvent(s, EvHeartbeat, i64(2000), now, 0)
	if s.DurationMS != 5000 {
		t.Fatalf("duration shrank to %d", s.DurationMS)
	}
	// ... and an out-of-order (older) event never moves last_event_at back
	s = applyEvent(s, EvHeartbeat, nil, start, 0)
	if !s.LastEventAt.Equal(now) {
		t.Fatalf("last_event_at = %v, want %v", s.LastEventAt, now)
	}
	// forged duration is clamped to wall clock
	s = applyEvent(s, EvHeartbeat, i64(99999999), now, 0)
	if s.DurationMS != 45000 {
		t.Fatalf("forged duration = %d, want 45000 (40s + 5s slack)", s.DurationMS)
	}
}

func TestClassifyUserAgent(t *testing.T) {
	tests := []struct {
		name, ua, device, os string
	}{
		{"iphone safari", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1", DeviceMobile, OSiOS},
		{"ipad", "Mozilla/5.0 (iPad; CPU OS 17_5 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148 Safari/604.1", DeviceTablet, OSiOS},
		{"android phone chrome", "Mozilla/5.0 (Linux; Android 14; SM-A546E) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Mobile Safari/537.36", DeviceMobile, OSAndroid},
		{"android tablet chrome", "Mozilla/5.0 (Linux; Android 13; SM-X710) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36", DeviceTablet, OSAndroid},
		{"windows chrome", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36", DeviceDesktop, OSWindows},
		{"mac safari", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Safari/605.1.15", DeviceDesktop, OSMacOS},
		{"linux firefox", "Mozilla/5.0 (X11; Linux x86_64; rv:126.0) Gecko/20100101 Firefox/126.0", DeviceDesktop, OSLinux},
		{"chromeos", "Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 Chrome/124.0.0.0 Safari/537.36", DeviceDesktop, OSLinux},
		{"kindle silk", "Mozilla/5.0 (Linux; Android 9; KFMAWI) AppleWebKit/537.36 Silk/120.3.1 like Chrome/120.0 Safari/537.36", DeviceTablet, OSAndroid},
		{"empty", "", DeviceUnknown, OSOther},
		{"blank", "   ", DeviceUnknown, OSOther},
		{"unknown agent", "SomethingElse/1.0", DeviceUnknown, OSOther},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, o := ClassifyUserAgent(tc.ua)
			if d != tc.device || o != tc.os {
				t.Fatalf("ClassifyUserAgent = (%s, %s), want (%s, %s)", d, o, tc.device, tc.os)
			}
		})
	}
}

func TestIsBot(t *testing.T) {
	bots := []string{"Googlebot/2.1 (+http://www.google.com/bot.html)", "facebookexternalhit/1.1", "WhatsApp/2.23.20.0 A",
		"Mozilla/5.0 (compatible; bingbot/2.0)", "curl/8.4.0", "python-requests/2.31", "Go-http-client/2.0", "Slackbot-LinkExpanding 1.0",
		"Mozilla/5.0 HeadlessChrome/120.0.0.0", "Twitterbot/1.0", "okhttp/4.9.0", "Mozilla/5.0 (compatible; Yahoo! Slurp)"}
	for _, ua := range bots {
		if !IsBot(ua) {
			t.Errorf("IsBot(%q) = false", ua)
		}
	}
	people := []string{
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1",
		"Mozilla/5.0 (Linux; Android 14; SM-A546E) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Mobile Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36",
		"", // no User-Agent: not evidence of a bot (privacy browsers strip it)
	}
	for _, ua := range people {
		if IsBot(ua) {
			t.Errorf("IsBot(%q) = true", ua)
		}
	}
}

func TestConversationRef(t *testing.T) {
	link, sess := uuid.New(), uuid.New()
	ref := conversationRef(link, nil)
	if ref != "try:"+link.String() {
		t.Fatalf("ref = %q", ref)
	}
	l, s, ok := parseConversationRef(ref)
	if !ok || l != link || s != nil {
		t.Fatalf("parse(%q) = %v %v %v", ref, l, s, ok)
	}
	ref = conversationRef(link, &sess)
	l, s, ok = parseConversationRef(ref)
	if !ok || l != link || s == nil || *s != sess {
		t.Fatalf("parse(%q) = %v %v %v", ref, l, s, ok)
	}
	// a nil session id is the same as none
	nilID := uuid.Nil
	if conversationRef(link, &nilID) != "try:"+link.String() {
		t.Fatal("a Nil session id must not be encoded")
	}
	for _, bad := range []string{"", "demo-conv-001", "try:", "try:not-a-uuid", "try:" + uuid.Nil.String(),
		"try:" + link.String() + ":nope", "try:" + link.String() + ":" + uuid.Nil.String(), "TRY:" + link.String(), "play:" + link.String()} {
		if _, _, ok := parseConversationRef(bad); ok {
			t.Errorf("parseConversationRef(%q) accepted", bad)
		}
	}
	if _, _, ok := parseConversationRef("  try:" + link.String() + "  "); !ok {
		t.Error("surrounding space should be tolerated")
	}
}

func TestRateBP(t *testing.T) {
	tests := []struct{ part, whole, want int64 }{
		{0, 0, 0}, {5, 0, 0}, {0, 10, 0}, {-3, 10, 0}, {1, 3, 3333}, {2, 3, 6667}, {1, 1, 10000}, {1, 8, 1250}, {17, 62, 2742}, {3, 2, 15000},
	}
	for _, tc := range tests {
		if got := rateBP(tc.part, tc.whole); got != tc.want {
			t.Errorf("rateBP(%d,%d) = %d, want %d", tc.part, tc.whole, got, tc.want)
		}
	}
}

func TestShareLinkState(t *testing.T) {
	now := time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC)
	rev := now.Add(-time.Hour)
	tests := []struct {
		name string
		l    ShareLink
		want string
	}{
		{"active", ShareLink{ExpiresAt: now.Add(time.Hour)}, LinkActive},
		{"expires exactly now", ShareLink{ExpiresAt: now}, LinkExpired},
		{"expired", ShareLink{ExpiresAt: now.Add(-time.Second)}, LinkExpired},
		{"revoked while valid", ShareLink{ExpiresAt: now.Add(time.Hour), RevokedAt: &rev}, LinkRevoked},
		{"revoked wins over expired", ShareLink{ExpiresAt: now.Add(-time.Hour), RevokedAt: &rev}, LinkRevoked},
	}
	for _, tc := range tests {
		if got := tc.l.StateAt(now); got != tc.want {
			t.Errorf("%s: state = %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestOptPatchField(t *testing.T) {
	var p AssetPatch
	if err := json.Unmarshal([]byte(`{"name":"x"}`), &p); err != nil || p.PosterURL.Set {
		t.Fatalf("absent poster_url: set=%v err=%v", p.PosterURL.Set, err)
	}
	p = AssetPatch{}
	if err := json.Unmarshal([]byte(`{"poster_url":null}`), &p); err != nil || !p.PosterURL.Set || p.PosterURL.Val != nil {
		t.Fatalf("null poster_url: %+v err=%v", p.PosterURL, err)
	}
	p = AssetPatch{}
	if err := json.Unmarshal([]byte(`{"poster_url":"https://cdn.shop.example/p.jpg"}`), &p); err != nil || !p.PosterURL.Set || p.PosterURL.Val == nil || *p.PosterURL.Val != "https://cdn.shop.example/p.jpg" {
		t.Fatalf("value poster_url: %+v err=%v", p.PosterURL, err)
	}
	p = AssetPatch{}
	if err := json.Unmarshal([]byte(`{"poster_url":5}`), &p); err == nil {
		t.Fatal("a number is not a poster_url")
	}
}

func TestResolveTTL(t *testing.T) {
	cfg := Settings{ShareLinkTTLHours: 168, MaxShareLinkTTLHours: 720}
	h := func(v int) *int { return &v }
	tests := []struct {
		name string
		req  *int
		want time.Duration
		bad  bool
	}{
		{"default", nil, 168 * time.Hour, false},
		{"explicit", h(24), 24 * time.Hour, false},
		{"cap exactly", h(720), 720 * time.Hour, false},
		{"one hour", h(1), time.Hour, false},
		{"zero", h(0), 0, true},
		{"negative", h(-5), 0, true},
		{"over the cap", h(721), 0, true},
	}
	for _, tc := range tests {
		got, err := resolveTTL(tc.req, cfg)
		if tc.bad {
			if err == nil {
				t.Errorf("%s: want error, got %v", tc.name, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: got %v, %v want %v", tc.name, got, err, tc.want)
		}
	}
}

func TestNextMaintenance(t *testing.T) {
	// 03:00 Asia/Dhaka of the next Dhaka calendar day, expressed in UTC (Dhaka is UTC+6, no DST)
	tests := []struct {
		name string
		now  time.Time
		want time.Time
	}{
		{"morning", time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC), time.Date(2026, 11, 18, 21, 0, 0, 0, time.UTC)},
		{"just before Dhaka midnight", time.Date(2026, 11, 18, 17, 59, 0, 0, time.UTC), time.Date(2026, 11, 18, 21, 0, 0, 0, time.UTC)},
		{"just after Dhaka midnight", time.Date(2026, 11, 18, 18, 1, 0, 0, time.UTC), time.Date(2026, 11, 19, 21, 0, 0, 0, time.UTC)},
		{"exactly at 03:00 Dhaka", time.Date(2026, 11, 17, 21, 0, 0, 0, time.UTC), time.Date(2026, 11, 18, 21, 0, 0, 0, time.UTC)},
		{"year end (03:00 on 1 Jan in Dhaka is still 31 Dec in UTC)", time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 31, 21, 0, 0, 0, time.UTC)},
	}
	for _, tc := range tests {
		if got := nextMaintenance(tc.now); !got.Equal(tc.want) {
			t.Errorf("%s: nextMaintenance(%v) = %v, want %v", tc.name, tc.now, got, tc.want)
		}
	}
}

func TestResolveRange(t *testing.T) {
	now := time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC) // 10:00 Dhaka, 18 Nov
	dhaka := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, clock.Dhaka).UTC() }

	from, to, err := ResolveRange("", "", now, clock.Dhaka)
	if err != nil || !from.Equal(dhaka(2026, 10, 20)) || !to.Equal(dhaka(2026, 11, 19)) {
		t.Fatalf("default range = %v..%v err=%v (want the last 30 Dhaka days including today)", from, to, err)
	}
	// a date-only `to` is inclusive
	from, to, err = ResolveRange("2026-11-01", "2026-11-03", now, clock.Dhaka)
	if err != nil || !from.Equal(dhaka(2026, 11, 1)) || !to.Equal(dhaka(2026, 11, 4)) {
		t.Fatalf("date range = %v..%v err=%v", from, to, err)
	}
	// RFC 3339 bounds are taken as given (exclusive end)
	from, to, err = ResolveRange("2026-11-01T00:00:00Z", "2026-11-02T12:00:00Z", now, clock.Dhaka)
	if err != nil || !from.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) || !to.Equal(time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("rfc3339 range = %v..%v err=%v", from, to, err)
	}
	for name, c := range map[string][2]string{
		"bad from":       {"yesterday", ""},
		"bad to":         {"", "2026/11/03"},
		"to before from": {"2026-11-05", "2026-11-01"},
		"zero length":    {"2026-11-01T00:00:00Z", "2026-11-01T00:00:00Z"},
		"too long":       {"2025-01-01", "2026-11-01"},
	} {
		if _, _, err := ResolveRange(c[0], c[1], now, clock.Dhaka); err == nil {
			t.Errorf("%s: want an error", name)
		} else if apperr.From(err).Kind != apperr.KindInvalid {
			t.Errorf("%s: kind = %v", name, apperr.From(err).Kind)
		}
	}
	// exactly 366 days is allowed
	if _, _, err := ResolveRange("2026-01-01", "2026-12-31", now, clock.Dhaka); err != nil {
		t.Errorf("365 days rejected: %v", err)
	}
}

// BUG-1043: an Australian workspace's days are Sydney days. At 00:30 on Sunday 13 Dec in Sydney (13:30 UTC on the
// 12th, still Saturday in Dhaka) "today" is the 13th; a date range is Sydney midnights, a 25-hour day included.
func TestResolveRangeWorkspaceZone(t *testing.T) {
	syd, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		t.Skip("no tz database:", err)
	}
	now := time.Date(2026, 12, 12, 13, 30, 0, 0, time.UTC)
	_, to, err := ResolveRange("", "", now, syd)
	if err != nil || !to.Equal(time.Date(2026, 12, 13, 13, 0, 0, 0, time.UTC)) { // midnight starting Monday 14 Dec, AEDT
		t.Fatalf("Sydney default end %v %v", to, err)
	}
	from, to, err := ResolveRange("2026-04-05", "2026-04-05", now, syd) // AEDT → AEST: 25 hours
	if err != nil || to.Sub(from) != 25*time.Hour || !from.Equal(time.Date(2026, 4, 4, 13, 0, 0, 0, time.UTC)) {
		t.Fatalf("Sydney DST day %v..%v %v", from, to, err)
	}
	days := fillDays([]dayCounts{{Day: "2026-04-05", Counts: Counts{Views: 3}}}, from, to.AddDate(0, 0, 1), syd)
	if len(days) != 2 || days[0].Day != "2026-04-05" || days[0].Views != 3 || days[1].Day != "2026-04-06" {
		t.Fatalf("Sydney days %+v", days)
	}
}

func TestFillDays(t *testing.T) {
	from := time.Date(2026, 11, 14, 18, 0, 0, 0, time.UTC) // 00:00 on 15 Nov in Dhaka
	to := from.AddDate(0, 0, 4)
	got := fillDays([]dayCounts{{Day: "2026-11-16", Counts: Counts{Views: 7, ARSessions: 2}}}, from, to, clock.Dhaka)
	if len(got) != 4 {
		t.Fatalf("days = %d, want 4: %+v", len(got), got)
	}
	wantDays := []string{"2026-11-15", "2026-11-16", "2026-11-17", "2026-11-18"}
	for i, d := range got {
		if d.Day != wantDays[i] {
			t.Errorf("day[%d] = %s, want %s", i, d.Day, wantDays[i])
		}
	}
	if got[1].Views != 7 || got[1].ARRateBP != rateBP(2, 7) || got[0].Views != 0 || got[3].ConversionRateBP != 0 {
		t.Errorf("filled values wrong: %+v", got)
	}
}

func TestMetricsOf(t *testing.T) {
	m := metricsOf(Counts{Views: 200, ARSessions: 50, CTASessions: 40, Conversions: 10})
	if m.ARRateBP != 2500 || m.CTARateBP != 2000 || m.ConversionRateBP != 500 || m.CTAConversionRateBP != 2500 {
		t.Fatalf("rates = %+v", m)
	}
	z := metricsOf(Counts{})
	if z.ARRateBP != 0 || z.CTARateBP != 0 || z.ConversionRateBP != 0 || z.CTAConversionRateBP != 0 {
		t.Fatalf("zero funnel must not divide by zero: %+v", z)
	}
}

func TestViewerFor(t *testing.T) {
	theme := ViewerTheme{BrandName: "Dhaka Threads"}
	kinds := func(ks ...string) []PublicAsset {
		var out []PublicAsset
		for _, k := range ks {
			out = append(out, PublicAsset{Kind: k})
		}
		return out
	}
	tests := []struct {
		name   string
		assets []PublicAsset
		modes  []string
		def    string
		ar     ARSupport
	}{
		{"nothing", nil, []string{}, "", ARSupport{}},
		{"glb only", kinds(KindGLB), []string{Mode3D, ModeAR}, Mode3D, ARSupport{SceneViewer: true, WebXR: true}},
		{"usdz only", kinds(KindUSDZ), []string{Mode3D, ModeAR}, Mode3D, ARSupport{QuickLook: true}},
		{"glb + usdz", kinds(KindGLB, KindUSDZ), []string{Mode3D, ModeAR}, Mode3D, ARSupport{QuickLook: true, SceneViewer: true, WebXR: true}},
		{"360 only", kinds(KindImage360), []string{Mode360}, Mode360, ARSupport{}},
		{"3d + 360", kinds(KindImage360, KindGLB), []string{Mode3D, Mode360, ModeAR}, Mode3D, ARSupport{SceneViewer: true, WebXR: true}},
		{"overlays", kinds(KindFaceOverlay, KindEarOverlay, KindWristOverlay), []string{ModeFaceTryOn, ModeEarTryOn, ModeWristTry}, ModeFaceTryOn, ARSupport{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := viewerFor(theme, tc.assets)
			if strings.Join(v.Modes, ",") != strings.Join(tc.modes, ",") || v.DefaultMode != tc.def || v.AR != tc.ar {
				t.Fatalf("viewer = %+v, want modes %v default %q ar %+v", v, tc.modes, tc.def, tc.ar)
			}
			if v.Modes == nil {
				t.Fatal("modes must serialise as [] not null")
			}
			if v.Theme.BrandName != "Dhaka Threads" {
				t.Fatal("theme not carried")
			}
		})
	}
}

func TestSettingsSchemaValidatesItsOwnDefaults(t *testing.T) {
	sch, err := jsonschemax.Compile("try-settings", New().Manifest().Settings.Schema)
	if err != nil {
		t.Fatalf("settings schema does not compile: %v", err)
	}
	if err := sch.Validate(New().Manifest().Settings.Defaults); err != nil {
		t.Fatalf("defaults violate the schema: %v", err)
	}
	// and the typed struct decodes every default key (no key is silently dropped by a typo)
	b, _ := json.Marshal(New().Manifest().Settings.Defaults)
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	var cfg Settings
	if err := dec.Decode(&cfg); err != nil {
		t.Fatalf("defaults do not decode into Settings: %v", err)
	}
	// BUG-0624: no accent by default: the shopper page stays neutral ink, never owlXR indigo (D-587)
	if cfg.MaxAssetMB != 20 || cfg.ShareLinkTTLHours != 168 || len(cfg.EnabledKinds) != 6 || cfg.ViewerTheme.Primary != "" {
		t.Fatalf("spec defaults wrong: %+v", cfg)
	}
	// every Settings field has a default and a schema property
	props := New().Manifest().Settings.Schema["properties"].(map[string]any)
	def := New().Manifest().Settings.Defaults
	for k := range props {
		if _, ok := def[k]; !ok {
			t.Errorf("schema property %q has no default", k)
		}
	}
	for k := range def {
		if _, ok := props[k]; !ok {
			t.Errorf("default %q has no schema property", k)
		}
	}
	// the schema rejects values the service relies on being sane
	bad := []map[string]any{
		{"max_asset_mb": 0}, {"max_asset_mb": 201}, {"enabled_kinds": []any{"mp4"}}, {"enabled_kinds": []any{"glb", "glb"}},
		{"share_link_ttl_hours": 0}, {"viewer_theme": map[string]any{"primary": "red"}}, {"viewer_theme": map[string]any{"environment": "disco"}},
		{"link_path_prefix": "try"}, {"public_base_url": "ftp://x"}, {"unknown_key": 1}, {"session_retention_days": 3},
		{"asset_host_allowlist": []any{"bad host"}},
	}
	for _, b := range bad {
		doc := map[string]any{}
		for k, v := range New().Manifest().Settings.Defaults {
			doc[k] = v
		}
		for k, v := range b {
			doc[k] = v
		}
		if err := sch.Validate(doc); err == nil {
			t.Errorf("schema accepted %v", b)
		}
	}
	// a shop's own accent, and none (neutral ink), are both valid
	for _, primary := range []string{"#F26B0F", ""} {
		doc := map[string]any{}
		for k, v := range New().Manifest().Settings.Defaults {
			doc[k] = v
		}
		theme := map[string]any{}
		for k, v := range New().Manifest().Settings.Defaults["viewer_theme"].(map[string]any) {
			theme[k] = v
		}
		theme["primary"] = primary
		doc["viewer_theme"] = theme
		if err := sch.Validate(doc); err != nil {
			t.Errorf("schema refused primary %q: %v", primary, err)
		}
	}
}

func TestManifest(t *testing.T) {
	m := New().Manifest()
	if err := module.ValidateManifest(m); err != nil {
		t.Fatalf("manifest invalid: %v", err)
	}
	if m.ID != "try" || m.Product != "xr" || m.Tier != module.TierExtension || m.Color != "#5048E0" {
		t.Fatalf("identity: %+v", m)
	}
	if len(m.DependsOn) != 1 || m.DependsOn[0] != "stock" {
		t.Fatalf("depends on %v", m.DependsOn)
	}
	has := func(keys []string, want string) bool {
		for _, k := range keys {
			if k == want {
				return true
			}
		}
		return false
	}
	var perms, flags, actions []string
	for _, p := range m.Permissions {
		perms = append(perms, p.Key)
	}
	for _, f := range m.Flags {
		flags = append(flags, f.Key)
	}
	for _, a := range m.Actions {
		actions = append(actions, a.Key)
	}
	for _, p := range []string{"try.read", "try.asset.manage"} { // the spec's two permissions
		if !has(perms, p) {
			t.Errorf("permission %s missing: %v", p, perms)
		}
	}
	for _, f := range []string{"try.face_ar", FlagViewer3D} {
		if !has(flags, f) {
			t.Errorf("flag %s missing: %v", f, flags)
		}
	}
	for _, a := range []string{"try.purge_expired_links", "try.validate_assets"} {
		if !has(actions, a) {
			t.Errorf("action %s missing: %v", a, actions)
		}
	}
	for _, f := range m.Flags {
		if f.Key == "try.face_ar" && f.Default {
			t.Error("try.face_ar is a horizon flag: it must default off")
		}
		if f.Key == FlagViewer3D && !f.Default {
			t.Error("the 3D viewer must default on")
		}
	}
	// every published event is declared, valid and unique; consumed events are not published by us
	pub := map[string]bool{}
	for _, e := range m.Publishes {
		if pub[e] {
			t.Errorf("duplicate published event %s", e)
		}
		pub[e] = true
	}
	for _, e := range []string{EventAssetPublished, EventAssetFailed} { // the event catalog's two
		if !pub[e] {
			t.Errorf("catalog event %s is not published", e)
		}
	}
	for _, e := range m.Consumes {
		if pub[e] {
			t.Errorf("consumes its own event %s", e)
		}
	}
	if len(m.Consumes) != len(consumedEvents()) || len(m.Publishes) != len(publishedEvents()) {
		t.Error("manifest lists differ from the code constants")
	}
	// action input schemas compile
	for _, a := range m.Actions {
		if a.InputSchema == nil {
			continue
		}
		if _, err := jsonschemax.Compile("try-action-"+a.Key, a.InputSchema); err != nil {
			t.Errorf("action %s input schema: %v", a.Key, err)
		}
	}
	// the migrations are embedded, numbered and forward-only
	files, err := fs.ReadDir(New().Migrations(), "migrations")
	if err != nil || len(files) < 2 || files[0].Name() != "0001_schema.sql" {
		t.Fatalf("migrations = %v err=%v", files, err)
	}
}
