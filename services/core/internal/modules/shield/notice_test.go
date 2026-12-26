package shield

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// repoRoot is the repository root from this package (services/core/internal/modules/shield).
var repoRoot = filepath.Join("..", "..", "..", "..", "..")

func readRepo(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
	if os.IsNotExist(err) {
		t.Skipf("%s not in this checkout", rel)
	}
	must.NoErr(t, err)
	return string(b)
}

// D-1686: the notice is the EN and BN text of the legal footer draft §3, and the shopper pages, shield's own advance
// page and the WooCommerce snippet show the same words in the same version (contracts.ShopperNoticeVersion).
func TestShopperNoticeMatchesThePagesAndTheDraft(t *testing.T) {
	page := readRepo(t, "apps/checkout/src/lib/networkNotice.ts")
	if !strings.Contains(page, "export const NETWORK_NOTICE_VERSION = '"+contracts.ShopperNoticeVersion+"'") {
		t.Errorf("apps/checkout's NETWORK_NOTICE_VERSION is not contracts.ShopperNoticeVersion %q", contracts.ShopperNoticeVersion)
	}
	for _, s := range []string{noticeHeadingEN, noticeHeadingBN, noticeTextEN, noticeTextBN, noticeLinkEN, noticeLinkBN, NoticePrivacyURL} {
		if !strings.Contains(page, "'"+s+"'") {
			t.Errorf("the shopper pages do not carry %q as shield does", s)
		}
	}
	if !contracts.KnownShopperNotice(contracts.ShopperNoticeVersion) || contracts.KnownShopperNotice("") || contracts.KnownShopperNotice("2020-01-01") {
		t.Error("KnownShopperNotice must accept the shipped version and nothing else")
	}

	// the draft's §3, as one line of prose per language (quote marks, emphasis and Markdown links dropped)
	draft := readRepo(t, "kb/legal/drafts/shopper-page-footer.md")
	start := strings.Index(draft, "## 3. Short privacy notice")
	end := strings.Index(draft, "## 4.")
	if start < 0 || end < start {
		t.Fatal("the draft has no §3")
	}
	sec := draft[start:end]
	link := regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	flat := func(block string) string {
		var lines []string
		for _, l := range strings.Split(block, "\n") {
			if l = strings.TrimSpace(l); strings.HasPrefix(l, ">") {
				lines = append(lines, strings.TrimSpace(strings.TrimPrefix(l, ">")))
			}
		}
		s := strings.Join(lines, " ")
		s = link.ReplaceAllString(s, "$1")
		s = strings.ReplaceAll(s, "**", "")
		return strings.ReplaceAll(s, "{shop_name}", "{shop}")
	}
	bn := strings.Index(sec, "**Bangla**")
	if bn < 0 {
		t.Fatal("§3 has no Bangla block")
	}
	for lang, c := range map[string]struct{ draft, text string }{"en": {flat(sec[:bn]), noticeTextEN}, "bn": {flat(sec[bn:]), noticeTextBN}} {
		if !strings.Contains(c.draft, c.text) {
			t.Errorf("%s: shield's notice is not the draft's §3 text\nshield: %s\ndraft:  %s", lang, c.text, c.draft)
		}
	}

	// the snippet: the version, both texts with the shop's name from WordPress, nothing left unescaped
	snip := wooSnippet()
	if !strings.Contains(snip, `data-owletly-notice-version="`+contracts.ShopperNoticeVersion+`"`) || strings.Contains(snip, "{shop}") ||
		!strings.Contains(snip, `ask ' ) . $shop . esc_html( ', or write to privacy@owletly.com.' )`) || strings.Contains(snip, "esc_html( '' )") {
		t.Errorf("snippet:\n%s", snip)
	}
	if phpString(`it's a \ test`) != `'it\'s a \\ test'` {
		t.Errorf("phpString: %s", phpString(`it's a \ test`))
	}
}

func TestNoticeEligibility(t *testing.T) {
	cfg := Settings{NetworkNoticeVersion: contracts.ShopperNoticeVersion}
	v := contracts.ShopperNoticeVersion
	cases := []struct {
		origin, notice string
		woo, want      bool
	}{
		{OriginOwletly, v, false, true},
		{OriginOwletly, "", false, false},
		{OriginOwletly, "2026-01-01", false, false},
		{originWooCommerce, v, true, true},
		{originWooCommerce, v, false, false},
		{"shopify", v, true, false},
		{originUnknown, v, true, false},
	}
	for _, c := range cases {
		cfg.NetworkShareWooCommerce = c.woo
		if got := networkEligible(c.origin, c.notice, cfg); got != c.want {
			t.Errorf("networkEligible(%q, %q, woo=%v) = %v, want %v", c.origin, c.notice, c.woo, got, c.want)
		}
	}
	// nothing recorded: nothing is eligible, the page's version included
	if networkEligible(OriginOwletly, "", Settings{}) || networkEligible(OriginOwletly, v, Settings{}) {
		t.Error("an order was eligible with no notice version recorded")
	}
}
