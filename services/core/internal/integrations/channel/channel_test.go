package channel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

func TestVerifyMetaSignature(t *testing.T) {
	body := []byte(`{"object":"page","entry":[]}`)
	good := SignMeta(body, "s3cret")
	cases := []struct {
		name   string
		header string
		secret string
		ok     bool
	}{
		{"valid", good, "s3cret", true},
		{"tampered body signature", SignMeta([]byte(`{}`), "s3cret"), "s3cret", false},
		{"wrong secret", good, "other", false},
		{"missing header", "", "s3cret", false},
		{"wrong prefix", "sha1=" + strings.TrimPrefix(good, "sha256="), "s3cret", false},
		{"no prefix", strings.TrimPrefix(good, "sha256="), "s3cret", false},
		{"not hex", "sha256=zzzz", "s3cret", false},
		{"no secret configured", good, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := http.Header{}
			if c.header != "" {
				h.Set(MetaSignatureHeader, c.header)
			}
			err := VerifyMetaSignature(body, h, c.secret)
			if (err == nil) != c.ok {
				t.Fatalf("err = %v, want ok=%v", err, c.ok)
			}
		})
	}
}

func TestParseMessengerWithAdReferralAndAttachments(t *testing.T) {
	body := `{"object":"page","entry":[{"id":"PAGE1","time":1700000000000,"messaging":[
	 {"sender":{"id":"PSID1"},"recipient":{"id":"PAGE1"},"timestamp":1700000000000,
	  "message":{"mid":"m1","text":"A2 er dam koto?","referral":{"ref":"campaign_id=cmp-9","source":"ADS","type":"OPEN_THREAD","ad_id":"AD-77"}}},
	 {"sender":{"id":"PSID1"},"recipient":{"id":"PAGE1"},"timestamp":1700000001000,
	  "message":{"mid":"m2","attachments":[{"type":"audio","payload":{"url":"https://cdn.fbsbx.com/v.mp4"}}]}},
	 {"sender":{"id":"PAGE1"},"recipient":{"id":"PSID1"},"timestamp":1700000002000,"message":{"mid":"m3","text":"echo","is_echo":true}},
	 {"sender":{"id":"PSID1"},"recipient":{"id":"PAGE1"},"timestamp":1700000003000,"delivery":{"mids":["out1"],"watermark":1700000003000}},
	 {"sender":{"id":"PSID1"},"recipient":{"id":"PAGE1"},"timestamp":1700000004000,"read":{"watermark":1700000004000}},
	 {"sender":{"id":"PSID2"},"recipient":{"id":"PAGE1"},"timestamp":1700000005000,"referral":{"ref":"cmp:winter","source":"ADS","type":"OPEN_THREAD","ad_id":"AD-1"}}
	]}]}`
	in, err := ParseMetaWebhook([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(in) != 5 {
		t.Fatalf("items = %d, want 5 (echo skipped): %+v", len(in), in)
	}
	if in[0].Kind != KindMessage || in[0].Text != "A2 er dam koto?" || in[0].Referral == nil || !in[0].Referral.IsAd() ||
		in[0].Referral.AdID != "AD-77" || in[0].Referral.CampaignID != "cmp-9" {
		t.Fatalf("message 1: %+v / %+v", in[0], in[0].Referral)
	}
	if in[1].Attachments[0].Type != "audio" || in[1].Attachments[0].URL == "" {
		t.Fatalf("audio attachment: %+v", in[1].Attachments)
	}
	if in[2].Kind != KindDelivery || in[2].StatusIDs[0] != "out1" || in[3].Kind != KindRead || in[3].Watermark.IsZero() {
		t.Fatalf("statuses: %+v %+v", in[2], in[3])
	}
	if in[4].Kind != KindReferral || in[4].Referral.CampaignID != "winter" {
		t.Fatalf("referral event: %+v", in[4])
	}
}

func TestParseWhatsAppMediaReferralStatuses(t *testing.T) {
	body := `{"object":"whatsapp_business_account","entry":[{"id":"WABA","changes":[{"field":"messages","value":{
	 "messaging_product":"whatsapp","metadata":{"phone_number_id":"PN1"},
	 "contacts":[{"wa_id":"8801711500001","profile":{"name":"Farhana"}}],
	 "messages":[
	  {"from":"8801711500001","id":"wamid.1","timestamp":"1700000000","type":"text","text":{"body":"hi"},
	   "referral":{"source_url":"https://fb.me/x","source_id":"AD-5","source_type":"ad","headline":"Winter","ctwa_clid":"clid"}},
	  {"from":"8801711500001","id":"wamid.2","timestamp":"1700000001","type":"audio","audio":{"id":"MEDIA1","mime_type":"audio/ogg; codecs=opus","voice":true}},
	  {"from":"8801711500001","id":"wamid.3","timestamp":"1700000002","type":"interactive","interactive":{"type":"button_reply","button_reply":{"id":"confirm","title":"Confirm"}}},
	  {"from":"8801711500001","id":"wamid.4","timestamp":"1700000003","type":"image","image":{"id":"IMG1","mime_type":"image/jpeg","caption":"eta koto?"}}
	 ],
	 "statuses":[
	  {"id":"wamid.out1","status":"delivered","timestamp":"1700000010","recipient_id":"8801711500001"},
	  {"id":"wamid.out2","status":"failed","timestamp":"1700000011","recipient_id":"8801711500001","errors":[{"code":131047,"title":"Re-engagement message"}]},
	  {"id":"wamid.out3","status":"sent","timestamp":"1700000012","recipient_id":"8801711500001"}
	 ]}}]}]}`
	in, err := ParseMetaWebhook([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(in) != 6 {
		t.Fatalf("items = %d, want 6", len(in))
	}
	if in[0].SenderName != "Farhana" || in[0].AccountID != "PN1" || in[0].Referral.AdID != "AD-5" || !in[0].Referral.IsAd() {
		t.Fatalf("text: %+v", in[0])
	}
	if a := in[1].Attachments[0]; a.Type != "audio" || a.ID != "MEDIA1" || !a.Voice {
		t.Fatalf("audio: %+v", a)
	}
	if in[2].Payload != "confirm" || in[2].Text != "Confirm" {
		t.Fatalf("button: %+v", in[2])
	}
	if in[3].Text != "eta koto?" || in[3].Attachments[0].Type != "image" {
		t.Fatalf("image: %+v", in[3])
	}
	if in[4].Kind != KindDelivery || in[5].Kind != KindFailed || !strings.Contains(in[5].Error, "131047") {
		t.Fatalf("statuses: %+v %+v", in[4], in[5])
	}
	refs, err := MetaAccounts([]byte(body))
	if err != nil || len(refs) != 1 || refs[0] != (AccountRef{Channel: WhatsApp, AccountID: "PN1"}) {
		t.Fatalf("accounts: %+v %v", refs, err)
	}
}

func TestParseCommentsAndRejects(t *testing.T) {
	body := `{"object":"page","entry":[{"id":"PAGE1","time":1700000000000,"changes":[
	 {"field":"feed","value":{"item":"comment","verb":"add","comment_id":"C1","post_id":"P1","message":"price?","from":{"id":"U1","name":"Rakib"},"created_time":1700000000}},
	 {"field":"feed","value":{"item":"reaction","verb":"add"}},
	 {"field":"feed","value":{"item":"comment","verb":"add","comment_id":"C2","post_id":"P1","message":"thanks","from":{"id":"PAGE1","name":"Shop"}}}
	]}]}`
	in, err := ParseMetaWebhook([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(in) != 1 || in[0].Kind != KindComment || in[0].CommentID != "C1" || in[0].MessageID != "comment:C1" {
		t.Fatalf("comments: %+v", in)
	}
	if _, err := ParseMetaWebhook([]byte(`{"object":"user"}`)); err == nil {
		t.Fatal("unsupported object accepted")
	}
	if _, err := ParseMetaWebhook([]byte(`{nope`)); err == nil {
		t.Fatal("malformed JSON accepted")
	}
	if _, err := MetaAccounts([]byte(`{"object":"user"}`)); err == nil {
		t.Fatal("MetaAccounts accepted unsupported object")
	}
}

func TestSimulatorRoundTripWebhook(t *testing.T) {
	for _, ch := range []string{Messenger, Instagram, WhatsApp} {
		t.Run(ch, func(t *testing.T) {
			sim := NewSimulator(ikit.Config{Name: ch})
			in := Inbound{Kind: KindMessage, AccountID: "ACC", SenderID: "8801711500002", SenderName: "Rakib", MessageID: "mid-1",
				Text: "dam koto", Referral: &Referral{AdID: "AD-1", Source: "ADS"}, Timestamp: time.Unix(1700000000, 0)}
			body, h := sim.InboundWebhook(in, "sec")
			if err := sim.VerifySignature(body, h, "sec"); err != nil {
				t.Fatal(err)
			}
			got, err := sim.ParseWebhook(body)
			if err != nil || len(got) != 1 {
				t.Fatalf("parse: %v %+v", err, got)
			}
			if got[0].Text != "dam koto" || got[0].MessageID != "mid-1" || got[0].Referral == nil || got[0].Referral.AdID != "AD-1" {
				t.Fatalf("round trip: %+v %+v", got[0], got[0].Referral)
			}
			res, err := sim.Send(context.Background(), OutboundMessage{RecipientID: "x1", Text: "hello"})
			if err != nil || !strings.HasPrefix(res.MessageID, "sim."+ch+".mid.") {
				t.Fatalf("send: %v %+v", err, res)
			}
			if _, err := sim.Send(context.Background(), OutboundMessage{RecipientID: "x0000", Text: "hello"}); !apperr.HasCode(err, "recipient_unreachable") {
				t.Fatalf("unreachable: %v", err)
			}
			m, err := sim.FetchMedia(context.Background(), Attachment{ID: "nope"})
			if err != nil || string(m.Data) != string(SimulatedAudio) {
				t.Fatalf("media: %v", err)
			}
		})
	}
	a := NewSimulator(ikit.Config{Name: Messenger})
	b := NewSimulator(ikit.Config{Name: Messenger})
	ra, _ := a.Send(context.Background(), OutboundMessage{RecipientID: "r", Text: "x"})
	rb, _ := b.Send(context.Background(), OutboundMessage{RecipientID: "r", Text: "x"})
	if ra.MessageID == rb.MessageID {
		t.Fatal("two simulator instances produced the same message id (would collide after a restart)")
	}
}

type recorded struct {
	Method, Path, Auth, Query string
	Body                      map[string]any
}

func graphServer(t *testing.T, handle func(r recorded) (int, string)) (*httptest.Server, *[]recorded) {
	t.Helper()
	var mu sync.Mutex
	var calls []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rec := recorded{Method: r.Method, Path: r.URL.Path, Auth: r.Header.Get("Authorization"), Query: r.URL.RawQuery}
		_ = json.Unmarshal(b, &rec.Body)
		mu.Lock()
		calls = append(calls, rec)
		mu.Unlock()
		status, resp := handle(rec)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, resp)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func liveAdapter(t *testing.T, name, base string, extra map[string]string) Provider {
	t.Helper()
	f, ok := Lookup(name)
	if !ok {
		t.Fatalf("no live adapter %s", name)
	}
	creds := map[string]string{CredAccessToken: "EAAtoken-secret", CredGraphBase: base, CredGraphVersion: "v21.0"}
	for k, v := range extra {
		creds[k] = v
	}
	p, err := f(ikit.Config{Name: name, Credentials: creds, HTTP: &http.Client{Timeout: 5 * time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMessengerLiveSendAndPrivateReply(t *testing.T) {
	srv, calls := graphServer(t, func(r recorded) (int, string) {
		return 200, `{"recipient_id":"PSID1","message_id":"m_abc"}`
	})
	p := liveAdapter(t, Messenger, srv.URL, map[string]string{CredAppSecret: "appsec"})
	res, err := p.Send(context.Background(), OutboundMessage{RecipientID: "PSID1", Text: "Hello",
		QuickReplies: []QuickReply{{Title: "Order now please confirm it", Payload: "ORDER"}}, Tag: TagPostPurchaseUpdate})
	if err != nil || res.MessageID != "m_abc" {
		t.Fatalf("send: %v %+v", err, res)
	}
	if _, err := p.PrivateReply(context.Background(), "C1", OutboundMessage{Text: "Inbox e details dilam"}); err != nil {
		t.Fatal(err)
	}
	c := (*calls)[0]
	if c.Path != "/v21.0/me/messages" || c.Auth != "Bearer EAAtoken-secret" || !strings.Contains(c.Query, "appsecret_proof=") {
		t.Fatalf("request: %+v", c)
	}
	if strings.Contains(c.Query, "EAAtoken") {
		t.Fatal("token leaked into the URL")
	}
	if c.Body["messaging_type"] != "MESSAGE_TAG" || c.Body["tag"] != TagPostPurchaseUpdate {
		t.Fatalf("tag: %+v", c.Body)
	}
	qr := c.Body["message"].(map[string]any)["quick_replies"].([]any)[0].(map[string]any)
	if len([]rune(qr["title"].(string))) > 20 {
		t.Fatalf("quick reply title not truncated: %v", qr["title"])
	}
	pr := (*calls)[1]
	if pr.Body["recipient"].(map[string]any)["comment_id"] != "C1" {
		t.Fatalf("private reply: %+v", pr.Body)
	}
}

func TestWhatsAppLivePayloads(t *testing.T) {
	srv, calls := graphServer(t, func(r recorded) (int, string) {
		return 200, `{"messaging_product":"whatsapp","messages":[{"id":"wamid.X"}]}`
	})
	p := liveAdapter(t, WhatsApp, srv.URL, map[string]string{CredPhoneNumberID: "PN1"})
	ctx := context.Background()
	if _, err := p.Send(ctx, OutboundMessage{RecipientID: "+8801711500001", Text: "Confirm?", QuickReplies: []QuickReply{{Title: "Yes", Payload: "yes"}, {Title: "No", Payload: "no"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Send(ctx, OutboundMessage{RecipientID: "8801711500001", TemplateName: "order_update", TemplateLanguage: "bn", TemplateParams: []string{"SO-1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Send(ctx, OutboundMessage{RecipientID: "8801711500001", Text: "see https://x.test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.PrivateReply(ctx, "C1", OutboundMessage{Text: "x"}); err == nil {
		t.Fatal("whatsapp private reply accepted")
	}
	btn := (*calls)[0]
	if btn.Path != "/v21.0/PN1/messages" || btn.Body["to"] != "8801711500001" || btn.Body["type"] != "interactive" {
		t.Fatalf("buttons: %+v", btn)
	}
	tpl := (*calls)[1].Body["template"].(map[string]any)
	if tpl["name"] != "order_update" || tpl["language"].(map[string]any)["code"] != "bn" {
		t.Fatalf("template: %+v", tpl)
	}
	txt := (*calls)[2].Body
	if txt["type"] != "text" || txt["text"].(map[string]any)["preview_url"] != true {
		t.Fatalf("text: %+v", txt)
	}
	list := WhatsAppPayload(OutboundMessage{RecipientID: "1", Text: "pick", QuickReplies: []QuickReply{{Title: "a"}, {Title: "b"}, {Title: "c"}, {Title: "d"}}})
	if list["interactive"].(map[string]any)["type"] != "list" {
		t.Fatalf("4 options must become a list: %+v", list)
	}
}

func TestGraphErrorMapping(t *testing.T) {
	cases := []struct {
		status    int
		body      string
		code      string
		retryable bool
	}{
		{400, `{"error":{"message":"Invalid OAuth access token","code":190}}`, CodeAuthFailed, false},
		{400, `{"error":{"message":"outside window","code":10,"error_subcode":2018278}}`, CodeOutsideWindow, false},
		{400, `{"error":{"message":"Re-engagement message","code":131047}}`, CodeOutsideWindow, false},
		{400, `{"error":{"message":"bad param","code":100}}`, CodeRejected, false},
		{500, `{"error":{"message":"oops","code":1}}`, "", true},
		{400, `{"error":{"message":"rate","code":613}}`, "", true},
		{403, `{"error":{"message":"perm","code":200}}`, CodeAuthFailed, false},
	}
	for _, c := range cases {
		err := mapGraphError("messenger", c.status, []byte(c.body))
		if c.retryable {
			if !strings.Contains(err.Error(), ikit.ErrUnavailable.Error()) {
				t.Errorf("%s: want retryable, got %v", c.body, err)
			}
			continue
		}
		if !apperr.HasCode(err, c.code) {
			t.Errorf("%s: code %q, want %q", c.body, apperr.From(err).Code, c.code)
		}
	}
	srv, _ := graphServer(t, func(recorded) (int, string) {
		return 400, `{"error":{"message":"Invalid OAuth access token","code":190}}`
	})
	p := liveAdapter(t, Instagram, srv.URL, nil)
	_, err := p.Send(context.Background(), OutboundMessage{RecipientID: "IG1", Text: "x"})
	if !apperr.HasCode(err, CodeAuthFailed) || strings.Contains(err.Error(), "EAAtoken") {
		t.Fatalf("auth error / token leak: %v", err)
	}
}

func TestWhatsAppFetchMediaTwoStep(t *testing.T) {
	var srvURL string
	srv, calls := graphServer(t, func(r recorded) (int, string) {
		if r.Path == "/v21.0/MEDIA1" {
			return 200, `{"url":"` + srvURL + `/blob/MEDIA1","mime_type":"audio/ogg"}`
		}
		return 200, `"binary"`
	})
	srvURL = srv.URL
	p := liveAdapter(t, WhatsApp, srv.URL, map[string]string{CredPhoneNumberID: "PN1"})
	m, err := p.(MediaFetcher).FetchMedia(context.Background(), Attachment{Type: "audio", ID: "MEDIA1"})
	if err != nil || m.ContentType != "audio/ogg" || len(m.Data) == 0 {
		t.Fatalf("fetch: %v %+v", err, m)
	}
	if len(*calls) != 2 || (*calls)[1].Auth != "Bearer EAAtoken-secret" {
		t.Fatalf("calls: %+v", *calls)
	}
}

func TestLiveFactoryValidation(t *testing.T) {
	f, _ := Lookup(WhatsApp)
	if _, err := f(ikit.Config{Name: WhatsApp, Credentials: map[string]string{CredAccessToken: "t"}}); err == nil {
		t.Fatal("whatsapp without phone_number_id accepted")
	}
	f, _ = Lookup(Messenger)
	if _, err := f(ikit.Config{Name: Messenger, Credentials: map[string]string{}}); err == nil {
		t.Fatal("missing token accepted")
	}
	if _, err := f(ikit.Config{Name: Messenger, Credentials: map[string]string{CredAccessToken: "t", CredGraphBase: "http://evil.example"}}); err == nil {
		t.Fatal("plain http non-loopback base accepted")
	}
	if _, err := f(ikit.Config{Name: Messenger, Credentials: map[string]string{CredAccessToken: "t", CredGraphVersion: "21"}}); err == nil {
		t.Fatal("bad version accepted")
	}
	for v, ok := range map[string]bool{"v21.0": true, "v9.0": true, "21.0": false, "v21": false, "": false} {
		if ValidGraphVersion(v) != ok {
			t.Errorf("ValidGraphVersion(%q) != %v", v, ok)
		}
	}
	if campaignFromRef("utm_campaign=eid") != "eid" || campaignFromRef("cmp:x") != "x" || campaignFromRef("plain") != "" {
		t.Fatal("campaignFromRef")
	}
}
