package closer

import (
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func TestPrivateReplyRule(t *testing.T) {
	now := time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)
	recent, old := now.Add(-6*24*time.Hour), now.Add(-7*24*time.Hour-time.Minute)
	must.NoErr(t, PrivateReplyRule(false, &recent, now))
	must.NoErr(t, PrivateReplyRule(false, nil, now), "unknown comment time")
	if err := PrivateReplyRule(true, &recent, now); !apperr.HasCode(err, CodePrivateReplyUsed) {
		t.Fatalf("second reply: %v", err)
	}
	if err := PrivateReplyRule(false, &old, now); !apperr.HasCode(err, CodePrivateReplyExpired) {
		t.Fatalf("after 7 days: %v", err)
	}
}

func TestMetaPickPagesAndSubscriptionState(t *testing.T) {
	ig := &channel.MetaInstagram{ID: "1784", Username: "shop"}
	pages := []channel.MetaPage{{ID: "111", Name: "B shop", Tasks: []string{"MESSAGING"}, Instagram: ig},
		{ID: "222", Name: "A shop", Tasks: []string{"ANALYZE"}}}
	if _, err := pickPages(pages, nil, nil, true); !apperr.HasCode(err, channel.CodeMetaDenied) {
		t.Fatalf("a page without the messaging task must be refused: %v", err)
	}
	got, err := pickPages(pages, []string{"111"}, nil, true)
	if err != nil || len(got) != 1 || got[0].Instagram == nil {
		t.Fatalf("pick %+v %v", got, err)
	}
	if got, _ = pickPages(pages, []string{"111"}, nil, false); got[0].Instagram != nil {
		t.Fatal("Instagram kept without instagram_manage_messages")
	}
	if _, err := pickPages(pages, []string{"333"}, nil, true); !apperr.HasCode(err, channel.CodeMetaBadAsset) {
		t.Fatalf("page not granted: %v", err)
	}
	if _, err := pickPages(pages, []string{"111"}, []string{"9999"}, true); !apperr.HasCode(err, channel.CodeMetaBadAsset) {
		t.Fatalf("instagram not linked: %v", err)
	}
	if _, err := pickPages(nil, nil, nil, true); !apperr.HasCode(err, channel.CodeMetaBadAsset) {
		t.Fatalf("no pages: %v", err)
	}
	if subscriptionState(nil) != SubUnsubscribed || subscriptionState([]string{}) != SubUnsubscribed ||
		subscriptionState([]string{"messages"}) != SubPartial || subscriptionState(channel.PageWebhookFields) != SubSubscribed {
		t.Fatal("subscription states")
	}
	for raw, ok := range map[string]bool{"": true, "https://app.owletly.com/apps": true, "http://localhost:5173/apps": true,
		"javascript:alert(1)": false, "https://user:pw@evil.example/": false, "/apps": false} {
		if validReturnURL(raw) != ok {
			t.Errorf("validReturnURL(%q) != %v", raw, ok)
		}
	}
	info := channel.MetaTokenInfo{Scopes: []string{"pages_show_list"}}
	if miss := missingScopes(info, metaFacebookScopes); len(miss) != 2 {
		t.Fatalf("missing %v", miss)
	}
	if miss := missingScopes(channel.MetaTokenInfo{}, metaFacebookScopes); miss != nil {
		t.Fatal("unreported scopes are not missing")
	}
	if metaStateHash("a") == metaCodeHash("a") || len(metaStateHash("a")) != 64 {
		t.Fatal("hash domains")
	}
}
