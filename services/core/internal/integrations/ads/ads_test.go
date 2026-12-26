package ads

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func buildMeta(t *testing.T, base string, creds map[string]string) Provider {
	t.Helper()
	f, ok := Adapters.Lookup(MetaName)
	if !ok {
		t.Fatal("meta adapter not registered")
	}
	if creds == nil {
		creds = map[string]string{}
	}
	if _, ok := creds[CredAccessToken]; !ok {
		creds[CredAccessToken] = "EAAB-secret-token-1234"
	}
	p, err := f(ikit.Config{Name: MetaName, Credentials: creds, BaseURL: base, Clock: clock.NewFixed(time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC))})
	must.NoErr(t, err, "build")
	return p
}

func TestMetaRegisteredAndNeedsToken(t *testing.T) {
	f, ok := Adapters.Lookup(MetaName)
	if !ok {
		t.Fatal("meta not registered")
	}
	if _, err := f(ikit.Config{Name: MetaName}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("missing token: %v", err)
	}
	for _, creds := range []map[string]string{
		{CredAccessToken: "x", CredGraphVersion: "21"},
		{CredAccessToken: "x", CredGraphBase: "http://example.com"},
	} {
		if _, err := f(ikit.Config{Name: MetaName, Credentials: creds}); err == nil {
			t.Fatalf("accepted %v", creds)
		}
	}
	names := Adapters.Names()
	if len(names) != 2 || names[0] != MetaName || names[1] != ikit.SimulatorName {
		t.Fatalf("names %v", names)
	}
}

func TestMetaCampaignsPagingAndHeaders(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer EAAB-secret-token-1234" {
			t.Errorf("auth header %q", r.Header.Get("Authorization"))
		}
		if strings.Contains(r.URL.RawQuery, "EAAB") || r.URL.Query().Get("access_token") != "" {
			t.Errorf("token leaked into the URL: %s", r.URL.RawQuery)
		}
		if r.URL.Path != "/v26.0/act_1234567890/campaigns" {
			t.Errorf("path %s", r.URL.Path)
		}
		if r.URL.Query().Get("after") == "" {
			_, _ = w.Write([]byte(`{"data":[{"id":"1","name":"A","status":"ACTIVE","effective_status":"ACTIVE","objective":"OUTCOME_SALES"}],
				"paging":{"cursors":{"after":"CUR1"},"next":"https://graph.facebook.com/leaks?access_token=SECRET"}}`))
			return
		}
		if r.URL.Query().Get("after") != "CUR1" {
			t.Errorf("after %q", r.URL.Query().Get("after"))
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"2","name":"B","status":"ACTIVE","effective_status":"CAMPAIGN_PAUSED"},{"id":"3","name":"C","status":"ARCHIVED"}],"paging":{"cursors":{"after":"CUR2"}}}`))
	}))
	defer srv.Close()
	p := buildMeta(t, srv.URL, nil)
	cs, err := p.Campaigns(context.Background(), "1234567890") // bare id → act_ prefix
	if err != nil || len(cs) != 3 || calls != 2 {
		t.Fatalf("campaigns %+v calls=%d err=%v", cs, calls, err)
	}
	want := []string{"active", "paused", "archived"}
	for i, c := range cs {
		if c.Status != want[i] {
			t.Errorf("campaign %s status %s want %s", c.ID, c.Status, want[i])
		}
	}
	if _, err := p.Campaigns(context.Background(), "not an id"); err == nil {
		t.Fatal("invalid account accepted")
	}
}

func TestMetaSpendInsights(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v26.0/act_555000111/insights" {
			t.Errorf("path %s", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("level") != "ad" || q.Get("time_increment") != "1" {
			t.Errorf("query %v", q)
		}
		var tr map[string]string
		_ = json.Unmarshal([]byte(q.Get("time_range")), &tr)
		if tr["since"] != "2026-11-01" || tr["until"] != "2026-11-03" { // [Nov 1, Nov 4) → until is inclusive
			t.Errorf("time_range %v", tr)
		}
		if q.Get("appsecret_proof") == "" {
			t.Error("appsecret_proof missing with an app secret")
		}
		if !strings.Contains(q.Get("fields"), "spend") || !strings.Contains(q.Get("fields"), "actions") {
			t.Errorf("fields %q", q.Get("fields"))
		}
		_, _ = w.Write([]byte(`{"data":[
		 {"date_start":"2026-11-01","campaign_id":"c1","campaign_name":"Winter","adset_id":"s1","ad_id":"a1","ad_name":"Hoodie",
		  "spend":"1234.56","impressions":"10000","clicks":"250","account_currency":"BDT",
		  "actions":[{"action_type":"link_click","value":"240"},{"action_type":"onsite_conversion.messaging_conversation_started_7d","value":"12"},
		             {"action_type":"onsite_conversion.messaging_conversation_started_1d","value":"9"}]},
		 {"date_start":"2026-11-02","campaign_id":"c1","campaign_name":"Winter","adset_id":"s1","ad_id":"a1","ad_name":"Hoodie",
		  "spend":"10.005","impressions":"1","clicks":"0","account_currency":"USD"}
		],"paging":{"cursors":{"after":"x"}}}`))
	}))
	defer srv.Close()
	p := buildMeta(t, srv.URL, map[string]string{CredAppSecret: "appsecret"})
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, clock.Dhaka)
	rows, err := p.Spend(context.Background(), "act_555000111", from, from.AddDate(0, 0, 3))
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows %+v err %v", rows, err)
	}
	r := rows[0]
	if r.Date != "2026-11-01" || r.SpendMinor != 123456 || r.Currency != "BDT" || r.Impressions != 10000 || r.Clicks != 250 ||
		r.Messages != 12 || r.CampaignID != "c1" || r.AdSetID != "s1" || r.AdID != "a1" || r.AdName != "Hoodie" {
		t.Fatalf("row %+v", r)
	}
	if rows[1].SpendMinor != 1000 || rows[1].Currency != "USD" { // 10.005 → half-even → 10.00
		t.Fatalf("usd row %+v", rows[1])
	}
}

func TestMetaSpendRangeChecks(t *testing.T) {
	p := buildMeta(t, "http://127.0.0.1:1", nil)
	now := time.Now()
	if _, err := p.Spend(context.Background(), "act_555000111", now, now); err == nil {
		t.Fatal("empty range accepted")
	}
	if _, err := p.Spend(context.Background(), "act_555000111", now.AddDate(0, 0, -200), now); err == nil {
		t.Fatal("range over the per-call limit accepted")
	}
}

func TestMetaErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		check  func(error) bool
	}{
		{"expired token", 400, `{"error":{"message":"Error validating access token","type":"OAuthException","code":190,"fbtrace_id":"T1"}}`,
			func(e error) bool { return apperr.HasCode(e, CodeAuthFailed) }},
		{"rate limited", 400, `{"error":{"message":"User request limit reached","code":17}}`,
			func(e error) bool { return errors.Is(e, ikit.ErrUnavailable) }},
		{"business use case limit", 400, `{"error":{"message":"too many calls","code":80004}}`,
			func(e error) bool { return errors.Is(e, ikit.ErrUnavailable) }},
		{"server error", 502, `bad gateway`, func(e error) bool { return errors.Is(e, ikit.ErrUnavailable) }},
		{"bad param", 400, `{"error":{"message":"Invalid parameter","code":100,"error_subcode":1487851}}`,
			func(e error) bool { return apperr.HasCode(e, CodeRejected) }},
		{"permissions", 403, `{"error":{"message":"(#200) Requires ads_read permission","code":200}}`,
			func(e error) bool { return apperr.HasCode(e, CodeAuthFailed) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			p := buildMeta(t, srv.URL, nil)
			_, err := p.Campaigns(context.Background(), "act_123456")
			if err == nil || !tc.check(err) {
				t.Fatalf("err = %v", err)
			}
			if strings.Contains(err.Error(), "EAAB-secret") {
				t.Fatalf("token leaked into error: %v", err)
			}
		})
	}
}

func TestMetaTransportErrorIsRetryableAndRedacted(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // connection refused
	p := buildMeta(t, url, map[string]string{CredAppSecret: "s"})
	_, err := p.Campaigns(context.Background(), "act_123456")
	if !errors.Is(err, ikit.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "appsecret_proof") || strings.Contains(err.Error(), "EAAB") {
		t.Fatalf("secret leaked: %v", err)
	}
}

func TestParseMinor(t *testing.T) {
	cases := []struct {
		in, cur string
		want    int64
		wantErr bool
	}{
		{"1234.56", "BDT", 123456, false},
		{"0", "BDT", 0, false},
		{"", "BDT", 0, false},
		{"12", "USD", 1200, false},
		{"0.005", "USD", 0, false}, // half-even → 0
		{"0.015", "USD", 2, false}, // half-even → 2
		{"0.025", "USD", 2, false},
		{"1000", "JPY", 1000, false},
		{"-5.5", "BDT", -550, false},
		{"abc", "BDT", 0, true},
		{"1e3", "BDT", 100000, false},
	}
	for _, c := range cases {
		got, err := ParseMinor(c.in, c.cur)
		if (err != nil) != c.wantErr || (!c.wantErr && got != c.want) {
			t.Errorf("ParseMinor(%q,%s) = %d, %v; want %d err=%v", c.in, c.cur, got, err, c.want, c.wantErr)
		}
	}
}

func TestAccountIDHelpers(t *testing.T) {
	for in, want := range map[string]string{"123456": "act_123456", "act_123456": "act_123456", " 99999 ": "act_99999", "": ""} {
		if got := NormalizeAccountID(in); got != want {
			t.Errorf("NormalizeAccountID(%q) = %q, want %q", in, got, want)
		}
	}
	for id, ok := range map[string]bool{"act_1234567890": true, "1234567890": true, "act_12": false, "act_dt_demo": false, "abc": false, "": false} {
		if ValidMetaAccountID(id) != ok {
			t.Errorf("ValidMetaAccountID(%q) = %v", id, !ok)
		}
	}
}

func TestSimulatorDemoAccountMatchesSeeds(t *testing.T) {
	sim := NewSimulator(ikit.Config{Clock: clock.NewFixed(time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC))})
	cs, err := sim.Campaigns(context.Background(), DemoAccountID)
	if err != nil || len(cs) != 2 || cs[0].ID != "dt-winter-collection" || cs[1].ID != "dt-hijab-ctwa" {
		t.Fatalf("campaigns %+v %v", cs, err)
	}
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, clock.Dhaka)
	rows, err := sim.Spend(context.Background(), DemoAccountID, from, from.AddDate(0, 0, 10))
	if err != nil || len(rows) != 60 { // 6 ads x 10 days
		t.Fatalf("rows %d %v", len(rows), err)
	}
	again, _ := sim.Spend(context.Background(), DemoAccountID, from, from.AddDate(0, 0, 10))
	for i := range rows {
		if rows[i] != again[i] {
			t.Fatalf("simulator is not deterministic: %+v vs %+v", rows[i], again[i])
		}
	}
	ads := map[string]string{}
	var total int64
	for _, r := range rows {
		ads[r.AdID] = r.CampaignID
		total += r.SpendMinor
		if r.SpendMinor < 1500 || r.SpendMinor > 8000 || r.Currency != "BDT" {
			t.Errorf("implausible spend %+v", r)
		}
	}
	if len(ads) != 6 || ads["dt-ad-01"] != "dt-winter-collection" || ads["dt-ad-05"] != "dt-hijab-ctwa" {
		t.Fatalf("ads %v", ads)
	}
	if perDay := total / 10; perDay < 15000 || perDay > 30000 { // ৳150–300 a day in total
		t.Fatalf("daily spend %d paisa is not small-merchant scale", perDay)
	}
	// a single-day query returns the same numbers as inside the longer query
	day, _ := sim.Spend(context.Background(), DemoAccountID, from.AddDate(0, 0, 3), from.AddDate(0, 0, 4))
	if len(day) != 6 || day[0] != rows[18] {
		t.Fatalf("day query %+v", day)
	}
}

func TestSimulatorGenericAccountUnchanged(t *testing.T) {
	sim := NewSimulator(ikit.Config{})
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, clock.Dhaka)
	rows, err := sim.Spend(context.Background(), "act_other", from, from.AddDate(0, 0, 2))
	if err != nil || len(rows) != 4 { // 2 active campaigns x 2 days
		t.Fatalf("rows %d %v", len(rows), err)
	}
	for _, r := range rows {
		if r.SpendMinor < 50000 || r.SpendMinor >= 500000 {
			t.Errorf("generic spend %+v", r)
		}
	}
}
