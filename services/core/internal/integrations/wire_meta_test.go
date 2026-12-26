package integrations

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The Meta adapters' wire transcripts (wire_test.go): ads (Marketing API insights, Conversions API), the channel
// adapters (Messenger, Instagram, WhatsApp Cloud API) and closer's onboarding graph.

func wireGraphErrors(w *wire, method, path string, op func() (any, error)) {
	for _, body := range []string{
		`{"error":{"message":"Invalid OAuth access token.","type":"OAuthException","code":190,"error_subcode":463,"fbtrace_id":"AbC"}}`,
		`{"error":{"message":"(#100) Invalid parameter","type":"OAuthException","code":100,"fbtrace_id":"AbD"}}`,
		`{"error":{"message":"(#10) Permission denied","code":10,"error_subcode":2018278}}`,
		`{"error":{"message":"(#131047) Re-engagement message","code":131047}}`,
		`{"error":{"message":"User request limit reached","code":17}}`,
		`{"error":{"message":"(#200) Requires ads_read","code":200}}`,
		`{"error":{"code":80004}}`,
		`{"error":{"message":"Unknown","code":999}}`,
	} {
		w.once(method, path, 400, body)
		w.do(method+" answered a Graph error", op)
	}
	for _, st := range []int{401, 403, 429, 500} {
		w.once(method, path, st, ``)
		w.do(method+" answered HTTP "+strconv.Itoa(st), op)
	}
	w.once(method, path, 200, `not json`)
	w.do(method+" answered unreadable JSON", op)
	w.broken(method, path)
	w.do(method+" transport error", op)
}

func TestWireAds(t *testing.T) {
	ctx := context.Background()
	w := newWire(t)
	f, _ := ads.Adapters.Lookup(ads.MetaName)
	p, err := f(w.cfg(ads.MetaName, map[string]string{ads.CredAccessToken: "EAAB-ads-token", ads.CredAppSecret: "app-secret"}))
	must.NoErr(t, err)
	w.on("GET", "/campaigns", 200, `{"data":[{"id":"120201","name":"Eid","status":"ACTIVE","objective":"OUTCOME_SALES"}],"paging":{"cursors":{"after":"QVFJ"}}}`)
	w.once("GET", "/campaigns", 200, `{"data":[{"id":"120200","name":"Winter","status":"ACTIVE","effective_status":"CAMPAIGN_PAUSED","objective":"OUTCOME_ENGAGEMENT"}],"paging":{"cursors":{"after":"QVFI"},"next":"https://graph.facebook.com/v24.0/act_1/campaigns?after=QVFI&access_token=EAAB"}}`)
	w.do("Campaigns (two pages)", func() (any, error) { return p.Campaigns(ctx, "123456789") })
	w.do("Campaigns invalid account", func() (any, error) { return p.Campaigns(ctx, "act_dt_demo") })
	w.on("GET", "/insights", 200, `{"data":[{"date_start":"2026-12-19","campaign_id":"120200","campaign_name":"Winter","adset_id":"1","adset_name":"S","ad_id":"9","ad_name":"A","spend":"123.456","impressions":"1000","clicks":"12","account_currency":"BDT","actions":[{"action_type":"onsite_conversion.messaging_conversation_started_7d","value":"4"},{"action_type":"onsite_conversion.messaging_conversation_started_1d","value":"3"}]}]}`)
	dhaka := time.FixedZone("BST", 6*3600)
	w.do("Spend", func() (any, error) {
		return p.Spend(ctx, "act_123456789", time.Date(2026, 12, 19, 0, 0, 0, 0, dhaka), time.Date(2026, 12, 20, 0, 0, 0, 0, dhaka))
	})
	w.once("GET", "/insights", 200, `{"data":[{"date_start":"2026-12-19","spend":"12x"}]}`)
	w.do("Spend unreadable amount", func() (any, error) {
		return p.Spend(ctx, "act_123456789", time.Date(2026, 12, 19, 0, 0, 0, 0, dhaka), time.Date(2026, 12, 20, 0, 0, 0, 0, dhaka))
	})
	wireGraphErrors(w, "GET", "/campaigns", func() (any, error) { return p.Campaigns(ctx, "act_123456789") })
	es := p.(ads.EventSender)
	ev := []ads.ServerEvent{{EventName: "Purchase", EventTime: wireEpoch.Add(-time.Hour).Unix(), EventID: "order:SO-42", ActionSource: ads.SourceBusinessMessaging,
		MessagingChannel: ads.ChannelMessenger, UserData: ads.UserData{PageID: "1001", PageScopedUserID: "2002", Ph: []string{ads.Hash("8801712345678")}},
		CustomData: &ads.CustomData{Currency: "BDT", Value: "1380.50", OrderID: "SO-42"}}}
	w.on("POST", "/events", 200, `{"events_received":1,"messages":[],"fbtrace_id":"A1B2"}`)
	w.do("SendEvents", func() (any, error) { return es.SendEvents(ctx, "1234567890", ev, "TEST123") })
	w.do("SendEvents invalid", func() (any, error) { return es.SendEvents(ctx, "x", ev, "") })
	wireGraphErrors(w, "POST", "/events", func() (any, error) { return es.SendEvents(ctx, "1234567890", ev, "") })
	w.golden("ads-meta")
}

func TestWireChannel(t *testing.T) {
	ctx := context.Background()
	msg := channel.OutboundMessage{RecipientID: "24680", Text: "আপনার অর্ডার নিশ্চিত হয়েছে: https://owletly.test/o/42",
		QuickReplies: []channel.QuickReply{{Title: "হ্যাঁ", Payload: "YES"}, {Title: "না", Payload: "NO"}}}
	for _, name := range []string{channel.Messenger, channel.Instagram, channel.WhatsApp} {
		t.Run(name, func(t *testing.T) {
			w := newWire(t).mask(`"latency_ms":[0-9]+`)
			f, _ := channel.Adapters.Lookup(name)
			p, err := f(w.cfg(name, map[string]string{channel.CredAccessToken: "EAAB-page-token", channel.CredAppSecret: "app-secret",
				channel.CredPhoneNumberID: "106540352242922"}))
			must.NoErr(t, err)
			w.on("POST", "/messages", 200, `{"recipient_id":"24680","message_id":"m_1","messaging_product":"whatsapp","messages":[{"id":"wamid.HBgM"}]}`)
			w.do("Send text with quick replies", func() (any, error) { return p.Send(ctx, msg) })
			w.do("Send template", func() (any, error) {
				return p.Send(ctx, channel.OutboundMessage{RecipientID: "+8801712345678", TemplateName: "order_update", TemplateParams: []string{"SO-42"}})
			})
			w.do("Send attachment", func() (any, error) {
				return p.Send(ctx, channel.OutboundMessage{RecipientID: "24680", Attachments: []channel.Attachment{{Type: "file", URL: "https://cdn.owletly.test/i.pdf", Caption: "invoice"}}})
			})
			w.do("Send nothing", func() (any, error) { return p.Send(ctx, channel.OutboundMessage{RecipientID: "24680"}) })
			w.once("POST", "/messages", 200, `{"messages":[]}`)
			w.do("Send without an id back", func() (any, error) { return p.Send(ctx, msg) })
			w.do("PrivateReply", func() (any, error) {
				return p.PrivateReply(ctx, "10101_2020", channel.OutboundMessage{Text: "inbox e janalam"})
			})
			wireGraphErrors(w, "POST", "/messages", func() (any, error) { return p.Send(ctx, msg) })
			mf := p.(channel.MediaFetcher)
			// WhatsApp downloads from the lookaside URL its media metadata names (the Bearer token on it), the others
			// from the attachment's own URL: the answers below go to whichever download the adapter makes.
			media := "/cdn/"
			if name == channel.WhatsApp {
				media = "/whatsapp_business/attachments/"
			}
			w.on("GET", "/106540", 200, `{"url":"https://lookaside.fbsbx.com/whatsapp_business/attachments/?mid=1","mime_type":"audio/ogg"}`)
			w.on("GET", "/whatsapp_business/attachments/", 200, `OggS-voice-bytes`)
			w.on("GET", "/cdn/", 200, `JPEG-bytes`, "Content-Type", "image/jpeg")
			w.do("FetchMedia", func() (any, error) {
				return mf.FetchMedia(ctx, channel.Attachment{Type: "audio", ID: "1065403522429220", URL: "https://scontent.xx.fbcdn.net/cdn/v/1.jpg"})
			})
			image := func() (any, error) {
				return mf.FetchMedia(ctx, channel.Attachment{Type: "image", ID: "1065403522429220", URL: "https://scontent.xx.fbcdn.net/cdn/v/1.jpg"})
			}
			w.once("GET", media, 404, `{"error":{"message":"gone","code":100}}`)
			w.do("FetchMedia gone", image)
			w.do("FetchMedia insecure URL", func() (any, error) {
				return mf.FetchMedia(ctx, channel.Attachment{Type: "image", URL: "ftp://example.test/x"})
			})
			w.broken("GET", media)
			w.do("FetchMedia transport error", image)
			w.cutOff("GET", media, 200, `JPEG-by`)
			w.do("FetchMedia cut off", image)
			w.cutOff("GET", media, 500, `{"error":{"message":"busy","code":2}}`)
			w.do("FetchMedia error cut off", image)
			w.once("GET", media, 403, `{"error":{"message":"`+strings.Repeat("x", 70<<10)+`","code":10}}`)
			w.do("FetchMedia error past 64 KiB", image)
			w.once("GET", media, 200, strings.Repeat("J", channel.MaxMediaBytes+1))
			w.do("FetchMedia too large", image)
			w.once("GET", media, 200, strings.Repeat("J", channel.MaxMediaBytes))
			w.do("FetchMedia at the limit", func() (any, error) {
				m, err := image()
				if err != nil {
					return nil, err
				}
				return len(m.(channel.Media).Data), nil
			})
			w.on("GET", "/me", 200, `{"id":"1001","name":"Dhaka Threads"}`)
			w.on("GET", "/106540352242922", 200, `{"id":"106540352242922","display_phone_number":"+880 1711-111111","verified_name":"Dhaka Threads","quality_rating":"GREEN"}`)
			w.do("Check", func() (any, error) { return p.(channel.Checker).Check(ctx) })
			w.golden("channel-" + name)
		})
	}
}

func TestWireMetaConnect(t *testing.T) {
	ctx := context.Background()
	w := newWire(t)
	g, err := channel.NewMetaGraph(channel.MetaApp{AppID: "1234567890", AppSecret: "meta-app-secret"}, w.cfg("meta", nil))
	must.NoErr(t, err)
	w.on("GET", "/oauth/access_token", 200, `{"access_token":"EAAB-user","token_type":"bearer","expires_in":5183944}`)
	w.do("ExchangeCode", func() (any, error) { return g.ExchangeCode(ctx, "AQD-code", "https://app.owletly.test/cb") })
	w.once("GET", "/oauth/access_token", 400, `{"error":{"message":"This authorization code has been used.","type":"OAuthException","code":100}}`)
	w.do("ExchangeCode used code", func() (any, error) { return g.ExchangeCode(ctx, "AQD-code", "") })
	w.do("ExchangeCode no code", func() (any, error) { return g.ExchangeCode(ctx, " ", "") })
	w.once("GET", "/oauth/access_token", 200, `{"access_token":""}`)
	w.do("LongLived without a token back", func() (any, error) { return g.LongLived(ctx, "EAAB-short") })
	w.do("LongLived", func() (any, error) { return g.LongLived(ctx, "EAAB-short") })
	w.on("GET", "/debug_token", 200, `{"data":{"app_id":"1234567890","type":"USER","user_id":"555","is_valid":true,"expires_at":1798000000,"data_access_expires_at":0,"scopes":["pages_messaging","pages_show_list"],"granular_scopes":[{"scope":"pages_messaging","target_ids":["1001"]}]}}`)
	w.do("DebugToken", func() (any, error) { return g.DebugToken(ctx, "EAAB-user") })
	w.once("GET", "/debug_token", 200, `{"data":{"app_id":"999","is_valid":true,"error":{"code":190,"message":"expired"}}}`)
	w.do("DebugToken of another app", func() (any, error) { return g.DebugToken(ctx, "EAAB-user") })
	w.once("GET", "/debug_token", 500, `{"error":{"message":"down","code":2}}`)
	w.do("DebugToken outage", func() (any, error) { return g.DebugToken(ctx, "EAAB-user") })
	w.on("GET", "/me", 200, `{"id":"555","name":"Karim"}`)
	w.do("Me", func() (any, error) {
		id, name, err := g.Me(ctx, "EAAB-user")
		return []string{id, name}, err
	})
	w.on("GET", "/me/accounts", 200, `{"data":[{"id":"1002","name":"Second","access_token":"EAAB-page2"}],"paging":{"cursors":{"after":"QVFJ"}}}`)
	w.once("GET", "/me/accounts", 200, `{"data":[{"id":"1001","name":"Dhaka Threads","category":"Clothing","tasks":["MESSAGING"],"access_token":"EAAB-page","instagram_business_account":{"id":"1784","username":"dhakathreads"}}],"paging":{"cursors":{"after":"QVFI"},"next":"https://graph.facebook.com/x"}}`)
	w.do("Pages", func() (any, error) { return g.Pages(ctx, "EAAB-user") })
	w.on("POST", "/subscribed_apps", 200, `{"success":true}`)
	w.do("SubscribePage", func() (any, error) { return nil, g.SubscribePage(ctx, "1001", "EAAB-page", channel.PageWebhookFields) })
	w.once("POST", "/subscribed_apps", 200, `{"success":"false"}`)
	w.do("SubscribePage unconfirmed", func() (any, error) { return nil, g.SubscribePage(ctx, "1001", "EAAB-page", []string{"messages"}) })
	w.on("GET", "/subscribed_apps", 200, `{"data":[{"id":"1234567890","subscribed_fields":["messages","feed"],"whatsapp_business_api_data":{"id":"1234567890"}}]}`)
	w.do("PageSubscription", func() (any, error) { return g.PageSubscription(ctx, "1001", "EAAB-page") })
	w.on("DELETE", "/subscribed_apps", 200, `{"success":true}`)
	w.do("UnsubscribePage", func() (any, error) { return nil, g.UnsubscribePage(ctx, "1001", "EAAB-page") })
	w.on("GET", "/phone_numbers", 200, `{"data":[{"id":"106540352242922","display_phone_number":"+880 1711-111111","verified_name":"Dhaka Threads","quality_rating":"GREEN","status":"CONNECTED"}]}`)
	w.do("PhoneNumbers", func() (any, error) { return g.PhoneNumbers(ctx, "20202", "EAAB-biz") })
	w.on("GET", "/106540352242922", 200, `{"id":"106540352242922","display_phone_number":"+880 1711-111111","code_verification_status":"VERIFIED"}`)
	w.do("PhoneNumber", func() (any, error) { return g.PhoneNumber(ctx, "106540352242922", "EAAB-biz") })
	w.do("SubscribeWABA", func() (any, error) { return nil, g.SubscribeWABA(ctx, "20202", "EAAB-biz") })
	w.do("WABASubscribed", func() (any, error) { return g.WABASubscribed(ctx, "20202", "EAAB-biz") })
	w.do("UnsubscribeWABA", func() (any, error) { return nil, g.UnsubscribeWABA(ctx, "20202", "EAAB-biz") })
	w.on("POST", "/register", 200, `{"success":true}`)
	w.do("RegisterPhone", func() (any, error) { return nil, g.RegisterPhone(ctx, "106540352242922", "EAAB-biz", "123456") })
	w.do("RegisterPhone bad PIN", func() (any, error) { return nil, g.RegisterPhone(ctx, "106540352242922", "EAAB-biz", "12") })
	w.on("POST", "/dataset", 200, `{"id":"880088008800"}`)
	w.do("Dataset", func() (any, error) { return g.Dataset(ctx, "1001", "EAAB-page") })
	w.once("POST", "/dataset", 200, `{"id":"x"}`)
	w.do("Dataset without an id", func() (any, error) { return g.Dataset(ctx, "1001", "EAAB-page") })
	wireGraphErrors(w, "GET", "/me", func() (any, error) { return g.Pages(ctx, "EAAB-user") })
	w.golden("channel-meta-connect")
}
