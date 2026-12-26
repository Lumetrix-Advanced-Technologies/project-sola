package notify

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// cutRoute answers every SMS send 200 with an answer cut off part way: the route took the message.
type cutRoute struct {
	mu    sync.Mutex
	calls int
}

func (c *cutRoute) Do(r *http.Request) (*http.Response, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	body := io.MultiReader(strings.NewReader(`{"status":"SUCCESS","smsinfo":[{"sms_status":"SUCCESS"`), iotest.ErrReader(io.ErrUnexpectedEOF))
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(body), Request: r}, nil
}

// countingRoute is the next route: it must never be asked.
type countingRoute struct{ calls int }

func (c *countingRoute) Name() string { return messaging.ProviderAlphaSMS }
func (c *countingRoute) Real() bool   { return true }
func (c *countingRoute) Send(context.Context, messaging.SMS) (messaging.SMSResult, error) {
	c.calls++
	return messaging.SMSResult{Provider: messaging.ProviderAlphaSMS, ProviderRef: "x", Status: messaging.SMSAccepted}, nil
}

// BUG-1566: an SMS whose route answered 200 but whose answer was cut off was a temporary failure: sent again by the
// delivery job, and first on the next route, so the person got it twice. It is sent once now, recorded as sent with
// the reason, and neither retried nor handed to the next route.
func TestSMSWhoseAnswerWasLostIsSentOnce(t *testing.T) {
	h := newHarness(t)
	cut, next := &cutRoute{}, &countingRoute{}
	h.m.svc.tr.sms[messaging.ProviderSSLWireless] = messaging.NewSSLWireless(messaging.SSLWirelessConfig{APIToken: "t", SID: "OWLETLY"}, cut)
	h.m.svc.tr.sms[messaging.ProviderAlphaSMS] = next
	tid := h.env.Tenant
	uid := h.owner(tid, "own@example.com")
	tok := h.env.TokenFor(t, tid, uid, "owner")
	testkit.Status(t, h.env.Do(t, "POST", "/v1/notify/preferences/phone", tok, map[string]any{"phone": "01711000123"}), 202)
	for range 3 {
		h.env.RunJobs(t, JobDeliver)
		h.env.Clock.Advance(10 * time.Minute)
	}
	var sms []Message
	for _, m := range h.messages() {
		if m.Channel == ChannelSMS {
			sms = append(sms, m)
		}
	}
	if len(sms) != 1 || sms[0].Status != StatusSent || sms[0].Provider != messaging.ProviderSSLWireless ||
		sms[0].StatusReason != messaging.NoteAnswerLost || sms[0].ProviderRef == "" {
		t.Fatalf("the code SMS %+v", sms)
	}
	if cut.calls != 1 || next.calls != 0 {
		t.Fatalf("sent %d times on the route whose answer was lost, %d on the next", cut.calls, next.calls)
	}
}
