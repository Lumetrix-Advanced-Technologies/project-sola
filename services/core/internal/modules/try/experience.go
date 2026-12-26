package try

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/linktoken"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ExperienceState is one of the experience states: what the page should render below.
type ExperienceState = string

// Experience states: what the page should render.
const (
	StateReady       ExperienceState = "ready"       // at least one asset to show
	StateNoAssets    ExperienceState = "no_assets"   // the product is sellable but nothing viewable is published (yet)
	StateUnavailable ExperienceState = "unavailable" // the product left the catalog or is archived
)

// ViewerMode is one of the viewer modes the page can offer, in default-preference order below.
type ViewerMode = string

// Viewer modes the page can offer, in default-preference order.
const (
	Mode3D        ViewerMode = "3d"
	Mode360       ViewerMode = "360"
	ModeAR        ViewerMode = "ar"
	ModeFaceTryOn ViewerMode = "face_tryon"
	ModeEarTryOn  ViewerMode = "ear_tryon"
	ModeWristTry  ViewerMode = "wrist_tryon"
)

// prefetchReuse is how long a prefetched cart link (cta_prefetch) is shared by the viewers of one share link:
// cart links are single-use, so a short window bounds both link creation and the chance two people collide.
const prefetchReuse = 10 * time.Minute

// clientMeta is what the public handlers learn about the caller. The IP is used for nothing but the
// platform's rate limit; only the device class derived from the User-Agent is stored.
type clientMeta struct {
	IP        string
	UserAgent string
}

// ---- wire types (public) -----------------------------------------------------------------------------------

// PublicAsset is an asset as the customer's page sees it: ready, enabled and flag-allowed assets only.
type PublicAsset struct {
	ID          uuid.UUID     `json:"id"`
	Kind        AssetKind     `json:"kind"`
	Name        string        `json:"name"`
	URL         string        `json:"url"`
	PosterURL   *string       `json:"poster_url"`
	SizeBytes   *int64        `json:"size_bytes"`
	ContentType string        `json:"content_type"`
	Metadata    AssetMetadata `json:"metadata"`
}

// PublicPrice is the live price quote of the product (seasonal / event / off-season logic of owletly stock).
type PublicPrice struct {
	AmountMinor int64      `json:"amount_minor"`
	ListMinor   int64      `json:"list_minor"`
	Currency    string     `json:"currency"`
	Display     string     `json:"display"` // formatted for people, e.g. ৳1,299.00
	OnSale      bool       `json:"on_sale"`
	Rule        string     `json:"rule"`
	Detail      string     `json:"detail,omitempty"`
	EventName   string     `json:"event_name,omitempty"`
	PreOrder    bool       `json:"pre_order"`
	ValidUntil  *time.Time `json:"valid_until,omitempty"`
}

// PublicProduct is the catalog data shown with the viewer.
type PublicProduct struct {
	ID           uuid.UUID         `json:"id"`
	SKU          string            `json:"sku"`
	Name         string            `json:"name"`
	NameBN       string            `json:"name_bn,omitempty"`
	Description  string            `json:"description,omitempty"`
	Category     string            `json:"category,omitempty"`
	Images       []string          `json:"images,omitempty"`
	Attributes   map[string]string `json:"attributes,omitempty"`
	VariantCount int               `json:"variant_count"`
	Active       bool              `json:"active"`    // false once the product is archived
	Available    bool              `json:"available"` // sellable right now (a pre-order counts)
	Price        *PublicPrice      `json:"price"`     // null when the theme hides prices or no quote is available
}

// ExperienceLink is the link header.
type ExperienceLink struct {
	ID        uuid.UUID `json:"id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ARSupport says which AR launchers the available assets can feed.
type ARSupport struct {
	QuickLook   bool `json:"quick_look"`   // iOS: a usdz exists
	SceneViewer bool `json:"scene_viewer"` // Android: a glb exists
	WebXR       bool `json:"webxr"`        // browsers with WebXR: a glb exists
}

// Viewer is the configuration of the page.
type Viewer struct {
	Theme       ViewerTheme  `json:"theme"`
	Modes       []ViewerMode `json:"modes"`
	DefaultMode string       `json:"default_mode" ts:"'' | '360' | '3d' | 'ar' | 'ear_tryon' | 'face_tryon' | 'wrist_tryon'"`
	AR          ARSupport    `json:"ar"`
}

// CheckoutCTA describes the order button. With cta_prefetch off, URL is null and the page calls
// POST .../checkout when the button is tapped (the cart link is created then).
type CheckoutCTA struct {
	Available bool    `json:"available"`
	Label     string  `json:"label,omitempty"`
	LabelBN   string  `json:"label_bn,omitempty"`
	URL       *string `json:"url"`
	Reason    string  `json:"reason,omitempty" ts:"'disabled' | 'links_unavailable' | 'not_sellable'"` // why it is unavailable: disabled | links_unavailable | not_sellable
}

// Experience is GET /public/v1/try/experiences/{token}.
type Experience struct {
	State ExperienceState `json:"state"`
	Link  ExperienceLink  `json:"link"`
	// Merchant is the seller header, the same one the shop's checkout pages show (name, colour and the "Powered by
	// owletly" footer choice, BUG-0625); viewer.theme's brand_name, logo_url and primary override it on this page.
	Merchant contracts.PublicMerchant `json:"merchant" ts:"?"`
	Product  *PublicProduct           `json:"product"`
	Assets   []PublicAsset            `json:"assets"`
	Viewer   Viewer                   `json:"viewer"`
	Checkout CheckoutCTA              `json:"checkout"`
}

// EventResult is the answer to a recorded event.
type EventResult struct {
	SessionID *uuid.UUID `json:"session_id"`
	Recorded  bool       `json:"recorded"`
	Started   bool       `json:"started"`
	Reason    string     `json:"reason,omitempty"` // why nothing was recorded: bot
}

// CheckoutInput is the body of POST .../checkout.
type CheckoutInput struct {
	SessionID *uuid.UUID `json:"session_id"`
}

// CheckoutResult is the cart link behind the order button.
type CheckoutResult struct {
	URL       string     `json:"url"`
	SessionID *uuid.UUID `json:"session_id"`
}

// ---- token / link resolution -------------------------------------------------------------------------------

// verifyToken checks signature and expiry and maps failures to the public 404 codes.
func (s *service) verifyToken(token string) (linktoken.Parsed, error) {
	tp, err := s.sign.Verify(token, s.now())
	switch {
	case err == nil:
		return tp, nil
	case err == linktoken.ErrExpired:
		return linktoken.Parsed{}, errLinkExpired
	}
	return linktoken.Parsed{}, errLinkNotFound
}

// enter verifies a token and the module guard for the tenant it carries (enablement, suspension, kill switch).
func (s *service) enter(ctx context.Context, token string) (linktoken.Parsed, error) {
	tp, err := s.verifyToken(token)
	if err != nil {
		return linktoken.Parsed{}, err
	}
	if err := httpx.CheckModuleFor(ctx, tp.TenantID); err != nil {
		return linktoken.Parsed{}, err
	}
	return tp, nil
}

// loadActiveLink loads the link behind a verified token and requires it to be unrevoked, unexpired and the
// very link the token was minted for (hash check on top of the MAC).
func (s *service) loadActiveLink(ctx context.Context, tx pgx.Tx, tp linktoken.Parsed, token string, now time.Time) (ShareLink, error) {
	l, err := s.st.getLink(ctx, tx, tp.LinkID, false)
	if err != nil {
		if apperr.IsNotFound(err) {
			return ShareLink{}, errLinkNotFound
		}
		return ShareLink{}, err
	}
	// the token issued, or the same link re-derived under a listed secret (shown again after a rotation, BUG-1001)
	if !linktoken.Matches(token, l.TokenHash) && !s.sign.Derives(token, l.ID, tp.TenantID, l.ExpiresAt.Truncate(time.Second)) {
		return ShareLink{}, errLinkNotFound
	}
	switch {
	case l.RevokedAt != nil:
		return ShareLink{}, errLinkRevoked
	case !now.Before(l.ExpiresAt):
		return ShareLink{}, errLinkExpired
	}
	return l, nil
}

// hit counts one request against a per-link hourly budget (fixed window; fails open if the cache is down).
func (s *service) hit(ctx context.Context, tenantID, linkID uuid.UUID, what string, limit int) error {
	if limit <= 0 {
		return nil
	}
	key := fmt.Sprintf("try:%s:%s:%s", tenantID, linkID, what)
	n, err := s.d.Cache.Incr(ctx, key, time.Hour)
	if err != nil {
		s.d.Log.Warn("try: rate counter unavailable; allowing request", "err", err)
		return nil
	}
	if n <= int64(limit) {
		return nil
	}
	retry := 3600
	if ttl, err := s.d.Cache.TTL(ctx, key); err == nil && ttl > 0 {
		retry = int(math.Ceil(ttl.Seconds()))
	}
	return apperr.RateLimited("too many requests on this link; please try again later").WithMeta("retry_after", retry)
}

// ---- the page ----------------------------------------------------------------------------------------------

// productView loads the catalog side of the page.
func (s *service) productView(ctx context.Context, tenantID, productID uuid.UUID, cfg Settings, now time.Time) (*PublicProduct, error) {
	cat, err := s.catalog()
	if err != nil {
		return nil, err
	}
	p, err := cat.GetProduct(ctx, tenantID, productID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	pp := &PublicProduct{ID: p.ID, SKU: p.SKU, Name: p.Name, NameBN: p.NameBN, Description: p.Description, Category: p.Category,
		Images: p.Images, Attributes: p.Attributes, VariantCount: p.VariantCount, Active: p.Active}
	if !p.Active {
		return pp, nil
	}
	q, err := cat.QuotePrice(ctx, tenantID, productID, now)
	if err != nil {
		s.d.Log.Warn("try: price quote failed", "err", err, "product_id", productID)
		pp.Available = true // the product is active; without a quote we cannot tell season rules, so do not hide it
		return pp, nil
	}
	pp.Available = q.Available || q.PreOrder
	if cfg.ViewerTheme.ShowPrice {
		list := q.ListPrice
		if list.Currency == "" && list.Minor == 0 {
			list = q.Price
		}
		pp.Price = &PublicPrice{AmountMinor: q.Price.Minor, ListMinor: list.Minor, Currency: q.Price.Currency, Display: q.Price.Format(),
			OnSale: list.Minor > q.Price.Minor, Rule: q.Rule, Detail: q.Detail, EventName: q.EventName, PreOrder: q.PreOrder, ValidUntil: q.ValidUntil}
	}
	return pp, nil
}

// servedAssets filters a product's ready assets down to what customers may see: the kind must be enabled for
// the workspace and its family's feature flag must be on.
func (s *service) servedAssets(ctx context.Context, tenantID uuid.UUID, cfg Settings, all []Asset) []PublicAsset {
	viewer3d := s.d.Flags.Enabled(ctx, tenantID, FlagViewer3D)
	faceAR := s.d.Flags.Enabled(ctx, tenantID, FlagFaceAR)
	out := make([]PublicAsset, 0, len(all))
	for _, a := range all {
		if a.Status != StatusReady || !cfg.kindEnabled(a.Kind) {
			continue
		}
		if IsOverlayKind(a.Kind) && !faceAR || !IsOverlayKind(a.Kind) && !viewer3d {
			continue
		}
		out = append(out, PublicAsset{ID: a.ID, Kind: a.Kind, Name: a.Name, URL: a.URL, PosterURL: a.PosterURL, SizeBytes: a.SizeBytes,
			ContentType: a.ContentType, Metadata: a.Metadata})
	}
	return out
}

// viewerFor derives the modes the page can offer from the assets it will receive.
func viewerFor(theme ViewerTheme, assets []PublicAsset) Viewer {
	has := map[string]bool{}
	for _, a := range assets {
		has[a.Kind] = true
	}
	v := Viewer{Theme: theme, Modes: []string{}}
	v.AR = ARSupport{QuickLook: has[KindUSDZ], SceneViewer: has[KindGLB], WebXR: has[KindGLB]}
	if has[KindGLB] || has[KindUSDZ] {
		v.Modes = append(v.Modes, Mode3D)
	}
	if has[KindImage360] {
		v.Modes = append(v.Modes, Mode360)
	}
	if v.AR.QuickLook || v.AR.SceneViewer {
		v.Modes = append(v.Modes, ModeAR)
	}
	if has[KindFaceOverlay] {
		v.Modes = append(v.Modes, ModeFaceTryOn)
	}
	if has[KindEarOverlay] {
		v.Modes = append(v.Modes, ModeEarTryOn)
	}
	if has[KindWristOverlay] {
		v.Modes = append(v.Modes, ModeWristTry)
	}
	if len(v.Modes) > 0 {
		v.DefaultMode = v.Modes[0]
	}
	return v
}

// Experience resolves a share link into the page: product, live price, assets, viewer config and the order button.
func (s *service) Experience(ctx context.Context, token string) (Experience, error) {
	tp, err := s.enter(ctx, token)
	if err != nil {
		return Experience{}, err
	}
	cfg, err := s.settings(ctx, tp.TenantID)
	if err != nil {
		return Experience{}, err
	}
	now := s.now()
	var link ShareLink
	var assets []Asset
	if err := s.d.DB.InTenantReadTx(ctx, tp.TenantID, func(tx pgx.Tx) error {
		var err error
		if link, err = s.loadActiveLink(ctx, tx, tp, token, now); err != nil {
			return err
		}
		assets, err = s.st.readyAssets(ctx, tx, link.ProductID)
		return err
	}); err != nil {
		return Experience{}, err
	}
	product, err := s.productView(ctx, tp.TenantID, link.ProductID, cfg, now)
	if err != nil {
		return Experience{}, err
	}
	exp := Experience{Link: ExperienceLink{ID: link.ID, ExpiresAt: link.ExpiresAt}, Merchant: s.merchant(ctx, tp.TenantID), Product: product,
		Assets: []PublicAsset{}, Checkout: CheckoutCTA{URL: nil}}
	if product == nil || !product.Active {
		exp.State = StateUnavailable
		exp.Viewer = viewerFor(cfg.ViewerTheme, nil)
		exp.Checkout.Reason = "not_sellable"
		s.experiences.WithLabelValues(exp.State).Inc()
		return exp, nil
	}
	exp.Assets = s.servedAssets(ctx, tp.TenantID, cfg, assets)
	exp.Viewer = viewerFor(cfg.ViewerTheme, exp.Assets)
	exp.State = StateReady
	if len(exp.Assets) == 0 {
		exp.State = StateNoAssets
	}
	exp.Checkout = s.checkoutCTA(ctx, tp.TenantID, link, product, cfg)
	s.experiences.WithLabelValues(exp.State).Inc()
	return exp, nil
}

// merchant is the seller header of the page (BUG-0625): checkout's, so the try-on page shows the same shop and the
// same "Powered by owletly" choice as the checkout the order button leads to. Without checkout (or when it fails) the
// workspace's name with the footer shown: only a paid plan's explicit choice hides it (B-08), never a missing answer.
func (s *service) merchant(ctx context.Context, tenantID uuid.UUID) contracts.PublicMerchant {
	if lp, err := ports.Get[contracts.Links](s.d.Ports); err == nil {
		if mb, ok := lp.(contracts.MerchantBrand); ok {
			m, err := mb.PublicMerchant(ctx, tenantID)
			if err == nil {
				return m
			}
			s.d.Log.Warn("try: checkout's merchant header unavailable; using the workspace name", "err", err)
		}
	}
	name := ""
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tenantID); err == nil {
			name = p.Name
		}
	}
	return contracts.FallbackMerchant(name)
}

// checkoutCTA decides whether the order button works and, with cta_prefetch, issues its cart link.
func (s *service) checkoutCTA(ctx context.Context, tenantID uuid.UUID, link ShareLink, p *PublicProduct, cfg Settings) CheckoutCTA {
	cta := CheckoutCTA{Label: cfg.ViewerTheme.CTALabel, LabelBN: cfg.ViewerTheme.CTALabelBN}
	switch {
	case !cfg.CTAEnabled:
		cta.Reason = "disabled"
	case !p.Available:
		cta.Reason = "not_sellable"
	case !ports.Has[contracts.Links](s.d.Ports):
		cta.Reason = "links_unavailable"
	default:
		cta.Available = true
	}
	if !cta.Available || !cfg.CTAPrefetch {
		return cta
	}
	url, err := s.prefetchedCartLink(ctx, tenantID, link, cfg)
	if err != nil {
		s.d.Log.Warn("try: prefetching the cart link failed", "err", err)
		cta.Available, cta.Reason = false, "links_unavailable"
		return cta
	}
	cta.URL = &url
	return cta
}

// prefetchedCartLink issues (or re-uses within prefetchReuse) the cart link of a viewed page.
func (s *service) prefetchedCartLink(ctx context.Context, tenantID uuid.UUID, link ShareLink, cfg Settings) (string, error) {
	key := fmt.Sprintf("try:cta:%s:%s", tenantID, link.ID)
	if b, ok, err := s.d.Cache.Get(ctx, key); err == nil && ok {
		var c struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(b, &c) == nil && c.URL != "" {
			return c.URL, nil
		}
	}
	url, err := s.issueCartLink(ctx, tenantID, link, nil, cfg)
	if err != nil {
		return "", err
	}
	if b, err := json.Marshal(map[string]string{"url": url}); err == nil {
		if err := s.d.Cache.Set(ctx, key, b, prefetchReuse); err != nil {
			s.d.Log.Warn("try: caching the cart link failed", "err", err)
		}
	}
	return url, nil
}

// issueCartLink asks owletly checkout for a single-use cart link of the viewed product. The link carries a
// "try:<link>[:<session>]" conversation id, which checkout echoes on checkout.link.completed, so the order can
// be attributed to the visit (onLinkCompleted).
func (s *service) issueCartLink(ctx context.Context, tenantID uuid.UUID, link ShareLink, sessionID *uuid.UUID, cfg Settings) (string, error) {
	lp, err := ports.Get[contracts.Links](s.d.Ports)
	if err != nil {
		s.ctaLinks.WithLabelValues("unavailable").Inc()
		return "", apperr.Unavailable("checkout_unavailable", "ordering is not available right now")
	}
	url, _, err := lp.IssueOrderLink(ctx, tenantID, contracts.LinkInput{
		Purpose: contracts.LinkCheckout, ContactID: link.ContactID, Channel: contracts.ChannelWeb,
		ConversationID: conversationRef(link.ID, sessionID),
		Cart:           []contracts.CartLine{{ProductID: link.ProductID, Qty: qty.Int(1)}},
		TTL:            time.Duration(cfg.CTALinkTTLHours) * time.Hour,
	})
	if err != nil {
		s.ctaLinks.WithLabelValues("error").Inc()
		return "", err
	}
	s.ctaLinks.WithLabelValues("issued").Inc()
	return url, nil
}

// ---- visit events ------------------------------------------------------------------------------------------

// RecordEvent records one visit event. A view without session_id starts a visit; any other event without a
// session_id joins the link's latest visit when it is fresh (session_window_minutes), else starts one.
func (s *service) RecordEvent(ctx context.Context, token string, in EventInput, meta clientMeta) (EventResult, error) {
	if err := in.Validate(); err != nil {
		return EventResult{}, err
	}
	tp, err := s.enter(ctx, token)
	if err != nil {
		return EventResult{}, err
	}
	if IsBot(meta.UserAgent) {
		s.visitEvents.WithLabelValues("bot").Inc()
		return EventResult{Recorded: false, Reason: "bot"}, nil
	}
	cfg, err := s.settings(ctx, tp.TenantID)
	if err != nil {
		return EventResult{}, err
	}
	if err := s.hit(ctx, tp.TenantID, tp.LinkID, "events", cfg.EventsPerLinkPerHour); err != nil {
		return EventResult{}, err
	}
	res, _, err := s.recordVisit(ctx, tp, token, in.Type, in.DurationMS, in.SessionID, meta, cfg)
	return res, err
}

// recordVisit finds or starts the session and applies the event inside one transaction.
func (s *service) recordVisit(ctx context.Context, tp linktoken.Parsed, token, typ string, durationMS *int64, sessionID *uuid.UUID,
	meta clientMeta, cfg Settings) (EventResult, ShareLink, error) {
	device, os := ClassifyUserAgent(meta.UserAgent)
	now := s.now()
	var res EventResult
	var link ShareLink
	err := s.d.DB.InTenantTx(ctx, tp.TenantID, func(tx pgx.Tx) error {
		var err error
		if link, err = s.loadActiveLink(ctx, tx, tp, token, now); err != nil {
			return err
		}
		var sess Session
		start := false
		switch {
		case sessionID != nil:
			if sess, err = s.st.getSessionOfLink(ctx, tx, *sessionID, link.ID, true); err != nil {
				if apperr.IsNotFound(err) {
					return &apperr.Error{Kind: apperr.KindNotFound, Code: "session_not_found", Message: "no such visit on this link"}
				}
				return err
			}
		case typ == EvView:
			start = true
		default:
			found, ok, err := s.st.latestSession(ctx, tx, link.ID, now.Add(-cfg.sessionWindow()))
			if err != nil {
				return err
			}
			if ok {
				sess = found
			} else {
				start = true
			}
		}
		if start {
			if err := s.hit(ctx, tp.TenantID, link.ID, "sessions", cfg.SessionsPerLinkPerHour); err != nil {
				return err
			}
			sess = Session{ID: ids.New(), LinkID: link.ID, ProductID: link.ProductID, StartedAt: now, LastEventAt: now, Device: device, OS: os}
		}
		sess = applyEvent(sess, typ, durationMS, now, cfg.maxSessionMS())
		if start {
			if err := s.st.insertSession(ctx, tx, tp.TenantID, sess); err != nil {
				return err
			}
			if err := s.st.markLinkViewed(ctx, tx, link.ID, now); err != nil {
				return err
			}
		} else if err := s.st.saveSession(ctx, tx, sess); err != nil {
			return err
		}
		id := sess.ID
		res = EventResult{SessionID: &id, Recorded: true, Started: start}
		return nil
	})
	if err == nil {
		s.visitEvents.WithLabelValues(typ).Inc()
	}
	return res, link, err
}

// Checkout is the order button: it records the CTA click and creates the single-use cart link of the product.
func (s *service) Checkout(ctx context.Context, token string, in CheckoutInput, meta clientMeta) (CheckoutResult, error) {
	tp, err := s.enter(ctx, token)
	if err != nil {
		return CheckoutResult{}, err
	}
	cfg, err := s.settings(ctx, tp.TenantID)
	if err != nil {
		return CheckoutResult{}, err
	}
	if !cfg.CTAEnabled {
		return CheckoutResult{}, apperr.Unprocessable("cta_disabled", "ordering from this page is switched off")
	}
	if err := s.hit(ctx, tp.TenantID, tp.LinkID, "events", cfg.EventsPerLinkPerHour); err != nil {
		return CheckoutResult{}, err
	}
	if IsBot(meta.UserAgent) {
		return CheckoutResult{}, apperr.Forbidden("not_available", "ordering is not available to automated clients")
	}
	// the product must still be sellable: do not hand out a cart link for something the shop stopped selling
	now := s.now()
	link, err := db.TenantRead(ctx, s.d.DB, tp.TenantID, func(tx pgx.Tx) (ShareLink, error) {
		return s.loadActiveLink(ctx, tx, tp, token, now)
	})
	if err != nil {
		return CheckoutResult{}, err
	}
	p, err := s.productView(ctx, tp.TenantID, link.ProductID, cfg, now)
	if err != nil {
		return CheckoutResult{}, err
	}
	if p == nil || !p.Available {
		return CheckoutResult{}, apperr.Unprocessable("product_unavailable", "this product cannot be ordered right now")
	}
	// click first: the customer did tap, even if ordering turns out to be unavailable
	ev, _, err := s.recordVisit(ctx, tp, token, EvCTAClick, nil, in.SessionID, meta, cfg)
	if err != nil {
		return CheckoutResult{}, err
	}
	url, err := s.issueCartLink(ctx, tp.TenantID, link, ev.SessionID, cfg)
	if err != nil {
		return CheckoutResult{}, err
	}
	return CheckoutResult{URL: url, SessionID: ev.SessionID}, nil
}
