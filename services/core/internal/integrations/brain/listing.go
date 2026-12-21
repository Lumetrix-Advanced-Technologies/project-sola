package brain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The AI listing writer (ADR-0025 §5; owletly-brain POST /v1/listing/write): one owletly product → channel-specific
// listing copy (title, bullets, description, category hint, attributes) within each channel's documented limits, in
// English and Bangla. Facts only: the copy may state only what the product data says (never a price, a spec or a
// claim it was not given). Platform data serves only that merchant at inference time and is never used to train
// models (D-746). When owletly-brain is unreachable the client falls back to LocalListings (deterministic, offline).
//
// Added for module connect's listing writer (connect/listing_ai.go); the rest of this package is owned by closer.

// ListingProduct is the facts the writer may use.
type ListingProduct struct {
	Name        string            `json:"name"`
	NameBN      string            `json:"name_bn,omitempty"`
	Description string            `json:"description,omitempty"`
	SKU         string            `json:"sku,omitempty"`
	Brand       string            `json:"brand,omitempty"`
	Category    string            `json:"category,omitempty"`
	Attributes  map[string]string `json:"attributes,omitempty"`
	Variants    []ListingVariant  `json:"variants,omitempty"`
}

// ListingVariant is one sellable variant's options (no prices: the channel's price field is set by connect).
type ListingVariant struct {
	Label      string            `json:"label,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// ListingRequest is POST /v1/listing/write.
type ListingRequest struct {
	Product   ListingProduct `json:"product"`
	Channels  []string       `json:"channels"`  // shopify | woocommerce | daraz | amazon | meta_catalog | google_merchant | whop
	Languages []string       `json:"languages"` // en | bn
	Mode      string         `json:"mode,omitempty"`
	Tone      string         `json:"tone,omitempty"` // neutral (default) | friendly | premium
	// WorkspaceID keys owletly-brain's per-workspace daily LLM budget (opaque tenant id). owletly-brain never sends
	// listing prompts (platform data) to a backend whose terms let it train on them.
	WorkspaceID string `json:"workspace_id,omitempty"`
}

// ListingDraft is one channel × language draft.
type ListingDraft struct {
	Channel      string            `json:"channel"`
	Language     string            `json:"language"`
	Title        string            `json:"title"`
	Bullets      []string          `json:"bullets"`
	Description  string            `json:"description"`
	CategoryHint string            `json:"category_hint,omitempty"`
	Attributes   map[string]string `json:"attributes,omitempty"`
	Warnings     []string          `json:"warnings,omitempty"`
}

// ListingResult is the /v1/listing/write response.
type ListingResult struct {
	Drafts         []ListingDraft `json:"drafts"`
	Provider       string         `json:"provider"` // anthropic | template | core-template
	Model          string         `json:"model,omitempty"`
	FallbackReason string         `json:"fallback_reason,omitempty"`
}

// ListingWriter is implemented by brain clients that support the listing writer (a separate interface so existing
// Client fakes keep compiling).
type ListingWriter interface {
	WriteListings(ctx context.Context, req ListingRequest) (ListingResult, error)
}

// ProviderCoreTemplate is LocalListings (owletly-core's own deterministic writer).
const ProviderCoreTemplate = "core-template"

// Limits are a channel's listing copy limits (characters, counted as Unicode code points).
type Limits struct {
	Title       int    `json:"title"`
	Bullets     int    `json:"bullets"`
	Bullet      int    `json:"bullet"`
	Description int    `json:"description"`
	HTML        bool   `json:"html"`   // the description is HTML on this channel
	Source      string `json:"source"` // where the limit comes from
}

// channelLimits are the documented limits (kb/architecture/open-platform.md §5 cites each source).
var channelLimits = map[string]Limits{
	"shopify":         {Title: 255, Bullets: 5, Bullet: 200, Description: 5000, HTML: true, Source: "Shopify product title limit 255; bullets rendered in descriptionHtml"},
	"woocommerce":     {Title: 200, Bullets: 6, Bullet: 200, Description: 5000, HTML: true, Source: "WooCommerce REST name/description (no hard limit; Owletly default)"},
	"daraz":           {Title: 150, Bullets: 6, Bullet: 150, Description: 3000, HTML: true, Source: "Daraz seller guidance (name ≤ 150); highlights → short_description"},
	"amazon":          {Title: 200, Bullets: 5, Bullet: 200, Description: 2000, Source: "Amazon product title requirements (≤ 200, 2025-01-21); 5 key features"},
	"meta_catalog":    {Title: 200, Bullets: 5, Bullet: 150, Description: 5000, Source: "Meta catalog title ≤ 200, description ≤ 9999 plain text"},
	"google_merchant": {Title: 150, Bullets: 6, Bullet: 150, Description: 5000, Source: "Google product data specification: title ≤ 150, description ≤ 5000, highlight ≤ 150"},
	"whop":            {Title: 100, Bullets: 5, Bullet: 150, Description: 3000, Source: "Whop product (no documented limit; Owletly default)"},
}

// ChannelLimits returns a channel's limits (ok = false for channels without listing copy, e.g. aliexpress sourcing).
func ChannelLimits(channel string) (Limits, bool) { l, ok := channelLimits[channel]; return l, ok }

// ListingChannels lists the channels the writer supports (sorted).
func ListingChannels() []string {
	out := make([]string, 0, len(channelLimits))
	for k := range channelLimits {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// WriteListings implements ListingWriter: owletly-brain when reachable, LocalListings otherwise.
func (c *HTTPClient) WriteListings(ctx context.Context, req ListingRequest) (ListingResult, error) {
	if c.baseURL == "" {
		res := LocalListings(req)
		res.FallbackReason = "brain_not_configured"
		return res, nil
	}
	b, err := json.Marshal(req)
	if err != nil {
		return ListingResult{}, err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/listing/write", bytes.NewReader(b))
	if err != nil {
		return ListingResult{}, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	c.authorize(hreq)
	// generating several channels × languages with an LLM takes longer than the chat calls' default timeout
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(hreq)
	if err == nil {
		defer resp.Body.Close()
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		switch {
		case rerr != nil:
			err = rerr
		case resp.StatusCode >= 300:
			err = &httpStatusError{path: "/v1/listing/write", status: resp.StatusCode, body: truncate(string(body), 200)}
		default:
			var out ListingResult
			if err = json.Unmarshal(body, &out); err == nil {
				return sanitizeResult(req, out), nil
			}
		}
	}
	c.fallback("listing", err)
	res := LocalListings(req)
	res.FallbackReason = "brain_unavailable"
	return res, nil
}

// sanitizeResult re-applies the limits to what owletly-brain returned (defence in depth) and drops drafts for
// channels or languages that were not asked for.
func sanitizeResult(req ListingRequest, in ListingResult) ListingResult {
	out := in
	out.Drafts = nil
	for _, d := range in.Drafts {
		l, ok := channelLimits[d.Channel]
		if !ok || !contains(req.Channels, d.Channel) || !contains(req.Languages, d.Language) {
			continue
		}
		d.Title = Clip(oneLine(d.Title), l.Title)
		var bs []string
		for _, b := range d.Bullets {
			if b = Clip(oneLine(b), l.Bullet); b != "" && len(bs) < l.Bullets {
				bs = append(bs, b)
			}
		}
		d.Bullets = bs
		d.Description = Clip(strings.TrimSpace(d.Description), l.Description)
		if d.Title == "" {
			continue
		}
		out.Drafts = append(out.Drafts, d)
	}
	return out
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

var (
	spaceRe    = regexp.MustCompile(`\s+`)
	tagRe      = regexp.MustCompile(`<[^>]*>`)
	amazonBad  = strings.NewReplacer("!", "", "$", "", "?", "", "_", " ", "{", "", "}", "", "^", "", "¬", "", "¦", "")
	internalKs = map[string]bool{"supplier_offer": true, "source": true, "brand": true}
)

func oneLine(s string) string { return strings.TrimSpace(spaceRe.ReplaceAllString(s, " ")) }

// StripHTML removes tags and decodes entities.
func StripHTML(s string) string { return oneLine(html.UnescapeString(tagRe.ReplaceAllString(s, " "))) }

// Clip shortens s to at most n code points, at a word boundary when one is near, without a trailing separator.
func Clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)[:n]
	cut := len(r)
	for i := len(r) - 1; i > n*2/3; i-- {
		if unicode.IsSpace(r[i]) {
			cut = i
			break
		}
	}
	return strings.TrimRight(strings.TrimSpace(string(r[:cut])), " ,;:-–—/|")
}

// bangla labels for common attribute keys (values are kept as written: facts are not translated offline).
var bnLabels = map[string]string{"color": "রং", "colour": "রং", "size": "সাইজ", "material": "উপাদান", "fabric": "কাপড়",
	"brand": "ব্র্যান্ড", "weight": "ওজন", "origin": "উৎপত্তি", "warranty": "ওয়ারেন্টি", "model": "মডেল", "style": "স্টাইল",
	"pattern": "প্যাটার্ন", "capacity": "ধারণক্ষমতা", "dimensions": "মাপ"}

func label(key, lang string) string {
	k := strings.ToLower(strings.TrimSpace(key))
	if lang == "bn" {
		if v, ok := bnLabels[k]; ok {
			return v
		}
	}
	return upperFirst(strings.ReplaceAll(k, "_", " "))
}

func upperFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

// LocalListings is the deterministic writer: the product's own facts arranged per channel, within the limits. Bangla
// drafts use Bangla labels and the product's Bangla name when it has one; the facts themselves are not translated
// (warning bn_translation_unavailable).
func LocalListings(req ListingRequest) ListingResult {
	res := ListingResult{Provider: ProviderCoreTemplate}
	p := req.Product
	keys := make([]string, 0, len(p.Attributes))
	for k, v := range p.Attributes {
		if strings.TrimSpace(v) != "" && !internalKs[strings.ToLower(k)] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	options := map[string][]string{}
	var optKeys []string
	for _, v := range p.Variants {
		for k, val := range v.Attributes {
			if _, seen := options[k]; !seen {
				optKeys = append(optKeys, k)
			}
			if !contains(options[k], val) && strings.TrimSpace(val) != "" {
				options[k] = append(options[k], val)
			}
		}
	}
	sort.Strings(optKeys)
	for _, ch := range req.Channels {
		l, ok := channelLimits[ch]
		if !ok {
			continue
		}
		for _, lang := range req.Languages {
			if lang != "en" && lang != "bn" {
				continue
			}
			d := ListingDraft{Channel: ch, Language: lang, CategoryHint: Clip(p.Category, 200), Attributes: map[string]string{}}
			name := oneLine(p.Name)
			if lang == "bn" && strings.TrimSpace(p.NameBN) != "" {
				name = oneLine(p.NameBN)
			}
			title := name
			if b := oneLine(p.Brand); b != "" && !strings.Contains(strings.ToLower(title), strings.ToLower(b)) {
				title = b + " " + title
			}
			var extra []string
			for _, k := range keys {
				lk := strings.ToLower(k)
				if lk == "color" || lk == "colour" || lk == "material" || lk == "fabric" || lk == "size" {
					extra = append(extra, oneLine(p.Attributes[k]))
				}
			}
			if len(extra) > 0 {
				title += " - " + strings.Join(extra, ", ")
			}
			if ch == "amazon" {
				title = oneLine(amazonBad.Replace(title))
			}
			if ch == "google_merchant" || ch == "meta_catalog" {
				title = noShouting(title)
			}
			d.Title = Clip(title, l.Title)
			for _, k := range keys {
				d.Attributes[k] = p.Attributes[k]
				if len(d.Bullets) < l.Bullets {
					d.Bullets = append(d.Bullets, Clip(label(k, lang)+": "+oneLine(p.Attributes[k]), l.Bullet))
				}
			}
			for _, k := range optKeys {
				if len(d.Bullets) >= l.Bullets {
					break
				}
				prefix := "Available " + strings.ToLower(label(k, "en")) + "s: "
				if lang == "bn" {
					prefix = label(k, "bn") + " (পাওয়া যাচ্ছে): "
				}
				d.Bullets = append(d.Bullets, Clip(prefix+strings.Join(options[k], ", "), l.Bullet))
			}
			desc := StripHTML(p.Description)
			if desc == "" {
				desc = name
				d.Warnings = append(d.Warnings, "no_description: the product has no description; add one for a richer listing")
			}
			d.Description = Clip(desc, l.Description)
			if lang == "bn" && desc != "" && !hasBengali(desc) {
				d.Warnings = append(d.Warnings, "bn_translation_unavailable: facts are kept in their original language (no LLM configured)")
			}
			if utf8.RuneCountInString(title) > l.Title {
				d.Warnings = append(d.Warnings, fmt.Sprintf("title_shortened: %d characters at most on %s", l.Title, ch))
			}
			res.Drafts = append(res.Drafts, d)
		}
	}
	return res
}

func hasBengali(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Bengali, r) {
			return true
		}
	}
	return false
}

// noShouting lower-cases words written in capitals (Google and Meta refuse all-caps titles), keeping short acronyms.
func noShouting(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		letters, upper := 0, 0
		for _, r := range w {
			if unicode.IsLetter(r) {
				letters++
				if unicode.IsUpper(r) {
					upper++
				}
			}
		}
		if letters > 4 && upper == letters {
			words[i] = upperFirst(strings.ToLower(w))
		}
	}
	return strings.Join(words, " ")
}

// ListingLLM reports whether owletly-brain writes listings with an LLM (GET /readyz "llm" other than "none"), so a
// caller can keep a fast synchronous path for the deterministic writer and run LLM work as a job. The answer is
// cached for a minute; an unreachable brain answers false (owletly-core then writes with LocalListings).
func (c *HTTPClient) ListingLLM(ctx context.Context) bool {
	if c.baseURL == "" {
		return false
	}
	c.llmMu.Lock()
	defer c.llmMu.Unlock()
	if !c.llmAt.IsZero() && time.Since(c.llmAt) < time.Minute {
		return c.llmOn
	}
	on := false
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/readyz", nil)
	if err == nil {
		if resp, err := c.http.Do(req); err == nil {
			var body struct {
				LLM string `json:"llm"`
			}
			if resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body) == nil {
				on = body.LLM != "" && body.LLM != "none"
			}
			_ = resp.Body.Close()
		}
	}
	c.llmAt, c.llmOn = time.Now(), on
	return on
}
