package closer

import (
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/channel"
)

// BUG-1044: the inbox photo proxy fetches only a WhatsApp media id or a URL on Meta's media CDN (the console CSP's
// img-src hosts), never a host a sender chose.
func TestPhotoProxyFetchesOnlyMetaMedia(t *testing.T) {
	for _, c := range []struct {
		ch   string
		a    Attachment
		want bool
	}{
		{channel.WhatsApp, Attachment{Type: "image", ID: "1234567890"}, true},
		{channel.Messenger, Attachment{Type: "image", ID: "1234567890"}, false}, // a Messenger id is not fetchable
		{channel.Messenger, Attachment{Type: "image", URL: "https://scontent.xx.fbcdn.net/v/t1/p.jpg?oh=1"}, true},
		{channel.Messenger, Attachment{Type: "image", URL: "https://cdn.fbsbx.com/v/t59/p.png"}, true},
		{channel.Instagram, Attachment{Type: "image", URL: "https://scontent.cdninstagram.com/v/p.jpg"}, true},
		{channel.Instagram, Attachment{Type: "image", URL: "https://SCONTENT.CDNINSTAGRAM.COM/v/p.jpg"}, true},
		{channel.Messenger, Attachment{Type: "image", URL: "http://scontent.xx.fbcdn.net/p.jpg"}, false},     // not https
		{channel.Messenger, Attachment{Type: "image", URL: "https://fbcdn.net/p.jpg"}, false},                // the bare domain is not in the CSP
		{channel.Messenger, Attachment{Type: "image", URL: "https://fbcdn.net.evil.example/p.jpg"}, false},   // a look-alike
		{channel.Messenger, Attachment{Type: "image", URL: "https://evil.example/?u=x.fbcdn.net"}, false},    // the host decides
		{channel.Messenger, Attachment{Type: "image", URL: "https://a.fbcdn.net@evil.example/p.jpg"}, false}, // userinfo trick
		{channel.Messenger, Attachment{Type: "image", URL: "https://a.fbcdn.net:8443/p.jpg"}, false},
		{channel.WhatsApp, Attachment{Type: "image", URL: "https://shop.example/hoodie.jpg"}, false}, // a merchant's own host
		{channel.Messenger, Attachment{Type: "image"}, false},
	} {
		if got := proxiable(c.ch, c.a); got != c.want {
			t.Errorf("proxiable(%s, %+v) = %v, want %v", c.ch, c.a, got, c.want)
		}
	}
}
