package ads

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Conversions API tests. Normalisation and hashing follow "Customer information parameters"; the request shape
// "Using the API" and "Conversions API for business messaging" (developers.facebook.com, read 2026-12-04).

var capiNow = time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)

func TestCAPINormalisationAndHashing(t *testing.T) {
	cases := []struct{ got, want string }{
		{NormalizeEmail("  Nadia.Rahman@Example.COM "), "nadia.rahman@example.com"},
		{NormalizeEmail("not-an-email"), ""},
		{NormalizePhone("+880 1711-000001", "880"), "8801711000001"},
		{NormalizePhone("01711000001", "880"), "8801711000001"},
		{NormalizePhone("008801711000001", "880"), "8801711000001"},
		{NormalizePhone("(650) 555-1212", "1"), "16505551212"},
		{NormalizePhone("123", "880"), ""},
		{NormalizeName("  Nadia! "), "nadia"},
		{NormalizeName("নাদিয়া"), "নাদিয়া"},
		{NormalizeCity("Cox's Bazar"), "coxsbazar"},
		{NormalizeZip(" 12-07 "), "1207"},
		{NormalizeCountry("BD"), "bd"},
		{NormalizeCountry("Bangladesh"), ""},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	// SHA-256 of the normalised value, lowercase hex
	if Hash("") != "" || Hashed("") != nil || !IsHashed(Hash("john@example.com")) || IsHashed("john@example.com") {
		t.Fatal("hash helpers")
	}
	if Hash("john_smith@gmail.com") != "62a14e44f765419d10fea99367361a727c12365e2520f32218d505ed9aa0f62f" {
		t.Fatalf("sha256 hex %s", Hash("john_smith@gmail.com"))
	}
	if f, l := SplitName("Nadia Akter Rahman"); f != "Nadia Akter" || l != "Rahman" {
		t.Fatalf("split %q %q", f, l)
	}
	if Value(money.BDT(191000)) != "1910.00" || Value(money.New(5, "USD")) != "0.05" || Value(money.New(1200, "JPY")) != "1200" {
		t.Fatalf("values %s %s %s", Value(money.BDT(191000)), Value(money.New(5, "USD")), Value(money.New(1200, "JPY")))
	}
}

func purchase() ServerEvent {
	return ServerEvent{EventName: EventPurchase, EventTime: capiNow.Add(-time.Hour).Unix(), EventID: "owletly.purchase.1",
		ActionSource: SourceBusinessMessaging, MessagingChannel: ChannelMessenger,
		UserData:   UserData{PageID: "111", PageScopedUserID: "PSID1", Ph: Hashed("8801711000001")},
		CustomData: &CustomData{Currency: "BDT", Value: Value(money.BDT(191000))}}
}

func TestCAPIValidateEvent(t *testing.T) {
	if err := ValidateEvent(purchase(), capiNow); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*ServerEvent){
		"raw phone":       func(e *ServerEvent) { e.UserData.Ph = []string{"8801711000001"} },
		"raw email":       func(e *ServerEvent) { e.UserData.Em = []string{"a@b.example"} },
		"no event id":     func(e *ServerEvent) { e.EventID = "" },
		"older than 7d":   func(e *ServerEvent) { e.EventTime = capiNow.Add(-8 * 24 * time.Hour).Unix() },
		"future":          func(e *ServerEvent) { e.EventTime = capiNow.Add(time.Hour).Unix() },
		"bad source":      func(e *ServerEvent) { e.ActionSource = "messenger_bot" },
		"no psid":         func(e *ServerEvent) { e.UserData.PageScopedUserID = "" },
		"no channel":      func(e *ServerEvent) { e.MessagingChannel = "" },
		"wa no clid":      func(e *ServerEvent) { e.MessagingChannel = ChannelWhatsApp; e.UserData.WhatsAppBusinessAccountID = "3" },
		"website no url":  func(e *ServerEvent) { e.ActionSource = SourceWebsite },
		"no customer":     func(e *ServerEvent) { e.ActionSource, e.UserData = SourceSystemGenerated, UserData{} },
		"currency length": func(e *ServerEvent) { e.CustomData.Currency = "TAKA" },
	}
	for name, mut := range bad {
		e := purchase()
		cd := *e.CustomData
		e.CustomData = &cd
		mut(&e)
		if err := ValidateEvent(e, capiNow); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	ig := ServerEvent{EventName: EventLeadSubmitted, EventTime: capiNow.Unix(), EventID: "l1", ActionSource: SourceBusinessMessaging,
		MessagingChannel: ChannelInstagram, UserData: UserData{InstagramBusinessAccountID: "1784", IGSID: "IGSID1"}}
	if err := ValidateEvent(ig, capiNow); err != nil {
		t.Fatalf("instagram lead: %v", err)
	}
}

func TestCAPISendEventsLive(t *testing.T) {
	var got struct {
		Path, Auth, Query string
		Body              map[string]any
	}
	status, resp := 200, `{"events_received":1,"messages":[],"fbtrace_id":"ABCDEF"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.Path, got.Auth, got.Query = r.URL.Path, r.Header.Get("Authorization"), r.URL.RawQuery
		_ = json.Unmarshal(b, &got.Body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, resp)
	}))
	defer srv.Close()
	f, _ := Adapters.Lookup(MetaName)
	p, err := f(ikit.Config{Name: MetaName, BaseURL: srv.URL, Clock: clock.NewFixed(capiNow),
		Credentials: map[string]string{CredAccessToken: "EAAG-page-token", CredAppSecret: "app-s3cret"}})
	if err != nil {
		t.Fatal(err)
	}
	es, ok := p.(EventSender)
	if !ok {
		t.Fatal("the live Meta adapter must send Conversions API events")
	}
	res, err := es.SendEvents(context.Background(), "1460000000000001", []ServerEvent{purchase()}, "TEST12345")
	if err != nil {
		t.Fatal(err)
	}
	if res.EventsReceived != 1 || res.FBTraceID != "ABCDEF" {
		t.Fatalf("result %+v", res)
	}
	if got.Path != "/v26.0/1460000000000001/events" || got.Auth != "Bearer EAAG-page-token" || !strings.Contains(got.Query, "appsecret_proof=") ||
		strings.Contains(got.Query, "EAAG") {
		t.Fatalf("request %+v", got)
	}
	if got.Body["test_event_code"] != "TEST12345" || got.Body["partner_agent"] != "owletly" {
		t.Fatalf("body %+v", got.Body)
	}
	ev := got.Body["data"].([]any)[0].(map[string]any)
	if ev["action_source"] != "business_messaging" || ev["messaging_channel"] != "messenger" || ev["event_id"] != "owletly.purchase.1" ||
		ev["custom_data"].(map[string]any)["value"].(float64) != 1910 {
		t.Fatalf("event %+v", ev)
	}
	ud := ev["user_data"].(map[string]any)
	if ud["page_id"] != "111" || ud["page_scoped_user_id"] != "PSID1" || ud["ph"].([]any)[0] != Hash("8801711000001") {
		t.Fatalf("user_data %+v", ud)
	}
	// raw PII never leaves: refused before any request
	raw := purchase()
	raw.UserData.Ph = []string{"+8801711000001"}
	got.Path = ""
	if _, err := es.SendEvents(context.Background(), "1460000000000001", []ServerEvent{raw}, ""); err == nil || got.Path != "" {
		t.Fatalf("raw phone sent: %v", err)
	}
	if _, err := es.SendEvents(context.Background(), "pixel", []ServerEvent{purchase()}, ""); err == nil {
		t.Fatal("bad dataset id accepted")
	}
	// Meta errors: invalid parameter is permanent, throttling and outages are retryable, the token never shows
	status, resp = 400, `{"error":{"message":"Invalid parameter","type":"OAuthException","code":100,"error_subcode":2804003,"fbtrace_id":"X"}}`
	if _, err := es.SendEvents(context.Background(), "1460000000000001", []ServerEvent{purchase()}, ""); !apperr.HasCode(err, CodeRejected) ||
		strings.Contains(err.Error(), "EAAG") {
		t.Fatalf("invalid parameter: %v", err)
	}
	status, resp = 400, `{"error":{"message":"User request limit reached","code":17,"fbtrace_id":"Y"}}`
	if _, err := es.SendEvents(context.Background(), "1460000000000001", []ServerEvent{purchase()}, ""); !errors.Is(err, ikit.ErrUnavailable) {
		t.Fatalf("throttled: %v", err)
	}
}

func TestCAPISimulatorDeduplicates(t *testing.T) {
	s := NewSimulator(ikit.Config{Clock: clock.NewFixed(capiNow)})
	e := purchase()
	for i := 0; i < 2; i++ {
		if res, err := s.SendEvents(context.Background(), "1460000000000001", []ServerEvent{e}, "TEST"); err != nil || res.EventsReceived != 1 {
			t.Fatalf("send %d: %+v %v", i, res, err)
		}
	}
	evs := s.Events()
	if len(evs) != 2 || evs[0].Duplicate || !evs[1].Duplicate || evs[1].TestEventCode != "TEST" {
		t.Fatalf("events %+v", evs)
	}
	e.UserData.Em = []string{"raw@example.com"}
	if _, err := s.SendEvents(context.Background(), "1460000000000001", []ServerEvent{e}, ""); err == nil {
		t.Fatal("simulator accepted raw PII")
	}
	s.FailWith("events", ikit.Unavailable("meta", errors.New("down")))
	if _, err := s.SendEvents(context.Background(), "1460000000000001", []ServerEvent{purchase()}, ""); !errors.Is(err, ikit.ErrUnavailable) {
		t.Fatalf("injected failure: %v", err)
	}
}
