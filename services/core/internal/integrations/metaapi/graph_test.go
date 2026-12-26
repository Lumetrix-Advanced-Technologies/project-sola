package metaapi

import (
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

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

func TestEndpoint(t *testing.T) {
	for _, tc := range []struct {
		base, override, version, wantBase, wantVersion string
	}{
		{"", "", "", DefaultBase, "v21.0"},
		{" https://graph.example.test/ ", "", " v22.0 ", "https://graph.example.test", "v22.0"},
		{"https://graph.example.test", "http://127.0.0.1:9/", "", "http://127.0.0.1:9", "v21.0"}, // the override wins
	} {
		base, version, err := Endpoint("meta ads", tc.base, tc.override, tc.version, "v21.0", "v21.0")
		if err != nil || base != tc.wantBase || version != tc.wantVersion {
			t.Errorf("Endpoint(%q, %q, %q) = %q, %q, %v", tc.base, tc.override, tc.version, base, version, err)
		}
	}
	for _, tc := range []struct{ base, override, version, want string }{
		{"http://graph.example.test", "", "", "integration meta ads is not configured: graph_api_base must be an https URL"},
		{"", "ftp://127.0.0.1", "", "integration meta ads is not configured: graph_api_base must be an https URL"},
		{"", "", "21.0", "integration meta ads is not configured: graph_api_version must look like v26.0"},
	} {
		_, _, err := Endpoint("meta ads", tc.base, tc.override, tc.version, "v21.0", "v26.0")
		if !apperr.HasCode(err, "integration_not_configured") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Endpoint(%q, %q, %q): %v, want %q", tc.base, tc.override, tc.version, err, tc.want)
		}
	}
}
