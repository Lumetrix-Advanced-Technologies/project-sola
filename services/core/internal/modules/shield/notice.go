package shield

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// The shopper fraud-check notice (public beta, track D1; D-1686).
//
// The Owletly network is lawful because the shopper is told about it where the order is taken: every shopper page
// (checkout, advance fee, order tracking, try, play; apps/checkout lib/networkNotice.ts, and shield's own advance page)
// shows the EN and BN text of kb/legal/drafts/shopper-page-footer.md §3, "How your information is used". The checkout
// page sends the version it showed with the order and checkout keeps it on the order's consent record
// (contracts.ShopperNotices). An order reaches the network only when it was taken under the version an operator
// recorded as current (setting network_notice_version, global only; networkEligible):
//
//   - an order taken on a checkout page: the version on its checkout consent;
//   - an order from the merchant's own WooCommerce shop (network_share_woocommerce on): the snippet of
//     GET /v1/shield/network-notice shows the notice on that shop's checkout and writes the version it showed on the
//     order (meta _owletly_network_notice_version), which connect's import carries onto the order
//     (contracts.MarketplaceRef.NoticeVersion); an order without it (an older snippet, none) is not shared;
//   - every other order (entered by staff, a conversation, POS, a draft confirmed before the notice, a platform import)
//     has no notice and stays merchant-local; it still counts in the merchant's own history.
//
// With no version recorded nothing is shared. "The default stays on only once a notice version is recorded; otherwise
// the flag flips to false at graduation" (beta plan D1) is StartLiveEpoch: the moment the database becomes live (the
// first migrate of a fresh data plane, or a confirmed in-place graduation) shield.network_sharing is switched off,
// globally and for every workspace, unless the version the pages show is recorded as current. An operator then records
// the version and switches the flag on again. The live gate shield.network_notice_recorded reports the state.

// GateNetworkNotice is shield's live gate (module.LiveGater).
const GateNetworkNotice = "shield.network_notice_recorded"

// NoticePrivacyURL is Owletly's privacy policy, which the notice links.
const NoticePrivacyURL = "https://owletly.com/legal/privacy"

// Notice texts: §3 of the legal footer draft, {shop} standing for the shop's name (shown bold on the pages). The pages
// carry the same strings (TestShopperNoticeMatchesThePagesAndTheDraft).
const (
	noticeHeadingEN = "How your information is used"
	noticeHeadingBN = "আপনার তথ্য কীভাবে ব্যবহার হয়"
	noticeTextEN    = "{shop} uses Owletly to manage its orders. Your name, phone number and address are used to deliver your order " +
		"and to contact you about it, and are shared with the courier that delivers it. To prevent fake orders, your " +
		"order is checked for risk using your phone number in a protected (pseudonymised) form, past delivery results " +
		"from shops that use Owletly and, if {shop} has turned on the device check of its Owletly checkout page, a " +
		"random code that page keeps in your browser to recognise the device (also in a protected form, kept for 30 " +
		"days); no other shop sees your number, name, address or this code. Questions about your information: ask " +
		"{shop}, or write to privacy@owletly.com."
	noticeTextBN = "{shop} অর্ডার পরিচালনার জন্য Owletly ব্যবহার করে। আপনার নাম, ফোন নম্বর ও ঠিকানা আপনার অর্ডার " +
		"পৌঁছে দিতে এবং এ বিষয়ে আপনার সঙ্গে যোগাযোগ করতে ব্যবহার করা হয়, আর যে কুরিয়ার অর্ডারটি পৌঁছে " +
		"দেবে তাকে দেওয়া হয়। ভুয়া অর্ডার ঠেকাতে আপনার অর্ডারটির ঝুঁকি যাচাই করা হয়; এতে আপনার ফোন " +
		"নম্বর সুরক্ষিত (ছদ্মনাম) আকারে, Owletly ব্যবহারকারী দোকানগুলোর আগের ডেলিভারির ফলাফল এবং {shop} " +
		"তার Owletly চেকআউট পেজে ডিভাইস যাচাই চালু রাখলে ডিভাইসটি চেনার জন্য সেই পেজ আপনার ব্রাউজারে যে " +
		"এলোমেলো কোড রাখে তা (এটিও সুরক্ষিত আকারে, ৩০ দিন রাখা হয়) ব্যবহার করা হয়। অন্য কোনো দোকান " +
		"আপনার নম্বর, নাম, ঠিকানা বা এই কোড দেখতে পায় না। আপনার তথ্য নিয়ে প্রশ্ন থাকলে {shop}-কে " +
		"জিজ্ঞেস করুন, অথবা privacy@owletly.com-এ লিখুন।"
	noticeLinkEN = "Owletly privacy policy"
	noticeLinkBN = "Owletly গোপনীয়তা নীতি"
)

// noticeText is the notice for a shop (lang "bn" or "en"); an empty name reads "this shop".
func noticeText(lang, shop string) string {
	t, fallback := noticeTextEN, "This shop"
	if lang == "bn" {
		t, fallback = noticeTextBN, "এই দোকান"
	}
	if shop = strings.TrimSpace(shop); shop == "" {
		shop = fallback
	}
	return strings.ReplaceAll(t, "{shop}", shop)
}

// noticeCurrent reports whether an order taken under notice version v may be shared: a version is recorded as
// current and v is it.
func noticeCurrent(v string, cfg Settings) bool {
	return cfg.NetworkNoticeVersion != "" && v == cfg.NetworkNoticeVersion
}

// noticeOf is the shopper notice version an order of that provenance was taken under (D-1686): checkout's consent
// record for an Owletly-native order (contracts.ShopperNotices; "" without checkout), the version the merchant's
// WooCommerce checkout recorded on the order (the snippet's order meta, imported by connect) while
// network_share_woocommerce is on, "" for every other order. Only a version the shopper pages have shown
// (contracts.KnownShopperNotice) counts: anything else is "" (a WooCommerce order's meta is the merchant's shop's
// text, and order_origins.notice_version only takes a version-shaped value).
func (s *service) noticeOf(ctx context.Context, tenantID, orderID uuid.UUID, origin string, cfg Settings) (string, error) {
	v, err := s.recordedNotice(ctx, tenantID, orderID, origin, cfg)
	if err != nil || !contracts.KnownShopperNotice(v) {
		return "", err
	}
	return v, nil
}

// recordedNotice is the version noticeOf reads for the order's provenance, unchecked.
func (s *service) recordedNotice(ctx context.Context, tenantID, orderID uuid.UUID, origin string, cfg Settings) (string, error) {
	switch origin {
	case originWooCommerce:
		if !cfg.NetworkShareWooCommerce {
			return "", nil
		}
		op, err := s.orders()
		if err != nil {
			return "", err // retried: sales will be back
		}
		o, err := op.GetOrder(sysCtx(ctx), tenantID, orderID)
		switch {
		case apperr.IsNotFound(err):
			return "", nil
		case err != nil:
			return "", err
		case o.Source.Marketplace == nil:
			return "", nil
		}
		return o.Source.Marketplace.NoticeVersion, nil
	case OriginOwletly:
	default:
		return "", nil
	}
	sn, err := ports.Get[contracts.ShopperNotices](s.d.Ports)
	if err != nil {
		return "", nil // no checkout: no page showed the notice
	}
	return sn.NoticeVersion(ctx, tenantID, orderID)
}

// --- graduation: the flag flips off without a recorded notice ------------------------------------------------------

// liveEpochActor is who switched the flag off (platform.feature_flags.updated_by).
const liveEpochActor = "owletly live epoch (D-1686)"

// StartLiveEpoch implements module.LiveEpochStarter: unless shield's global network_notice_version is the version the
// shopper pages show (contracts.ShopperNoticeVersion), shield.network_sharing is switched off globally and for every
// workspace that has it on. It reads and writes platform rows only, through tx (it also runs in app.Migrate, before
// any module is initialised).
func (m *Module) StartLiveEpoch(ctx context.Context, tx pgx.Tx) (map[string]int64, error) {
	var recorded string
	err := tx.QueryRow(ctx, `SELECT coalesce(data->>'network_notice_version', '') FROM platform.module_settings
		WHERE module_id = $1 AND tenant_id IS NULL`, ModuleID).Scan(&recorded)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("shield: read the recorded notice version: %w", err)
	}
	if recorded == contracts.ShopperNoticeVersion {
		return map[string]int64{"network_sharing_switched_off": 0}, nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO platform.feature_flags (key, tenant_id, enabled, updated_by, updated_at)
		VALUES ($1, NULL, false, $2, now())
		ON CONFLICT ON CONSTRAINT feature_flags_scope_uq
		DO UPDATE SET enabled = false, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
		FlagNetworkSharing, liveEpochActor); err != nil {
		return nil, fmt.Errorf("shield: switch network sharing off: %w", err)
	}
	tag, err := tx.Exec(ctx, `UPDATE platform.feature_flags SET enabled = false, updated_by = $2, updated_at = now()
		WHERE key = $1 AND tenant_id IS NOT NULL AND enabled`, FlagNetworkSharing, liveEpochActor)
	if err != nil {
		return nil, fmt.Errorf("shield: switch network sharing off for workspaces: %w", err)
	}
	return map[string]int64{"network_sharing_switched_off": 1, "network_sharing_workspaces_switched_off": tag.RowsAffected()}, nil
}

// --- live gate -------------------------------------------------------------------------------------------------------

// LiveGates implements module.LiveGater (`owletly alpha status` / `alpha graduate`).
func (m *Module) LiveGates(ctx context.Context) []module.LiveGate {
	return []module.LiveGate{m.svc.noticeGate(ctx)}
}

// networkFlagQuery reads shield.network_sharing's global row (the notice gate reads it in its own transaction: a
// failed read through Flags.Enabled would answer the default and the gate could not tell).
const networkFlagQuery = `SELECT enabled FROM platform.feature_flags WHERE key = $1 AND tenant_id IS NULL`

// noticeGate: shield.network_sharing may stay on only with the notice version the pages show recorded as current. It
// does not block: graduation itself switches the flag off when it is not (StartLiveEpoch); after graduation it reports
// a flag switched on again without the notice recorded (nothing is shared then either, networkEligible).
func (s *service) noticeGate(ctx context.Context) module.LiveGate {
	g := module.LiveGate{Key: GateNetworkNotice, Module: ModuleID,
		Title: "Network sharing only with the shopper fraud-check notice recorded (D-1686)"}
	global := true // the manifest default of shield.network_sharing
	var overrides int64
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var on bool
		switch err := tx.QueryRow(ctx, networkFlagQuery, FlagNetworkSharing).Scan(&on); {
		case err == nil:
			global = on
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.feature_flags WHERE key = $1 AND enabled AND tenant_id IS NOT NULL`,
			FlagNetworkSharing).Scan(&overrides)
	})
	if err != nil {
		g.Detail = "the flag could not be read: " + err.Error()
		return g
	}
	layer, err := s.d.Settings.Get(ctx, nil, ModuleID)
	if err != nil {
		g.Detail = "shield's global settings could not be read: " + err.Error()
		return g
	}
	recorded, _ := layer["network_notice_version"].(string)
	shown := contracts.ShopperNoticeVersion
	switch {
	case recorded == shown:
		g.OK = true
		g.Detail = fmt.Sprintf("notice version %s is recorded as current and the shopper pages show it", shown)
	case recorded != "":
		g.Detail = fmt.Sprintf("the recorded notice version %s is not the one the shopper pages show (%s): no new order can be shared, "+
			"and graduation switches shield.network_sharing off. Record %s (shield setting network_notice_version, global) once that "+
			"text is approved, then switch the flag on", recorded, shown, shown)
	case !global && overrides == 0:
		g.OK = true
		g.Detail = "shield.network_sharing is off: nothing is shared until a notice version is recorded"
	default:
		where := "on by default"
		if overrides > 0 {
			where = fmt.Sprintf("on for %d workspace(s)", overrides)
		}
		g.Detail = fmt.Sprintf("shield.network_sharing is %s but no shopper notice version is recorded: nothing is shared, and "+
			"graduation switches the flag off globally and for every workspace. Record %s (shield setting network_notice_version "+
			"at the global layer, ops → module settings) once the text is approved, then switch the flag on (kb/runbooks/alpha.md §10)", where, shown)
	}
	return g
}

// --- the merchant's view and the WooCommerce snippet -------------------------------------------------------------

// NetworkNotice is GET /v1/shield/network-notice: the notice the shopper pages show, whether it is the one recorded as
// current (only then are orders shared), and the snippet that shows it on the merchant's own WooCommerce shop.
type NetworkNotice struct {
	ShownVersion     string            `json:"shown_version"`    // the version the shopper pages show
	RecordedVersion  string            `json:"recorded_version"` // the version recorded as current ("" none)
	Current          bool              `json:"current"`          // shown == recorded: orders taken now may be shared
	Sharing          bool              `json:"sharing"`          // this workspace contributes (participation and a current notice)
	ShareWooCommerce bool              `json:"share_woocommerce"`
	Heading          map[string]string `json:"heading"` // en, bn
	Text             map[string]string `json:"text"`    // en, bn (the shop's name filled in)
	PrivacyURL       string            `json:"privacy_url"`
	// WooCommerceSnippet is PHP for the merchant's WooCommerce shop (Code Snippets plugin or a child theme's
	// functions.php): the notice on the checkout page, in both languages. Required before network_share_woocommerce.
	WooCommerceSnippet string `json:"woocommerce_snippet"`
}

func (s *service) networkNotice(ctx context.Context, tenantID uuid.UUID) (NetworkNotice, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return NetworkNotice{}, err
	}
	shop := cfg.MerchantName
	if shop == "" {
		shop = s.workspaceName(ctx, tenantID)
	}
	shown := contracts.ShopperNoticeVersion
	current := cfg.NetworkNoticeVersion == shown
	return NetworkNotice{ShownVersion: shown, RecordedVersion: cfg.NetworkNoticeVersion, Current: current,
		Sharing: current && s.participation(ctx, tenantID, cfg), ShareWooCommerce: cfg.NetworkShareWooCommerce,
		Heading:    map[string]string{"en": noticeHeadingEN, "bn": noticeHeadingBN},
		Text:       map[string]string{"en": noticeText("en", shop), "bn": noticeText("bn", shop)},
		PrivacyURL: NoticePrivacyURL, WooCommerceSnippet: wooSnippet()}, nil
}

// phpString quotes s as a single-quoted PHP string.
func phpString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// wooSnippet is the notice for a WooCommerce checkout (the classic checkout's hook and the checkout block), the shop's
// name read from WordPress (the WooCommerce shop is the seller, D-587). It carries the notice version, so a merchant
// can tell an outdated copy.
func wooSnippet() string {
	split := func(t string) string {
		var q []string
		for i, p := range strings.Split(t, "{shop}") {
			if i > 0 {
				q = append(q, "$shop")
			}
			if p != "" {
				q = append(q, "esc_html( "+phpString(p)+" )")
			}
		}
		return strings.Join(q, " . ")
	}
	v := contracts.ShopperNoticeVersion
	return `<?php
/**
 * Owletly fraud-check notice, version ` + v + ` (kb/legal/drafts/shopper-page-footer.md §3).
 * Shows buyers on your WooCommerce checkout how their information is used, as Owletly's own pages do. Add it with the
 * Code Snippets plugin (or to your child theme's functions.php), check it shows above the "Place order" button, then
 * turn on "network_share_woocommerce" in Owletly (Shield → Settings). It records the version shown on each order
 * (meta ` + wooNoticeMeta + `): only orders carrying the version Owletly records as current are shared with other
 * shops. Replace it when Owletly shows a newer version.
 */
function owletly_network_notice_html() {
	$shop = '<strong>' . esc_html( get_bloginfo( 'name' ) ) . '</strong>';
	return '<div class="owletly-network-notice" data-owletly-notice-version="` + v + `">'
		. '<p><strong>' . esc_html( ` + phpString(noticeHeadingEN) + ` ) . '</strong></p>'
		. '<p>' . ` + split(noticeTextEN) + ` . ' <a href="` + NoticePrivacyURL + `">' . esc_html( ` + phpString(noticeLinkEN) + ` ) . '</a></p>'
		. '<p lang="bn"><strong>' . esc_html( ` + phpString(noticeHeadingBN) + ` ) . '</strong></p>'
		. '<p lang="bn">' . ` + split(noticeTextBN) + ` . ' <a href="` + NoticePrivacyURL + `">' . esc_html( ` + phpString(noticeLinkBN) + ` ) . '</a></p>'
		. '</div>';
}
add_action( 'woocommerce_review_order_before_submit', function () {
	echo owletly_network_notice_html(); // phpcs:ignore WordPress.Security.EscapeOutput -- escaped above
} );
add_filter( 'render_block_woocommerce/checkout', function ( $content ) {
	return $content . owletly_network_notice_html();
} );
// the version the buyer was shown, on the order: classic checkout, then the checkout block (Store API)
add_action( 'woocommerce_checkout_create_order', function ( $order ) {
	$order->update_meta_data( '` + wooNoticeMeta + `', '` + v + `' );
} );
add_action( 'woocommerce_store_api_checkout_update_order_from_request', function ( $order ) {
	$order->update_meta_data( '` + wooNoticeMeta + `', '` + v + `' );
	$order->save();
} );
`
}

// wooNoticeMeta is the WooCommerce order meta the snippet writes (commerce's WooCommerce adapter reads it into
// ExternalOrder.NoticeVersion).
const wooNoticeMeta = "_owletly_network_notice_version"

func (m *Module) getNetworkNotice(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	v, err := m.svc.networkNotice(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}
