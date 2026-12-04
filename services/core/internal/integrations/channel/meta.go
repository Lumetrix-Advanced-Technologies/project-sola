// Owned by module closer. Consumers must not edit; request changes from the owner.

package channel

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// MetaSignatureHeader carries "sha256=<hex hmac>" on Meta webhooks.
const MetaSignatureHeader = "X-Hub-Signature-256"

// VerifyMetaSignature checks X-Hub-Signature-256 (HMAC-SHA256 of the raw body
// with the app secret) in constant time. A missing header, a wrong prefix or a
// non-hex value all fail.
func VerifyMetaSignature(body []byte, h http.Header, appSecret string) error {
	if appSecret == "" {
		return ikit.NotConfigured("meta", "app secret not set")
	}
	sig := strings.TrimSpace(h.Get(MetaSignatureHeader))
	if !strings.HasPrefix(sig, "sha256=") || !ikit.VerifyHex(appSecret, body, sig) {
		return apperr.Unauthorized("invalid webhook signature")
	}
	return nil
}

// SignMeta returns the X-Hub-Signature-256 value for body (simulators/tests).
func SignMeta(body []byte, appSecret string) string { return "sha256=" + ikit.SignHex(appSecret, body) }

// MetaObjectChannel maps a webhook "object" to a channel ("" = unsupported).
func MetaObjectChannel(object string) string {
	switch object {
	case "page", "":
		return Messenger
	case "instagram":
		return Instagram
	case "whatsapp_business_account":
		return WhatsApp
	}
	return ""
}

// AccountRef is one (channel, account id) a webhook body addresses; used to
// route a webhook to its tenant before the full parse.
type AccountRef struct {
	Channel   string `json:"channel"`
	AccountID string `json:"account_id"`
}

// MetaAccounts lists the distinct accounts a Meta webhook body addresses
// (entry ids for pages / IG accounts, metadata.phone_number_id for WhatsApp).
func MetaAccounts(body []byte) ([]AccountRef, error) {
	var w struct {
		Object string `json:"object"`
		Entry  []struct {
			ID      string `json:"id"`
			Changes []struct {
				Value struct {
					Metadata struct {
						PhoneNumberID string `json:"phone_number_id"`
					} `json:"metadata"`
				} `json:"value"`
			} `json:"changes"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, apperr.BadRequest("invalid_payload", "malformed webhook JSON")
	}
	ch := MetaObjectChannel(w.Object)
	if ch == "" {
		return nil, apperr.BadRequest("invalid_payload", "unsupported webhook object "+w.Object)
	}
	seen := map[AccountRef]bool{}
	var out []AccountRef
	add := func(id string) {
		r := AccountRef{Channel: ch, AccountID: id}
		if id != "" && !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	for _, e := range w.Entry {
		if ch == WhatsApp {
			for _, c := range e.Changes {
				add(c.Value.Metadata.PhoneNumberID)
			}
			continue
		}
		add(e.ID)
	}
	return out, nil
}

type metaWebhook struct {
	Object string      `json:"object"` // page | instagram | whatsapp_business_account
	Entry  []metaEntry `json:"entry"`
}

type metaEntry struct {
	ID        string          `json:"id"`
	Time      int64           `json:"time"`
	Messaging []metaMessaging `json:"messaging"`
	Changes   []metaChange    `json:"changes"`
}

type metaReferral struct {
	Ref            string `json:"ref"`
	Source         string `json:"source"`
	Type           string `json:"type"`
	AdID           string `json:"ad_id"`
	AdsContextData *struct {
		AdTitle string `json:"ad_title"`
		PostID  string `json:"post_id"`
	} `json:"ads_context_data"`
}

func (r *metaReferral) toReferral() *Referral {
	if r == nil {
		return nil
	}
	out := &Referral{Source: r.Source, Type: r.Type, AdID: r.AdID, Ref: r.Ref, CampaignID: campaignFromRef(r.Ref)}
	if r.AdsContextData != nil {
		out.Headline, out.PostID = r.AdsContextData.AdTitle, r.AdsContextData.PostID
	}
	return out
}

// campaignFromRef extracts a campaign id a merchant encoded in an m.me / ad
// ref parameter: "campaign_id=123", "campaign=123&x=y" or "cmp:123".
func campaignFromRef(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if strings.HasPrefix(ref, "cmp:") {
		return strings.TrimPrefix(ref, "cmp:")
	}
	if q, err := url.ParseQuery(ref); err == nil {
		for _, k := range []string{"campaign_id", "campaign", "utm_campaign"} {
			if v := strings.TrimSpace(q.Get(k)); v != "" {
				return v
			}
		}
	}
	return ""
}

type metaMessaging struct {
	Sender struct {
		ID string `json:"id"`
	} `json:"sender"`
	Recipient struct {
		ID string `json:"id"`
	} `json:"recipient"`
	Timestamp int64 `json:"timestamp"`
	Message   *struct {
		MID        string `json:"mid"`
		Text       string `json:"text"`
		IsEcho     bool   `json:"is_echo"`
		QuickReply *struct {
			Payload string `json:"payload"`
		} `json:"quick_reply"`
		Attachments []struct {
			Type    string `json:"type"`
			Payload struct {
				URL string `json:"url"`
			} `json:"payload"`
		} `json:"attachments"`
		Referral *metaReferral `json:"referral"`
	} `json:"message"`
	Postback *struct {
		MID      string        `json:"mid"`
		Title    string        `json:"title"`
		Payload  string        `json:"payload"`
		Referral *metaReferral `json:"referral"`
	} `json:"postback"`
	Referral *metaReferral `json:"referral"`
	Delivery *struct {
		MIDs      []string `json:"mids"`
		Watermark int64    `json:"watermark"`
	} `json:"delivery"`
	Read *struct {
		Watermark int64 `json:"watermark"`
	} `json:"read"`
}

type metaChange struct {
	Field string          `json:"field"`
	Value json.RawMessage `json:"value"`
}

type feedValue struct {
	Item      string `json:"item"` // comment
	Verb      string `json:"verb"` // add
	CommentID string `json:"comment_id"`
	PostID    string `json:"post_id"`
	Message   string `json:"message"`
	From      struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Username string `json:"username"`
	} `json:"from"`
	CreatedTime int64 `json:"created_time"`
	// Instagram comments
	ID    string `json:"id"`
	Text  string `json:"text"`
	Media struct {
		ID string `json:"id"`
	} `json:"media"`
}

type waMedia struct {
	ID       string `json:"id"`
	MimeType string `json:"mime_type"`
	Caption  string `json:"caption"`
	Voice    bool   `json:"voice"`
}

type waValue struct {
	Metadata struct {
		PhoneNumberID string `json:"phone_number_id"`
	} `json:"metadata"`
	Contacts []struct {
		WaID    string `json:"wa_id"`
		Profile struct {
			Name string `json:"name"`
		} `json:"profile"`
	} `json:"contacts"`
	Messages []struct {
		From      string `json:"from"`
		ID        string `json:"id"`
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Text      *struct {
			Body string `json:"body"`
		} `json:"text"`
		Button *struct {
			Payload string `json:"payload"`
			Text    string `json:"text"`
		} `json:"button"`
		Interactive *struct {
			ButtonReply *struct {
				ID    string `json:"id"`
				Title string `json:"title"`
			} `json:"button_reply"`
			ListReply *struct {
				ID    string `json:"id"`
				Title string `json:"title"`
			} `json:"list_reply"`
		} `json:"interactive"`
		Image    *waMedia `json:"image"`
		Audio    *waMedia `json:"audio"`
		Video    *waMedia `json:"video"`
		Document *waMedia `json:"document"`
		Sticker  *waMedia `json:"sticker"`
		Location *struct {
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
			Name      string  `json:"name"`
			Address   string  `json:"address"`
		} `json:"location"`
		Referral *struct {
			SourceURL  string `json:"source_url"`
			SourceID   string `json:"source_id"`
			SourceType string `json:"source_type"` // ad | post
			Headline   string `json:"headline"`
			CtwaClid   string `json:"ctwa_clid"`
		} `json:"referral"`
	} `json:"messages"`
	Statuses []struct {
		ID          string `json:"id"`
		Status      string `json:"status"` // sent | delivered | read | failed
		Timestamp   string `json:"timestamp"`
		RecipientID string `json:"recipient_id"`
		Errors      []struct {
			Code    int    `json:"code"`
			Title   string `json:"title"`
			Message string `json:"message"`
		} `json:"errors"`
	} `json:"statuses"`
}

func unixString(s string) time.Time {
	ts, _ := strconv.ParseInt(s, 10, 64)
	if ts == 0 {
		return time.Time{}
	}
	return time.Unix(ts, 0).UTC()
}

// ParseMetaWebhook normalises a Messenger / Instagram / WhatsApp Cloud API
// webhook body. Echoes of the page's own messages are skipped. Unknown
// fields and event kinds are ignored (Meta adds fields over time).
func ParseMetaWebhook(body []byte) ([]Inbound, error) {
	var w metaWebhook
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, apperr.BadRequest("invalid_payload", "malformed webhook JSON: "+err.Error())
	}
	ch := MetaObjectChannel(w.Object)
	if ch == "" {
		return nil, apperr.BadRequest("invalid_payload", "unsupported webhook object "+w.Object)
	}
	var out []Inbound
	for _, e := range w.Entry {
		for _, m := range e.Messaging {
			in := Inbound{Channel: ch, AccountID: e.ID, SenderID: m.Sender.ID, Timestamp: msTime(m.Timestamp)}
			if in.AccountID == "" {
				in.AccountID = m.Recipient.ID
			}
			switch {
			case m.Message != nil:
				if m.Message.IsEcho {
					continue
				}
				in.Kind, in.MessageID, in.Text = KindMessage, m.Message.MID, m.Message.Text
				if m.Message.QuickReply != nil {
					in.Payload = m.Message.QuickReply.Payload
				}
				for _, a := range m.Message.Attachments {
					in.Attachments = append(in.Attachments, Attachment{Type: normalizeAttachmentType(a.Type), URL: a.Payload.URL})
				}
				in.Referral = m.Message.Referral.toReferral()
				if in.Referral == nil {
					in.Referral = m.Referral.toReferral()
				}
			case m.Postback != nil:
				in.Kind, in.MessageID, in.Text, in.Payload = KindPostback, m.Postback.MID, m.Postback.Title, m.Postback.Payload
				in.Referral = m.Postback.Referral.toReferral()
			case m.Referral != nil:
				in.Kind, in.Referral = KindReferral, m.Referral.toReferral()
			case m.Delivery != nil:
				in.Kind, in.StatusIDs, in.Watermark = KindDelivery, m.Delivery.MIDs, msTime(m.Delivery.Watermark)
			case m.Read != nil:
				in.Kind, in.Watermark = KindRead, msTime(m.Read.Watermark)
			default:
				continue
			}
			out = append(out, in)
		}
		for _, c := range e.Changes {
			switch {
			case ch == WhatsApp && c.Field == "messages":
				items, err := parseWhatsAppValue(c.Value)
				if err != nil {
					return nil, err
				}
				out = append(out, items...)
			case c.Field == "feed" || c.Field == "comments" || c.Field == "live_comments":
				var v feedValue
				if err := json.Unmarshal(c.Value, &v); err != nil {
					return nil, apperr.BadRequest("invalid_payload", err.Error())
				}
				if c.Field == "feed" && (v.Item != "comment" || v.Verb != "add") {
					continue
				}
				in := Inbound{Kind: KindComment, Channel: ch, AccountID: e.ID, SenderID: v.From.ID, SenderName: v.From.Name,
					CommentID: v.CommentID, PostID: v.PostID, Text: v.Message, Field: c.Field, Timestamp: time.Unix(v.CreatedTime, 0).UTC()}
				if ch == Instagram {
					in.CommentID, in.PostID, in.Text = v.ID, v.Media.ID, v.Text
					if in.SenderName == "" {
						in.SenderName = v.From.Username
					}
				}
				if v.CreatedTime == 0 {
					in.Timestamp = msTime(e.Time)
				}
				if in.CommentID == "" || in.SenderID == "" || in.SenderID == e.ID { // the page's own comments
					continue
				}
				in.MessageID = "comment:" + in.CommentID
				in.Raw = c.Value
				out = append(out, in)
			}
		}
	}
	return out, nil
}

func parseWhatsAppValue(raw json.RawMessage) ([]Inbound, error) {
	var v waValue
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, apperr.BadRequest("invalid_payload", err.Error())
	}
	var out []Inbound
	names := map[string]string{}
	for _, ct := range v.Contacts {
		names[ct.WaID] = ct.Profile.Name
	}
	for _, m := range v.Messages {
		in := Inbound{Kind: KindMessage, Channel: WhatsApp, AccountID: v.Metadata.PhoneNumberID, SenderID: m.From,
			SenderName: names[m.From], MessageID: m.ID, Timestamp: unixString(m.Timestamp)}
		media := func(typ string, x *waMedia) {
			in.Attachments = append(in.Attachments, Attachment{Type: typ, ID: x.ID, MimeType: x.MimeType, Caption: x.Caption, Voice: x.Voice})
			in.Text = x.Caption
		}
		switch {
		case m.Text != nil:
			in.Text = m.Text.Body
		case m.Button != nil:
			in.Text, in.Payload = m.Button.Text, m.Button.Payload
		case m.Interactive != nil && m.Interactive.ButtonReply != nil:
			in.Text, in.Payload = m.Interactive.ButtonReply.Title, m.Interactive.ButtonReply.ID
		case m.Interactive != nil && m.Interactive.ListReply != nil:
			in.Text, in.Payload = m.Interactive.ListReply.Title, m.Interactive.ListReply.ID
		case m.Image != nil:
			media("image", m.Image)
		case m.Audio != nil:
			media("audio", m.Audio)
		case m.Video != nil:
			media("video", m.Video)
		case m.Document != nil:
			media("file", m.Document)
		case m.Sticker != nil:
			media("sticker", m.Sticker)
		case m.Location != nil:
			in.Attachments = []Attachment{{Type: "location"}}
			in.Text = strings.TrimSpace(strings.Join([]string{m.Location.Name, m.Location.Address}, " "))
		default:
			in.Attachments = []Attachment{{Type: normalizeAttachmentType(m.Type)}}
		}
		if r := m.Referral; r != nil {
			ref := &Referral{Source: r.SourceType, Type: r.SourceType, SourceURL: r.SourceURL, Headline: r.Headline, CtwaClid: r.CtwaClid}
			if r.SourceType == "ad" {
				ref.AdID = r.SourceID
			} else {
				ref.PostID = r.SourceID
			}
			in.Referral = ref
		}
		out = append(out, in)
	}
	for _, st := range v.Statuses {
		in := Inbound{Channel: WhatsApp, AccountID: v.Metadata.PhoneNumberID, SenderID: st.RecipientID,
			StatusIDs: []string{st.ID}, Timestamp: unixString(st.Timestamp)}
		switch st.Status {
		case "delivered":
			in.Kind = KindDelivery
		case "read":
			in.Kind = KindRead
		case "failed":
			in.Kind = KindFailed
			var reasons []string
			for _, e := range st.Errors {
				reasons = append(reasons, strings.TrimSpace(strconv.Itoa(e.Code)+" "+firstNonEmpty(e.Message, e.Title)))
			}
			in.Error = strings.Join(reasons, "; ")
		default: // "sent" adds nothing over our own send acknowledgement
			continue
		}
		out = append(out, in)
	}
	return out, nil
}

func normalizeAttachmentType(t string) string {
	switch strings.ToLower(t) {
	case "image", "photo":
		return "image"
	case "audio", "voice":
		return "audio"
	case "video":
		return "video"
	case "sticker":
		return "sticker"
	case "location":
		return "location"
	case "", "unsupported", "unknown":
		return "file"
	}
	return "file"
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func msTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
