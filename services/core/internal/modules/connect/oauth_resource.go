package connect

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// The MCP server as an OAuth 2.1 protected resource (founders' NEW-27, alpha-plan P2q; MCP authorization
// specification 2026-07-28, "Authorization Server Discovery"): RFC 9728 metadata at the path-inserted well-known URI
// of /mcp and at the root, and a WWW-Authenticate challenge carrying resource_metadata and the scopes on every 401 /
// 403. The authorization server itself is identity's (oauth*.go) on the same origin; its access tokens
// (owletly_at_…) are accepted next to owletly_sk_ API keys and resolved through the same identity port, so scopes,
// the key's roles narrowed to its creator's, kill switches, rate limits, usage and audit apply unchanged.

// mcpScopes are the scopes the MCP server knows (PRM scopes_supported; the 401 challenge asks for both, and the
// owner can untick writing on the consent screen).
var mcpScopes = []string{"mcp:read", "mcp:write"}

// apiBase is the public origin of the API (no trailing slash).
func (op *openPlatform) apiBase() string { return strings.TrimRight(op.d.Config.APIBaseURL(), "/") }

// resourceMetadataURL is the RFC 9728 metadata of /mcp (the path-inserted form clients try first).
func (op *openPlatform) resourceMetadataURL() string {
	return op.apiBase() + "/.well-known/oauth-protected-resource/mcp"
}

// bearerChallenge is the WWW-Authenticate value of a 401 (errCode "" when no credential was sent, RFC 6750 §3.1) or
// a 403 insufficient_scope (scope = what the operation needs).
func (op *openPlatform) bearerChallenge(errCode, scope string) string {
	parts := []string{`Bearer realm="owletly"`}
	if errCode != "" {
		parts = append(parts, fmt.Sprintf(`error=%q`, errCode))
	}
	parts = append(parts, fmt.Sprintf(`resource_metadata=%q`, op.resourceMetadataURL()), fmt.Sprintf(`scope=%q`, scope))
	return strings.Join(parts, ", ")
}

// serveResourceMetadata answers RFC 9728 protected resource metadata for the MCP server.
func (op *openPlatform) serveResourceMetadata(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "MCP-Protocol-Version")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	base := op.apiBase()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	if w.Header().Get("Access-Control-Allow-Origin") == "" {
		w.Header().Set("Access-Control-Allow-Origin", "*") // public, never credentialed
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"resource":                 base + "/mcp",
		"authorization_servers":    []string{base},
		"scopes_supported":         mcpScopes,
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "Owletly",
		"resource_documentation":   "https://owletly.com/docs/ai-assistants",
	})
}
