package integrations

import (
	"context"
	"strconv"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/messaging"
)

// The messaging transports' wire transcripts (wire_test.go): the SMS routes (SSL Wireless, Alpha SMS, Twilio, the
// Android gateway) and the team-chat forwarders (Telegram, Slack).

func TestWireMessaging(t *testing.T) {
	ctx := context.Background()
	sms := messaging.SMS{ID: "0193f4a0-1111-7000-8000-00000000abcd", To: "+8801712345678", Text: "আপনার কোড 123456"}
	statusErrors := func(w *wire, method, path string, op func() (any, error)) {
		for _, st := range []int{400, 401, 408, 429, 500} {
			w.once(method, path, st, `{"error":"no"}`)
			w.do(method+" answered HTTP "+strconv.Itoa(st), op)
		}
		w.broken(method, path)
		w.do(method+" transport error", op)
	}
	// BUG-1566: a 2xx whose answer cannot be read; a send is accepted, never sent again (sentUnknown)
	lostAnswers := func(w *wire, method, path string, status int, body string, op func() (any, error)) {
		w.cutOff(method, path, status, body)
		w.do(method+" answer cut off part way", op)
		w.once(method, path, status, ``)
		w.do(method+" answered with an empty body", op)
	}

	t.Run("sslwireless", func(t *testing.T) {
		w := newWire(t)
		p := messaging.NewSSLWireless(messaging.SSLWirelessConfig{APIToken: "ssl-token", SID: "OWLETLY"}, w.client())
		send := func() (any, error) { return p.Send(ctx, sms) }
		w.on("POST", "/send-sms", 200, `{"status":"SUCCESS","status_code":200,"error_message":"","smsinfo":[{"sms_status":"SUCCESS","status_message":"Success","msisdn":"8801712345678","sms_type":"EN","sms_body":"x","csms_id":"00000000abcd","reference_id":"5f1b"}]}`)
		w.do("Send", send)
		for _, body := range []string{`{"status":"SUCCESS","smsinfo":[{"sms_status":"DUPLICATE","reference_id":7}]}`,
			`{"status":"FAILED","smsinfo":[{"sms_status":"INVALID","status_message":"Invalid MSISDN"}]}`,
			`{"status":"FAILED","status_code":4003,"error_message":"Insufficient balance"}`, `{"status":"SUCCESS"}`, `oops`} {
			w.once("POST", "/send-sms", 200, body)
			w.do("Send answered "+body, send)
		}
		statusErrors(w, "POST", "/send-sms", send)
		lostAnswers(w, "POST", "/send-sms", 200, `{"status":"FAILED","status_code":4003,"error_message":"Insufficient balance"}`, send)
		w.golden("messaging-sslwireless")
	})

	t.Run("alphasms", func(t *testing.T) {
		w := newWire(t)
		p := messaging.NewAlphaSMS(messaging.AlphaSMSConfig{APIKey: "alpha-key", SenderID: "OWLETLY", URL: "https://api.sms.net.bd/"}, w.client())
		send := func() (any, error) { return p.Send(ctx, sms) }
		w.on("POST", "/sendsms", 200, `{"error":0,"msg":"Request successfully submitted","data":{"request_id":1234567}}`)
		w.do("Send", send)
		w.once("POST", "/sendsms", 200, `{"error":405,"msg":"Authorization required"}`)
		w.do("Send refused permanently", send)
		w.once("POST", "/sendsms", 200, `{"error":417,"msg":"Insufficient balance"}`)
		w.do("Send refused for now", send)
		statusErrors(w, "POST", "/sendsms", send)
		w.on("GET", "/report/request/", 200, `{"error":0,"msg":"Success","data":{"request_id":1234567,"request_status":"Complete","recipients":[{"number":"8801712345678","status":"Delivered"}]}}`)
		w.do("Poll", func() (any, error) { return p.Poll(ctx, "1234567") })
		w.once("GET", "/report/request/", 200, `{"request_status":"Pending","recipients":[{"status":"failed"}]}`)
		w.do("Poll (old shape)", func() (any, error) { return p.Poll(ctx, "1234567") })
		statusErrors(w, "GET", "/report/request/", func() (any, error) { return p.Poll(ctx, "1234567") })
		lostAnswers(w, "POST", "/sendsms", 200, `{"error":417,"msg":"Insufficient balance"}`, send)
		lostAnswers(w, "GET", "/report/request/", 200, `{"error":0,"msg":"Success","data":{"request_status":"Complete","recipients":[{"status":"Delivered"}]}}`,
			func() (any, error) { return p.Poll(ctx, "1234567") })
		w.golden("messaging-alphasms")
	})

	t.Run("twilio", func(t *testing.T) {
		w := newWire(t)
		p := messaging.NewTwilio(messaging.TwilioConfig{AccountSID: "AC123", AuthToken: "tw-token", From: "+61400000000"}, w.client(),
			"https://core.owletly.test/hooks/notify/sms/twilio")
		send := func() (any, error) { return p.Send(ctx, sms) }
		w.on("POST", "/Messages.json", 201, `{"sid":"SM1","status":"queued","num_segments":"2"}`)
		w.do("Send", send)
		w.once("POST", "/Messages.json", 400, `{"code":21211,"message":"The 'To' number is not a valid phone number.","status":400}`)
		w.do("Send to an invalid number", send)
		statusErrors(w, "POST", "/Messages.json", send)
		svc := messaging.NewTwilio(messaging.TwilioConfig{AccountSID: "AC123", AuthToken: "tw-token", MessagingServiceSID: "MG1"}, w.client(), "")
		w.do("Send through a messaging service", func() (any, error) { return svc.Send(ctx, sms) })
		lostAnswers(w, "POST", "/Messages.json", 201, `{"sid":"SM2","status":"queued","num_segments":"2"}`, send)
		w.golden("messaging-twilio")
	})

	t.Run("android", func(t *testing.T) {
		w := newWire(t)
		p := messaging.NewAndroid(messaging.AndroidConfig{URL: "http://10.66.0.2:8080/", Username: "sms", Password: "gw-pass", SIM: 2}, w.client())
		send := func() (any, error) { return p.Send(ctx, sms) }
		w.on("POST", "/messages", 202, `{"id":"0193f4a0-1111-7000-8000-00000000abcd","state":"Pending"}`)
		w.do("Send", send)
		w.once("POST", "/messages", 200, `{"id":"gw-1","state":"Sent"}`)
		w.do("Send (sent at once)", send)
		w.once("POST", "/messages", 200, `{"state":"Failed"}`)
		w.do("Send failed on the phone", send)
		w.once("POST", "/messages", 409, ``)
		w.do("Send again (queued already)", send)
		w.on("POST", "/message", 202, `{"state":"Delivered"}`)
		w.once("POST", "/messages", 404, ``)
		w.do("Send to an older app", send)
		statusErrors(w, "POST", "/messages", send)
		lostAnswers(w, "POST", "/messages", 202, `{"id":"0193f4a0-1111-7000-8000-00000000abcd","state":"Failed"}`, send)
		w.golden("messaging-android")
	})

	t.Run("chat", func(t *testing.T) {
		w := newWire(t)
		fw := messaging.ChatForwarders(messaging.FeedbackForwardConfig{TelegramBotToken: "123:tg-token", TelegramChatID: "-1001",
			SlackWebhookURL: "https://hooks.slack.com/services/T0/B0/xyz"}, w.client())
		w.on("POST", "/sendMessage", 200, `{"ok":true}`)
		w.on("POST", "/services/", 200, `ok`)
		for _, f := range fw {
			post := func() (any, error) { return nil, f.Post(ctx, "Feedback from <Karim> & co: https://owletly.test/x") }
			w.do(f.Name()+" Post", post)
			w.once("POST", "", 400, `{"ok":false,"description":"Bad Request: chat not found"}`)
			w.do(f.Name()+" Post refused", post)
			w.once("POST", "", 500, ``)
			w.do(f.Name()+" Post during an outage", post)
			w.broken("POST", "")
			w.do(f.Name()+" Post transport error", post)
			lostAnswers(w, "POST", "", 200, `{"ok":true}`, post) // posted: never posted again
		}
		w.golden("messaging-chat")
	})
}
