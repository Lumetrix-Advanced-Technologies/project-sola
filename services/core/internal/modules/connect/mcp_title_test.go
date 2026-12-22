package connect

import (
	"encoding/json"
	"net/http"
	"testing"
)

// BUG-1142 (D-1081): serverInfo.title is display text AI clients show, so it is the brand's spelling; serverInfo.name is
// the identifier clients key on and stays lower-case, as does the modern _meta server identity.
func TestInitializeServerInfoCasing(t *testing.T) {
	s := &mcpSession{}
	status, resp := s.initialize(rpcRequest{Method: "initialize", Params: json.RawMessage(`{"protocolVersion":"2025-06-18"}`)})
	if status != http.StatusOK || resp.Error != nil {
		t.Fatalf("initialize: %d %+v", status, resp.Error)
	}
	result, _ := resp.Result.(map[string]any)
	info, _ := result["serverInfo"].(map[string]any)
	if info["title"] != "Owletly" {
		t.Errorf("serverInfo.title = %q, want the displayed brand \"Owletly\"", info["title"])
	}
	if info["name"] != "owletly" || info["version"] != mcpServerVersion {
		t.Errorf("serverInfo name/version changed: %+v (name is an identifier and stays lower-case)", info)
	}
	// The wire form, as a client sees it.
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Result struct {
			ServerInfo struct {
				Name  string `json:"name"`
				Title string `json:"title"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Result.ServerInfo.Title != "Owletly" || wire.Result.ServerInfo.Name != "owletly" {
		t.Errorf("wire serverInfo %+v", wire.Result.ServerInfo)
	}
	// Modern results' _meta identity carries only the identifier, no title.
	s.modern = true
	modern, _ := s.ok(map[string]any{}).Result.(map[string]any)
	meta, _ := modern["_meta"].(map[string]any)
	id, _ := meta[metaServerInfo].(map[string]any)
	if id["name"] != "owletly" || id["title"] != nil {
		t.Errorf("_meta server identity %+v", id)
	}
}
