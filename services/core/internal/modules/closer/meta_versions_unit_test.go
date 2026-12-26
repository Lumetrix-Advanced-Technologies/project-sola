package closer

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations"
	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The Conversions API is a Marketing API call: it uses closer's marketing_api_version (about 12-month lifetime), not
// the Graph version of messaging (2026-12-05; before, both rode on graph_api_version).
func TestCAPIUsesTheMarketingAPIVersion(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		path = r.URL.Path
		_, _ = io.WriteString(w, `{"events_received":1,"messages":[],"fbtrace_id":"T"}`)
	}))
	defer srv.Close()
	now := time.Now().UTC()
	hub := integrations.NewHub(integrations.Options{Mode: config.ModeLive, Clock: clock.NewFixed(now)})
	s := &service{d: &module.Deps{Integr: hub}}
	es, err := s.capiSender(Settings{GraphAPIVersion: "v26.0", MarketingAPIVersion: "v27.0", GraphAPIBaseURL: srv.URL}, "EAAG-page-token")
	must.NoErr(t, err)
	ev := ads.ServerEvent{EventName: ads.EventPurchase, EventTime: now.Add(-time.Hour).Unix(), EventID: "owletly.purchase.v",
		ActionSource: ads.SourceBusinessMessaging, MessagingChannel: ads.ChannelMessenger,
		UserData:   ads.UserData{PageID: "111", PageScopedUserID: "PSID1", Ph: ads.Hashed("8801711000001")},
		CustomData: &ads.CustomData{Currency: "BDT", Value: ads.Value(money.BDT(191000))}}
	_, err = es.SendEvents(context.Background(), "1460000000000001", []ads.ServerEvent{ev}, "")
	must.NoErr(t, err)
	if path != "/v27.0/1460000000000001/events" {
		t.Fatalf("CAPI went to %s, want the Marketing API version v27.0", path)
	}
}
