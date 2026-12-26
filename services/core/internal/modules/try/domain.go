package try

import (
	"encoding/json"
	"fmt"
	"math"
	"mime"
	"net"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ModuleID is the module id (tables schema "try", URLs /v1/try, events try.*).
const ModuleID = "try"

// Permissions (manifest). try.read is granted to every role (viewer); the two manage permissions belong
// to marketer, admin and owner (rbac: marketer = pulse.*, play.*, try.*).
const (
	PermRead        = "try.read"
	PermAssetManage = "try.asset.manage"
	PermLinkManage  = "try.link.manage"
)

// Feature flags (manifest). The spec names the viewer flag "try.3d_viewer"; the platform's key grammar
// (module.ValidateManifest: every dot segment starts with a letter) rejects a digit-first segment, so the key
// is try.viewer_3d.
const (
	FlagViewer3D = "try.viewer_3d" // glb / usdz / image360 viewers are served to customers
	FlagFaceAR   = "try.face_ar"   // face / ear / wrist try-on overlays are served to customers (horizon)
)

// AssetKind is one of the asset kinds below.
type AssetKind = string

// Asset kinds.
const (
	KindGLB          AssetKind = "glb"
	KindUSDZ         AssetKind = "usdz"
	KindImage360     AssetKind = "image360"
	KindFaceOverlay  AssetKind = "face_overlay"
	KindWristOverlay AssetKind = "wrist_overlay"
	KindEarOverlay   AssetKind = "ear_overlay"
)

// Kinds lists every asset kind in display order.
var Kinds = []string{KindGLB, KindUSDZ, KindImage360, KindFaceOverlay, KindWristOverlay, KindEarOverlay}

// KindValid reports whether k is a known asset kind.
func KindValid(k string) bool {
	for _, x := range Kinds {
		if x == k {
			return true
		}
	}
	return false
}

// IsOverlayKind reports the AR try-on kinds (gated by the try.face_ar flag); the others are the 3D / 360
// viewer kinds (gated by try.viewer_3d).
func IsOverlayKind(k string) bool {
	return k == KindFaceOverlay || k == KindWristOverlay || k == KindEarOverlay
}

// AssetStatus is one of the asset statuses below.
type AssetStatus = string

// Asset statuses.
const (
	StatusReady      AssetStatus = "ready"
	StatusProcessing AssetStatus = "processing"
	StatusFailed     AssetStatus = "failed"
)

// Statuses lists every asset status.
var Statuses = []string{StatusReady, StatusProcessing, StatusFailed}

// VisitEventType is one of the constants below.
type VisitEventType = string

// Session event types accepted by the public events endpoint. view, ar_launch, rotate and cta_click are the
// spec; heartbeat is an additive type that only refreshes the visit duration.
const (
	EvView      VisitEventType = "view"
	EvARLaunch  VisitEventType = "ar_launch"
	EvRotate    VisitEventType = "rotate"
	EvCTAClick  VisitEventType = "cta_click"
	EvHeartbeat VisitEventType = "heartbeat"
)

// EventTypes lists the accepted event types.
var EventTypes = []string{EvView, EvARLaunch, EvRotate, EvCTAClick, EvHeartbeat}

// Share link states (derived, never stored).
const (
	LinkActive  = "active"
	LinkExpired = "expired"
	LinkRevoked = "revoked"
)

// OsName is one of the constants below.
type OsName = string

// DeviceClass is one of the device classes and operating systems recorded on a session below.
type DeviceClass = string

// Device classes and operating systems recorded on a session.
const (
	DeviceMobile  DeviceClass = "mobile"
	DeviceTablet  DeviceClass = "tablet"
	DeviceDesktop DeviceClass = "desktop"
	DeviceUnknown DeviceClass = "unknown"

	OSiOS     OsName = "ios"
	OSAndroid OsName = "android"
	OSWindows OsName = "windows"
	OSMacOS   OsName = "macos"
	OSLinux   OsName = "linux"
	OSOther   OsName = "other"
)

// Input and size limits that are not tunable (they bound abuse of the data model itself).
const (
	maxURLLen        = 2048
	maxNameLen       = 120
	maxLabelLen      = 200
	maxMetadataBytes = 4096
	maxPosition      = 1000
	maxDurationMS    = int64(24 * time.Hour / time.Millisecond)
	durationSlackMS  = int64(5000) // client timers may run slightly ahead of the server's view of the visit
)

// ---- optional (PATCH) values ---------------------------------------------------------------------------

// opt distinguishes "absent" from an explicit JSON null in PATCH bodies (clearing poster_url, contact_id).
type opt[T any] struct {
	Set bool
	Val *T
}

// UnmarshalJSON implements json.Unmarshaler.
func (o *opt[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Val = nil
		return nil
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	o.Val = &v
	return nil
}

// ---- assets ------------------------------------------------------------------------------------------------

// Vec3 is a 3-vector (offset in metres, rotation in degrees).
type Vec3 struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

func (v Vec3) valid(limit float64) bool {
	for _, f := range []float64{v.X, v.Y, v.Z} {
		if math.IsNaN(f) || math.IsInf(f, 0) || f < -limit || f > limit {
			return false
		}
	}
	return true
}

// AssetMetadata is the placement hint stored with an asset (spec: {anchor, scale, offset, rotation}). The
// set of keys is closed: unknown keys are rejected so the document stays a stable contract with the viewer.
type AssetMetadata struct {
	Anchor   string   `json:"anchor,omitempty"`                         // where the asset attaches (see anchorsByKind)
	Scale    *float64 `json:"scale,omitempty"`                          // uniform scale factor, 0.01 .. 100
	Offset   *Vec3    `json:"offset,omitempty"`                         // metres from the anchor, each axis -10 .. 10
	Rotation *Vec3    `json:"rotation,omitempty"`                       // degrees, each axis -360 .. 360
	Frames   int      `json:"frames,omitempty"`                         // image360: number of frames when the image is a spin strip
	ARScale  string   `json:"ar_scale,omitempty" ts:"'auto' | 'fixed'"` // glb / usdz: "auto" (resizable in AR) or "fixed" (true size)
	Credit   string   `json:"credit,omitempty"`                         // attribution line (e.g. a CC-BY model)
	License  string   `json:"license,omitempty"`
	Source   string   `json:"source,omitempty"` // where the model came from (free text, e.g. "khronos-sample-assets")
	Note     string   `json:"note,omitempty"`
}

// anchorsByKind lists the valid anchors of a kind. The first entry is the default the viewer assumes.
var anchorsByKind = map[string][]string{
	KindGLB:          {"floor", "wall"},
	KindUSDZ:         {"floor", "wall"},
	KindImage360:     nil, // a spin view has no anchor
	KindFaceOverlay:  {"face", "forehead", "eyes", "nose", "mouth", "chin"},
	KindEarOverlay:   {"both_ears", "left_ear", "right_ear"},
	KindWristOverlay: {"left_wrist", "right_wrist"},
}

// Anchors returns the valid anchors of kind.
func Anchors(kind string) []string { return append([]string(nil), anchorsByKind[kind]...) }

// Validate checks the metadata against the asset kind. Field names are prefixed with "metadata.".
func (m AssetMetadata) Validate(kind string) []apperr.FieldError {
	var fes []apperr.FieldError
	bad := func(field, code, msg string) { fes = append(fes, apperr.Field("metadata."+field, code, msg)) }
	if m.Anchor != "" {
		ok := false
		for _, a := range anchorsByKind[kind] {
			if a == m.Anchor {
				ok = true
			}
		}
		if !ok {
			if len(anchorsByKind[kind]) == 0 {
				bad("anchor", "not_allowed", fmt.Sprintf("a %s asset has no anchor", kind))
			} else {
				bad("anchor", "invalid", "anchor must be one of "+strings.Join(anchorsByKind[kind], ", "))
			}
		}
	}
	if m.Scale != nil && (math.IsNaN(*m.Scale) || *m.Scale < 0.01 || *m.Scale > 100) {
		bad("scale", "out_of_range", "scale must be between 0.01 and 100")
	}
	if m.Offset != nil && !m.Offset.valid(10) {
		bad("offset", "out_of_range", "offset axes must be between -10 and 10 metres")
	}
	if m.Rotation != nil && !m.Rotation.valid(360) {
		bad("rotation", "out_of_range", "rotation axes must be between -360 and 360 degrees")
	}
	if m.Frames != 0 {
		switch {
		case kind != KindImage360:
			bad("frames", "not_allowed", "frames only applies to image360 assets")
		case m.Frames < 2 || m.Frames > 360:
			bad("frames", "out_of_range", "frames must be between 2 and 360")
		}
	}
	if m.ARScale != "" {
		if kind != KindGLB && kind != KindUSDZ {
			bad("ar_scale", "not_allowed", "ar_scale only applies to glb and usdz assets")
		} else if m.ARScale != "auto" && m.ARScale != "fixed" {
			bad("ar_scale", "invalid", `ar_scale must be "auto" or "fixed"`)
		}
	}
	for field, v := range map[string]string{"credit": m.Credit, "license": m.License, "source": m.Source, "note": m.Note} {
		if utf8.RuneCountInString(v) > 200 {
			bad(field, "too_long", "at most 200 characters")
		}
	}
	if len(fes) == 0 { // the size check needs a document that encodes (NaN and Inf are already reported above)
		if b, err := json.Marshal(m); err != nil {
			bad("$", "invalid", "metadata cannot be encoded as JSON")
		} else if len(b) > maxMetadataBytes {
			bad("$", "too_large", fmt.Sprintf("metadata must stay under %d bytes", maxMetadataBytes))
		}
	}
	return fes
}

// Asset is one 3D model / 360 image / try-on overlay of a product.
type Asset struct {
	ID           uuid.UUID     `json:"id"`
	ProductID    uuid.UUID     `json:"product_id"`
	Kind         AssetKind     `json:"kind"`
	Name         string        `json:"name"`
	URL          string        `json:"url"`
	PosterURL    *string       `json:"poster_url"`
	Metadata     AssetMetadata `json:"metadata"`
	Status       AssetStatus   `json:"status"`
	StatusReason string        `json:"status_reason"`
	SizeBytes    *int64        `json:"size_bytes"`
	ContentType  string        `json:"content_type"`
	Position     int           `json:"position"`
	CheckedAt    *time.Time    `json:"checked_at"`
	Version      int           `json:"version"`
	CreatedBy    string        `json:"created_by,omitempty"`
	CreatedAt    time.Time     `json:"created_at"`
	UpdatedAt    time.Time     `json:"updated_at"`
}

// AssetInput is the body of POST /v1/try/assets.
type AssetInput struct {
	ProductID uuid.UUID     `json:"product_id" ts:"!"`
	Kind      AssetKind     `json:"kind" ts:"!"`
	Name      string        `json:"name"`
	URL       string        `json:"url" ts:"!"`
	PosterURL *string       `json:"poster_url" ts:"null"`
	Metadata  AssetMetadata `json:"metadata"`
	Position  *int          `json:"position"`
}

// AssetPatch is the body of PATCH /v1/try/assets/{id}. The kind and the product are fixed for life: replace
// the asset instead. Version, when given, must match (optimistic locking, 409 version_conflict).
type AssetPatch struct {
	Name      *string        `json:"name"`
	URL       *string        `json:"url"`
	PosterURL opt[string]    `json:"poster_url"`
	Metadata  *AssetMetadata `json:"metadata"`
	Position  *int           `json:"position"`
	Version   *int           `json:"version"`
}

// Urls roles: the asset file itself or its poster image.
type urlRole int

const (
	roleAsset urlRole = iota
	rolePoster
)

var imageExt = []string{".jpg", ".jpeg", ".png", ".webp", ".avif"}

// extensionsFor lists the file extensions accepted for a URL role; a URL without extension is always
// accepted here (signed CDN URLs often have none) and judged by its Content-Type when probed.
func extensionsFor(kind string, role urlRole) []string {
	if role == rolePoster {
		return imageExt
	}
	switch kind {
	case KindGLB:
		return []string{".glb"}
	case KindUSDZ:
		return []string{".usdz"}
	case KindImage360:
		return imageExt
	case KindFaceOverlay, KindWristOverlay, KindEarOverlay:
		return []string{".png", ".webp", ".glb"}
	}
	return nil
}

// ValidateAssetURL checks a merchant-supplied URL and returns its normalised form.
//
// Rules: https only; no credentials; port 443 only; a registered-looking DNS name (no IP literals, no
// single-label, localhost, .local, .internal ... names); within the tenant's host allowlist when one is set;
// and a file extension that fits the kind when it has one. These rules make a stored URL safe to hand to a
// customer's browser and to HEAD-check from the server (the probe adds the network-level SSRF guard).
func ValidateAssetURL(field, raw, kind string, role urlRole, allow []string) (string, *apperr.FieldError) {
	fail := func(code, msg string) (string, *apperr.FieldError) {
		fe := apperr.Field(field, code, msg)
		return "", &fe
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fail("required", "a URL is required")
	}
	if len(raw) > maxURLLen {
		return fail("too_long", fmt.Sprintf("the URL must be at most %d characters", maxURLLen))
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f {
			return fail("invalid", "the URL must not contain spaces or control characters")
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" {
		return fail("invalid", "not a valid URL")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fail("url_scheme", "the URL must use https")
	}
	if u.User != nil {
		return fail("url_credentials", "the URL must not contain a user name or password")
	}
	if p := u.Port(); p != "" && p != "443" {
		return fail("url_port", "only the default https port (443) is allowed")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if msg := publicHostnameProblem(host); msg != "" {
		return fail("url_host", msg)
	}
	if len(allow) > 0 && !hostAllowed(host, allow) {
		return fail("url_host_not_allowed", "this host is not in the workspace's asset host allowlist")
	}
	if ext := strings.ToLower(path.Ext(u.Path)); ext != "" {
		ok := false
		for _, e := range extensionsFor(kind, role) {
			if e == ext {
				ok = true
			}
		}
		if !ok && role == rolePoster {
			return fail("url_extension", "a poster must be an image ("+strings.Join(imageExt, ", ")+")")
		}
		if !ok {
			return fail("url_extension", fmt.Sprintf("a %s asset must be one of %s, not %s", kind, strings.Join(extensionsFor(kind, role), ", "), ext))
		}
	}
	u.Scheme, u.Host, u.Fragment = "https", host, ""
	return u.String(), nil
}

// publicHostnameProblem returns "" when host looks like a public DNS name.
func publicHostnameProblem(host string) string {
	if host == "" {
		return "the URL needs a host name"
	}
	if net.ParseIP(host) != nil {
		return "use a domain name, not an IP address"
	}
	if len(host) > 253 || !strings.Contains(host, ".") {
		return "the host must be a fully qualified domain name"
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".lan", ".home", ".corp", ".intranet", ".home.arpa", ".localdomain"} {
		if strings.HasSuffix(host, suffix) {
			return "private host names are not allowed"
		}
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "the host name is not valid"
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return "the host name must be ASCII (use the punycode form for international names)"
			}
		}
	}
	if host == "localhost" {
		return "private host names are not allowed"
	}
	return ""
}

// hostAllowed reports whether host matches an allowlist entry: an exact name or "*.suffix" (any subdomain).
func hostAllowed(host string, allow []string) bool {
	host = strings.ToLower(host)
	for _, a := range allow {
		a = strings.ToLower(strings.TrimSpace(a))
		switch {
		case a == "":
		case strings.HasPrefix(a, "*."):
			if strings.HasSuffix(host, a[1:]) && len(host) > len(a)-1 {
				return true
			}
		case host == a:
			return true
		}
	}
	return false
}

// ContentTypeAcceptable decides whether a Content-Type returned for an asset URL is plausible for its kind.
// An empty or unparsable header is tolerated (many CDNs send none); only clearly wrong types (HTML error
// pages, JSON, images where a model is expected, ...) fail.
func ContentTypeAcceptable(kind, contentType string) bool {
	contentType = strings.TrimSpace(contentType)
	if contentType == "" {
		return true
	}
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return true
	}
	mt = strings.ToLower(mt)
	switch {
	case strings.HasPrefix(mt, "text/"), mt == "application/json", mt == "application/xml", mt == "application/xhtml+xml",
		mt == "application/javascript", mt == "application/x-www-form-urlencoded":
		return false
	}
	generic := mt == "application/octet-stream" || mt == "binary/octet-stream" || mt == "application/x-binary"
	switch kind {
	case KindGLB, KindUSDZ:
		return !(strings.HasPrefix(mt, "image/") || strings.HasPrefix(mt, "video/") || strings.HasPrefix(mt, "audio/"))
	case KindImage360:
		return strings.HasPrefix(mt, "image/") || generic
	default: // overlays are a 2D image or a glb: anything but audio / video passes
		return !(strings.HasPrefix(mt, "video/") || strings.HasPrefix(mt, "audio/"))
	}
}

// ---- share links -------------------------------------------------------------------------------------------

// ShareLink is a signed customer link to a product's try-on page.
type ShareLink struct {
	ID            uuid.UUID  `json:"id"`
	ProductID     uuid.UUID  `json:"product_id"`
	ContactID     *uuid.UUID `json:"contact_id"`
	Label         string     `json:"label"`
	Channel       string     `json:"channel" ts:"LinkChannel | (string & {})"`
	State         string     `json:"state" ts:"LinkState"`
	ExpiresAt     time.Time  `json:"expires_at"`
	RevokedAt     *time.Time `json:"revoked_at"`
	RevokedReason string     `json:"revoked_reason,omitempty"`
	OpenedAt      *time.Time `json:"opened_at"`
	LastViewedAt  *time.Time `json:"last_viewed_at"`
	ViewsCount    int        `json:"views_count"`
	CreatedBy     string     `json:"created_by,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`

	// URL and Token are the bearer secret: only returned to callers holding try.link.manage.
	URL   string `json:"url,omitempty"`
	Token string `json:"token,omitempty"`
	// Reused is set on POST /share-links when an identical live link was returned instead of a new one (the
	// status is 200 instead of 201; the SDK hides the status, so the body says it too).
	Reused *bool `json:"reused,omitempty"`

	TokenHash string `json:"-"`
}

// StateAt derives the link state: revoked wins over expired.
func (l ShareLink) StateAt(now time.Time) string {
	switch {
	case l.RevokedAt != nil:
		return LinkRevoked
	case !now.Before(l.ExpiresAt):
		return LinkExpired
	}
	return LinkActive
}

// ShareLinkInput is the body of POST /v1/try/share-links.
type ShareLinkInput struct {
	ProductID uuid.UUID  `json:"product_id" ts:"!"`
	ContactID *uuid.UUID `json:"contact_id" ts:"null"`
	TTLHours  *int       `json:"ttl_hours"`
	Label     string     `json:"label"`
	Channel   string     `json:"channel" ts:"'instagram' | 'live_stream' | 'manual' | 'messenger' | 'pos' | 'web' | 'whatsapp'"`
}

// ---- sessions ----------------------------------------------------------------------------------------------

// Session is one viewing visit of a share link.
type Session struct {
	ID          uuid.UUID   `json:"id"`
	LinkID      uuid.UUID   `json:"link_id"`
	ProductID   uuid.UUID   `json:"product_id"`
	ContactID   *uuid.UUID  `json:"contact_id,omitempty" ts:"null"` // of the link (staff views only)
	StartedAt   time.Time   `json:"started_at"`
	LastEventAt time.Time   `json:"last_event_at"`
	DurationMS  int         `json:"duration_ms"`
	ARLaunched  bool        `json:"ar_launched"`
	ARLaunches  int         `json:"ar_launches"`
	Rotations   int         `json:"rotations"`
	CTAClicked  bool        `json:"cta_clicked"`
	CTAClicks   int         `json:"cta_clicks"`
	Converted   bool        `json:"converted"`
	ConvertedAt *time.Time  `json:"converted_at"`
	Device      DeviceClass `json:"device"`
	OS          OsName      `json:"os"`
}

// EventInput is the body of POST /public/v1/try/experiences/{token}/events.
type EventInput struct {
	Type       VisitEventType `json:"type" ts:"!"`
	DurationMS *int64         `json:"duration_ms"`
	SessionID  *uuid.UUID     `json:"session_id"`
}

// Validate checks the event shape.
func (e EventInput) Validate() error {
	var fes []apperr.FieldError
	ok := false
	for _, t := range EventTypes {
		if e.Type == t {
			ok = true
		}
	}
	if !ok {
		fes = append(fes, apperr.Field("type", "invalid", "type must be one of "+strings.Join(EventTypes, ", ")))
	}
	if e.DurationMS != nil && (*e.DurationMS < 0 || *e.DurationMS > maxDurationMS) {
		fes = append(fes, apperr.Field("duration_ms", "out_of_range", "duration_ms must be between 0 and 86400000"))
	}
	if e.SessionID != nil && *e.SessionID == uuid.Nil {
		fes = append(fes, apperr.Field("session_id", "invalid", "session_id is not valid"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid event", fes...)
	}
	return nil
}

// clampDuration bounds a client-reported visit duration: it can never exceed the wall-clock time since the
// session started (plus a small slack for timer skew) nor the configured cap, so a forged beacon cannot
// inflate the engagement figures.
func clampDuration(reportedMS int64, started, now time.Time, capMS int64) int64 {
	if reportedMS < 0 {
		return 0
	}
	limit := now.Sub(started).Milliseconds() + durationSlackMS
	if limit < 0 {
		limit = 0
	}
	if capMS > 0 && limit > capMS {
		limit = capMS
	}
	if reportedMS > limit {
		return limit
	}
	return reportedMS
}

// applyEvent applies one event to a session (pure: no I/O, the caller persists the result). Counters only
// grow, the duration never shrinks, and a view on an existing session changes nothing but the duration, so
// a client retry cannot double count.
func applyEvent(s Session, typ string, durationMS *int64, now time.Time, capMS int64) Session {
	switch typ {
	case EvARLaunch:
		s.ARLaunched = true
		s.ARLaunches++
	case EvRotate:
		s.Rotations++
	case EvCTAClick:
		s.CTAClicked = true
		s.CTAClicks++
	}
	if durationMS != nil {
		if d := clampDuration(*durationMS, s.StartedAt, now, capMS); d > int64(s.DurationMS) {
			s.DurationMS = int(d)
		}
	}
	if now.After(s.LastEventAt) {
		s.LastEventAt = now
	}
	return s
}

// ClassifyUserAgent returns the device class and OS of a browser User-Agent. It is a coarse classifier for
// analytics (which devices can open AR), not a fingerprint: nothing else is derived from the header.
func ClassifyUserAgent(ua string) (device, os string) {
	if strings.TrimSpace(ua) == "" {
		return DeviceUnknown, OSOther
	}
	l := strings.ToLower(ua)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(l, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("iphone", "ipad", "ipod"):
		os = OSiOS
	case has("android"):
		os = OSAndroid
	case has("windows"):
		os = OSWindows
	case has("macintosh", "mac os x"):
		os = OSMacOS
	case has("linux", "x11", "cros"):
		os = OSLinux
	default:
		os = OSOther
	}
	switch {
	case has("ipad", "tablet", "kindle", "silk/"), os == OSAndroid && !has("mobile"):
		device = DeviceTablet
	case has("iphone", "ipod", "mobile", "windows phone"), os == OSAndroid:
		device = DeviceMobile
	case os == OSOther:
		device = DeviceUnknown
	default:
		device = DeviceDesktop
	}
	return device, os
}

// IsBot reports crawlers and link-preview fetchers, whose requests must not count as customer visits.
func IsBot(ua string) bool {
	l := strings.ToLower(ua)
	for _, s := range []string{"bot", "crawler", "spider", "slurp", "facebookexternalhit", "facebot", "whatsapp", "preview",
		"headlesschrome", "lighthouse", "pingdom", "uptimerobot", "curl/", "wget/", "python-requests", "go-http-client", "okhttp"} {
		if strings.Contains(l, s) {
			return true
		}
	}
	return false
}

// ---- checkout correlation ----------------------------------------------------------------------------------

// refPrefix marks a checkout link as issued from a try page. checkout echoes the link's conversation_id on
// checkout.link.completed (D-122), which is how a later order is attributed back to the visit.
const refPrefix = "try:"

// conversationRef is the LinkInput.ConversationID of a cart link issued for a visit.
func conversationRef(linkID uuid.UUID, sessionID *uuid.UUID) string {
	if sessionID != nil && *sessionID != uuid.Nil {
		return refPrefix + linkID.String() + ":" + sessionID.String()
	}
	return refPrefix + linkID.String()
}

// parseConversationRef reverses conversationRef; ok is false for any other conversation id.
func parseConversationRef(s string) (linkID uuid.UUID, sessionID *uuid.UUID, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(s), refPrefix)
	if !found {
		return uuid.Nil, nil, false
	}
	first, second, hasSecond := strings.Cut(rest, ":")
	id, err := uuid.Parse(first)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, nil, false
	}
	if hasSecond {
		sid, err := uuid.Parse(second)
		if err != nil || sid == uuid.Nil {
			return uuid.Nil, nil, false
		}
		return id, &sid, true
	}
	return id, nil, true
}

// ---- analytics ---------------------------------------------------------------------------------------------

// rateBP returns part/whole in basis points (rounded half up); 0 when whole is 0.
func rateBP(part, whole int64) int64 {
	if whole <= 0 || part <= 0 {
		return 0
	}
	return (part*10000 + whole/2) / whole
}
