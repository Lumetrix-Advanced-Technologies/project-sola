// Owned by module pulse. Consumers must not edit; request changes from the owner.

package ads

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/metaapi"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Live adapter for the Meta Marketing API (ADR-0013: official Meta APIs only).
//
//	Campaigns  GET /{version}/act_<id>/campaigns?fields=id,name,status,effective_status,objective
//	Spend      GET /{version}/act_<id>/insights?level=ad&time_increment=1&time_range={since,until}
//	           fields=date_start,campaign_*,adset_*,ad_*,spend,impressions,clicks,actions,account_currency
//
// Both calls page with the `after` cursor. The `paging.next` URL is never followed because Meta embeds
// the access token in it; the token travels only in the Authorization header (never in a URL, a log
// line or an error). With an app secret every call also carries appsecret_proof = HMAC-SHA256(secret, token).
//
// Insights dates are calendar days in the ad account's time zone; Bangladeshi merchants run their accounts
// in Asia/Dhaka, which is what SpendRow.Date documents. Spend arrives as a decimal string in the account
// currency and is converted to minor units exactly (no floats).

// Meta adapter constants.
const (
	// MetaName is the adapter name resolved by Hub.Ads("meta", creds).
	MetaName = "meta"
	// DefaultGraphBase is the Graph API host.
	DefaultGraphBase = "https://graph.facebook.com"
	// DefaultGraphVersion is the Graph API version used when none is configured: the version every Meta
	// integration of owletly pins (channel.MetaGraphVersion). Insights, campaigns and the Conversions API are
	// Marketing API calls, whose versions live only about 12-13 months (v24.0 expired 2026-11-10; v26.0's date is
	// not announced yet), far shorter than the Graph API's: kb/architecture/integrations/meta.md §2.
	DefaultGraphVersion = metaapi.MarketingPin

	// Credential keys understood by the adapter (ikit.Config.Credentials).
	CredAccessToken  = "access_token"
	CredAppSecret    = "app_secret"        // optional: sends appsecret_proof
	CredGraphVersion = "graph_api_version" // optional, default DefaultGraphVersion
	CredGraphBase    = "graph_api_base"    // optional, default DefaultGraphBase (https, or loopback http for tests)

	// Error codes (problem+json "code").
	CodeAuthFailed = "ads_auth_failed"
	CodeRejected   = "ads_rejected"
	CodeFailed     = "ads_request_failed"

	metaPageSize = 500
	// maxPages bounds one call (500 rows x 200 pages = 100k rows) so a misbehaving cursor cannot loop forever.
	maxPages = 200
	// maxSpendDays bounds one Spend call; callers chunk longer ranges.
	maxSpendDays = 93
)

var (
	graphVersionRe = regexp.MustCompile(`^v[0-9]{1,2}\.[0-9]{1,2}$`)
	adAccountRe    = regexp.MustCompile(`^(act_)?[0-9]{5,20}$`)
)

// ValidGraphVersion reports whether v looks like a Graph API version ("v21.0").
func ValidGraphVersion(v string) bool { return graphVersionRe.MatchString(v) }

// ValidGraphBase reports whether base is an acceptable Graph API base URL: https, or http only for
// loopback hosts (tests, local mocks).
func ValidGraphBase(base string) bool {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		if host == "localhost" {
			return true
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return true
		}
	}
	return false
}

// NormalizeAccountID turns "123456789" or "act_123456789" into "act_123456789". Simulator and demo
// account ids ("act_dt_demo") are passed through by callers that do not need the live format; use
// ValidMetaAccountID to check a live id.
func NormalizeAccountID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.HasPrefix(id, "act_") {
		return id
	}
	return "act_" + id
}

// ValidMetaAccountID reports whether id is a live Meta ad account id ("act_" + digits, prefix optional).
func ValidMetaAccountID(id string) bool { return adAccountRe.MatchString(strings.TrimSpace(id)) }

type meta struct {
	base      string
	version   string
	token     string
	appSecret string
	http      *http.Client
	log       *slog.Logger
	clk       clock.Clock
}

func init() {
	Register(MetaName, newMeta)
}

func newMeta(cfg ikit.Config) (Provider, error) {
	token, err := cfg.Cred(CredAccessToken)
	if err != nil {
		return nil, err
	}
	m := &meta{token: token, http: cfg.HTTP, log: cfg.Log, clk: cfg.Clock,
		base:      strings.TrimRight(strings.TrimSpace(cfg.Credentials[CredGraphBase]), "/"),
		version:   strings.TrimSpace(cfg.Credentials[CredGraphVersion]),
		appSecret: strings.TrimSpace(cfg.Credentials[CredAppSecret])}
	if cfg.BaseURL != "" {
		m.base = strings.TrimRight(cfg.BaseURL, "/")
	}
	if m.base == "" {
		m.base = DefaultGraphBase
	}
	if m.version == "" {
		m.version = DefaultGraphVersion
	}
	if !ValidGraphBase(m.base) {
		return nil, ikit.NotConfigured(MetaName, "graph_api_base must be an https URL")
	}
	if !ValidGraphVersion(m.version) {
		return nil, ikit.NotConfigured(MetaName, "graph_api_version must look like v21.0")
	}
	if m.http == nil {
		m.http = ikit.DefaultHTTPClient()
	}
	if m.log == nil {
		m.log = slog.Default()
	}
	if m.clk == nil {
		m.clk = clock.Real{}
	}
	return m, nil
}

// Name implements Provider.
func (m *meta) Name() string { return MetaName }

func (m *meta) proof() string {
	if m.appSecret == "" {
		return ""
	}
	h := hmac.New(sha256.New, []byte(m.appSecret))
	h.Write([]byte(m.token))
	return hex.EncodeToString(h.Sum(nil))
}

func (m *meta) get(ctx context.Context, path string, q url.Values, out any) error {
	if p := m.proof(); p != "" {
		q.Set("appsecret_proof", p)
	}
	u := m.base + "/" + m.version + "/" + strings.TrimLeft(path, "/") + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.token)
	req.Header.Set("Accept", "application/json")
	resp, err := m.http.Do(req)
	if err != nil {
		return ikit.Unavailable(MetaName, redactURLError(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return ikit.Unavailable(MetaName, err)
	}
	if resp.StatusCode >= 300 {
		return mapGraphError(resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return ikit.Unavailable(MetaName, fmt.Errorf("unexpected response: %w", err))
	}
	return nil
}

// redactURLError drops the URL (it may carry appsecret_proof) from transport errors.
func redactURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s request failed: %w", ue.Op, ue.Err)
	}
	return err
}

type graphError struct {
	Error struct {
		Message      string `json:"message"`
		Type         string `json:"type"`
		Code         int    `json:"code"`
		ErrorSubcode int    `json:"error_subcode"`
		FBTraceID    string `json:"fbtrace_id"`
	} `json:"error"`
}

// mapGraphError turns a Graph error envelope into an apperr, or a retryable ikit.Unavailable for
// outages and rate limits. The access token never appears in the result.
func mapGraphError(status int, body []byte) error {
	var ge graphError
	_ = json.Unmarshal(body, &ge)
	e := ge.Error
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = http.StatusText(status)
	}
	detail := fmt.Sprintf("meta ads: %s (code %d", msg, e.Code)
	if e.ErrorSubcode != 0 {
		detail += fmt.Sprintf("/%d", e.ErrorSubcode)
	}
	if e.FBTraceID != "" {
		detail += ", trace " + e.FBTraceID
	}
	detail += ")"
	switch {
	case status >= 500, status == http.StatusTooManyRequests,
		// 1/2 temporary issue, 4/17/32/613 call-volume limits, 80000-80014 Marketing API business-use-case limits
		e.Code == 1, e.Code == 2, e.Code == 4, e.Code == 17, e.Code == 32, e.Code == 613,
		e.Code >= 80000 && e.Code <= 80014:
		return ikit.Unavailable(MetaName, errors.New(detail))
	case e.Code == 190, e.Code == 102, e.Code == 463, e.Code == 467, status == http.StatusUnauthorized:
		return apperr.Unprocessable(CodeAuthFailed, detail).WithMeta("graph_code", e.Code)
	case e.Code == 10, e.Code == 200, e.Code == 278, e.Code == 3, e.Code == 294, status == http.StatusForbidden:
		return apperr.Unprocessable(CodeAuthFailed, detail).WithMeta("graph_code", e.Code)
	case e.Code == 100, status == http.StatusBadRequest:
		return apperr.Unprocessable(CodeRejected, detail).WithMeta("graph_code", e.Code)
	}
	return apperr.Unprocessable(CodeFailed, detail).WithMeta("graph_code", e.Code)
}

type paging struct {
	Cursors struct {
		After string `json:"after"`
	} `json:"cursors"`
	Next string `json:"next"`
}

// next returns the cursor of the following page, or "" on the last page.
func (p paging) nextCursor() string {
	if p.Next == "" {
		return ""
	}
	return p.Cursors.After
}

type campaignRow struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Status          string `json:"status"`
	EffectiveStatus string `json:"effective_status"`
	Objective       string `json:"objective"`
}

// Campaigns implements Provider.
func (m *meta) Campaigns(ctx context.Context, adAccountID string) ([]Campaign, error) {
	acct, err := m.account(adAccountID)
	if err != nil {
		return nil, err
	}
	var out []Campaign
	after := ""
	for page := 0; page < maxPages; page++ {
		q := url.Values{"fields": {"id,name,status,effective_status,objective"}, "limit": {strconv.Itoa(metaPageSize)}}
		if after != "" {
			q.Set("after", after)
		}
		var resp struct {
			Data   []campaignRow `json:"data"`
			Paging paging        `json:"paging"`
		}
		if err := m.get(ctx, acct+"/campaigns", q, &resp); err != nil {
			return nil, err
		}
		for _, c := range resp.Data {
			out = append(out, Campaign{ID: c.ID, Name: c.Name, Objective: c.Objective, Status: MapStatus(firstNonEmpty(c.EffectiveStatus, c.Status))})
		}
		if after = resp.Paging.nextCursor(); after == "" {
			return out, nil
		}
	}
	return nil, ikit.Unavailable(MetaName, errors.New("campaigns paging did not terminate"))
}

type insightRow struct {
	DateStart       string `json:"date_start"`
	CampaignID      string `json:"campaign_id"`
	CampaignName    string `json:"campaign_name"`
	AdSetID         string `json:"adset_id"`
	AdSetName       string `json:"adset_name"`
	AdID            string `json:"ad_id"`
	AdName          string `json:"ad_name"`
	Spend           string `json:"spend"`
	Impressions     string `json:"impressions"`
	Clicks          string `json:"clicks"`
	AccountCurrency string `json:"account_currency"`
	Actions         []struct {
		ActionType string `json:"action_type"`
		Value      string `json:"value"`
	} `json:"actions"`
}

// Spend implements Provider: per-ad daily rows for the days in [from, to), calendar days in the location from and to
// carry (the workspace's zone, BUG-1043; Asia/Dhaka for a Bangladeshi workspace).
func (m *meta) Spend(ctx context.Context, adAccountID string, from, to time.Time) ([]SpendRow, error) {
	acct, err := m.account(adAccountID)
	if err != nil {
		return nil, err
	}
	if !to.After(from) {
		return nil, apperr.Invalid("invalid range", apperr.Field("to", "invalid", "to must be after from"))
	}
	since := clock.StartOfDayIn(from, from.Location())
	until := clock.StartOfDayIn(to.Add(-time.Nanosecond), to.Location()) // inclusive last day of the half-open range
	if days := int(until.Sub(since).Hours()/24) + 1; days > maxSpendDays {
		return nil, apperr.Invalid("range too long", apperr.Field("to", "too_long", fmt.Sprintf("at most %d days per call", maxSpendDays)))
	}
	tr, _ := json.Marshal(map[string]string{"since": since.Format("2006-01-02"), "until": until.Format("2006-01-02")})
	var out []SpendRow
	after := ""
	for page := 0; page < maxPages; page++ {
		q := url.Values{
			"level":          {"ad"},
			"time_increment": {"1"},
			"time_range":     {string(tr)},
			"fields":         {"date_start,campaign_id,campaign_name,adset_id,adset_name,ad_id,ad_name,spend,impressions,clicks,actions,account_currency"},
			"limit":          {strconv.Itoa(metaPageSize)},
		}
		if after != "" {
			q.Set("after", after)
		}
		var resp struct {
			Data   []insightRow `json:"data"`
			Paging paging       `json:"paging"`
		}
		if err := m.get(ctx, acct+"/insights", q, &resp); err != nil {
			return nil, err
		}
		for _, r := range resp.Data {
			row, err := r.toSpendRow()
			if err != nil {
				return nil, ikit.Unavailable(MetaName, err)
			}
			out = append(out, row)
		}
		if after = resp.Paging.nextCursor(); after == "" {
			return out, nil
		}
	}
	return nil, ikit.Unavailable(MetaName, errors.New("insights paging did not terminate"))
}

func (m *meta) account(id string) (string, error) {
	id = strings.TrimSpace(id)
	if !ValidMetaAccountID(id) {
		return "", apperr.Invalid("invalid ad account", apperr.Field("ad_account_id", "invalid", "use the numeric ad account id (act_123456789)"))
	}
	return NormalizeAccountID(id), nil
}

func (r insightRow) toSpendRow() (SpendRow, error) {
	cur := strings.ToUpper(strings.TrimSpace(r.AccountCurrency))
	if cur == "" {
		cur = "BDT"
	}
	spend, err := ParseMinor(r.Spend, cur)
	if err != nil {
		return SpendRow{}, fmt.Errorf("spend %q: %w", r.Spend, err)
	}
	row := SpendRow{Date: r.DateStart, CampaignID: r.CampaignID, CampaignName: r.CampaignName, AdSetID: r.AdSetID, AdSetName: r.AdSetName,
		AdID: r.AdID, AdName: r.AdName, SpendMinor: spend, Currency: cur,
		Impressions: atoi64(r.Impressions), Clicks: atoi64(r.Clicks)}
	for _, a := range r.Actions {
		// messaging conversations started (click-to-Messenger/WhatsApp/Instagram); Meta reports the same
		// conversations under several attribution windows, so take the largest figure instead of summing
		if strings.HasPrefix(a.ActionType, "onsite_conversion.messaging_conversation_started") {
			row.Messages = max(row.Messages, atoi64(a.Value))
		}
	}
	return row, nil
}

func atoi64(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// ParseMinor converts a decimal string in major units ("1234.56", "0.005") to minor units of currency,
// rounding half-to-even. Empty means zero. Never uses floats.
func ParseMinor(s, currency string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return 0, fmt.Errorf("not a decimal number")
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(money.Exponent(currency))), nil)
	r.Mul(r, new(big.Rat).SetInt(scale))
	num, den := r.Num(), r.Denom()
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	twice := new(big.Int).Abs(rem)
	twice.Lsh(twice, 1)
	if c := twice.Cmp(den); c > 0 || (c == 0 && q.Bit(0) == 1) {
		if num.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	if !q.IsInt64() {
		return 0, fmt.Errorf("amount too large")
	}
	return q.Int64(), nil
}

// MapStatus normalises a Meta (effective) status to active | paused | archived.
func MapStatus(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "ACTIVE":
		return "active"
	case "ARCHIVED", "DELETED":
		return "archived"
	}
	return "paused" // PAUSED, CAMPAIGN_PAUSED, ADSET_PAUSED, IN_PROCESS, WITH_ISSUES, PENDING_REVIEW, DISAPPROVED, ...
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}
