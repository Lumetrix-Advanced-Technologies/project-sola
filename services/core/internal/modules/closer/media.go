package closer

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// The inbox shows a customer's photo the console cannot load itself (BUG-1044): a WhatsApp photo carries a media id
// only (its bytes need the account's access token), and the console's CSP allows images from Meta's media CDN by name
// only. GET /v1/closer/messages/{id}/attachments/{n} serves such a photo from the conversation's channel provider
// (channel.MediaFetcher), tenant-scoped and read-only. It never fetches a URL a merchant or customer typed: only a
// WhatsApp media id, or a URL on Meta's media CDN, is fetched, so the endpoint cannot be pointed at another host (no
// SSRF). Images on other hosts stay a link chip in the inbox.

// maxProxiedImageBytes caps a photo served through the proxy (WhatsApp images are at most 5 MB).
const maxProxiedImageBytes = 10 << 20

// mediaFetchTimeout bounds the provider call (the voice-note fetch uses the same, agent_decide.go transcribe).
const mediaFetchTimeout = 15 * time.Second

// metaMediaHostSuffixes are Meta's media CDNs, where Messenger and Instagram attachment URLs live: the hosts the
// console's CSP img-src names (apps/console/src/csp.ts META_MEDIA_SOURCES, subdomains only).
var metaMediaHostSuffixes = []string{".fbcdn.net", ".fbsbx.com", ".cdninstagram.com"}

// proxiedImageTypes are the raster formats served, read from the bytes (http.DetectContentType), never from the
// provider's or the sender's word: an SVG (script), HTML or anything else is not served as a photo.
var proxiedImageTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true, "image/bmp": true}

// errMediaUnavailable answers a photo the proxy does not serve: not an image, on another host, gone at the provider.
func errMediaUnavailable(msg string) error {
	return &apperr.Error{Kind: apperr.KindNotFound, Code: "media_unavailable", Message: msg}
}

// metaMediaURL reports whether raw is an https URL on Meta's media CDN.
func metaMediaURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, s := range metaMediaHostSuffixes {
		if strings.HasSuffix(host, s) && len(host) > len(s) {
			return true
		}
	}
	return false
}

// proxiable reports whether the proxy may fetch attachment a of a conversation on channel ch: a WhatsApp media id
// (resolved by the WhatsApp adapter with the account's token) or a URL on Meta's media CDN.
func proxiable(ch string, a Attachment) bool {
	if a.ID != "" && ch == channel.WhatsApp {
		return true
	}
	return a.URL != "" && metaMediaURL(a.URL)
}

// AttachmentImage returns the n-th attachment (0-based) of message messageID as a photo: its bytes from the
// conversation's channel provider and their sniffed image type. 404 not_found for a message of another workspace or
// an attachment that does not exist; 404 media_unavailable for one that is not a photo, is on another host, or the
// provider no longer has; 422 media_too_large above 10 MB; 503 channel_unavailable while the provider cannot be
// reached.
func (s *service) AttachmentImage(ctx context.Context, tenantID, messageID uuid.UUID, n int) (channel.Media, error) {
	var msg Message
	var conv Conversation
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if msg, err = s.st.getMessage(ctx, tx, messageID); err != nil {
			return err
		}
		conv, err = s.st.getConversation(ctx, tx, msg.ConversationID, false)
		return err
	})
	if err != nil {
		return channel.Media{}, err
	}
	if n < 0 || n >= len(msg.Attachments) {
		return channel.Media{}, apperr.NotFound("attachment", n)
	}
	a := msg.Attachments[n]
	if a.Type != "image" {
		return channel.Media{}, errMediaUnavailable("only photos are shown through Owletly")
	}
	if !proxiable(conv.Channel, a) {
		return channel.Media{}, errMediaUnavailable("this photo is not on the channel's own media service; open its link instead")
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return channel.Media{}, err
	}
	prov, _, err := s.accountProvider(ctx, tenantID, cfg, conv.Channel, conv.AccountID, conv.Sandbox)
	if err != nil {
		return channel.Media{}, err
	}
	mf, ok := prov.(channel.MediaFetcher)
	if !ok {
		return channel.Media{}, errMediaUnavailable("the channel cannot download media")
	}
	mctx, cancel := context.WithTimeout(ctx, mediaFetchTimeout)
	defer cancel()
	media, err := mf.FetchMedia(mctx, channel.Attachment{Type: a.Type, URL: a.URL, ID: a.ID, MimeType: a.MimeType})
	if err != nil {
		if errors.Is(err, ikit.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) {
			return channel.Media{}, apperr.Unavailable("channel_unavailable", conv.Channel+" did not answer; try again shortly").Wrap(err)
		}
		if apperr.HasCode(err, "media_too_large") {
			return channel.Media{}, err
		}
		s.d.Log.Info("closer: inbox photo fetch failed", "message", messageID, "attachment", n, "channel", conv.Channel, "err", err)
		return channel.Media{}, errMediaUnavailable(conv.Channel + " no longer has this photo")
	}
	if len(media.Data) > maxProxiedImageBytes {
		return channel.Media{}, apperr.Unprocessable("media_too_large", "the photo is larger than 10 MB")
	}
	ct := http.DetectContentType(media.Data)
	if !proxiedImageTypes[ct] {
		return channel.Media{}, errMediaUnavailable("the attachment is not a photo")
	}
	return channel.Media{Data: media.Data, ContentType: ct}, nil
}
