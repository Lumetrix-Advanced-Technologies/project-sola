package metaapi

import "testing"

func TestGraphErrorDetail(t *testing.T) {
	e := DecodeGraphError([]byte(`{"error":{"message":" Invalid token ","type":"OAuthException","code":190,"error_subcode":463,"error_user_msg":"Sign in again","fbtrace_id":"AbC"}}`))
	if e.Code != 190 || e.ErrorSubcode != 463 || e.UserMsg != "Sign in again" || e.Type != "OAuthException" {
		t.Fatalf("decoded %+v", e)
	}
	if got := e.Detail("meta ads", 400); got != "meta ads: Invalid token (code 190/463, trace AbC)" {
		t.Fatalf("detail %q", got)
	}
	if got := DecodeGraphError([]byte("<html>")).Detail("messenger", 502); got != "messenger: Bad Gateway (code 0)" {
		t.Fatalf("no envelope: %q", got)
	}
}

func TestValidGraphVersionAndBase(t *testing.T) {
	for v, ok := range map[string]bool{"v21.0": true, "v9.0": true, "21.0": false, "v21": false, "": false} {
		if ValidGraphVersion(v) != ok {
			t.Errorf("ValidGraphVersion(%q) != %v", v, ok)
		}
	}
	for base, ok := range map[string]bool{"https://graph.facebook.com": true, "http://127.0.0.1:9": true, "http://localhost:8": true,
		"http://evil.example": false, "https://u:p@graph.facebook.com": false, "https://graph.facebook.com?x=1": false, "": false} {
		if ValidGraphBase(base) != ok {
			t.Errorf("ValidGraphBase(%q) != %v", base, ok)
		}
	}
}
