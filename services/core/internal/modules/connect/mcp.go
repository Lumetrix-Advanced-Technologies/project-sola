package connect

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// The MCP server at /mcp (Model Context Protocol, Streamable HTTP transport), so the owner's own AI assistant (Claude,
// ChatGPT, any MCP client) can run the shop through owletly with a scoped API key.
//
// Dual-era (https://modelcontextprotocol.io/specification/2026-07-28/basic/versioning):
//   - modern 2026-07-28 (pinned): stateless; every request carries _meta io.modelcontextprotocol/protocolVersion and
//     clientCapabilities, mirrored in the MCP-Protocol-Version, Mcp-Method and Mcp-Name headers (validated:
//     -32020 HeaderMismatch); server/discover, tools/list, tools/call; results carry resultType "complete".
//   - legacy 2025-11-25 / 2025-06-18 / 2025-03-26: the initialize handshake (no session is minted: the server is
//     stateless), notifications/initialized, ping, tools/list, tools/call.
//
// POST only (GET / DELETE answer 405: no standalone SSE stream, no sessions); answers are application/json. Auth:
// "Authorization: Bearer owletly_sk_…" with scope mcp:read (read tools) or mcp:write (write tools); a present Origin
// header must be an allowed console origin (DNS-rebinding guard). Per-key rate limit (setting mcp_rate_per_minute).

// Protocol versions.
const (
	MCPProtocolVersion       = "2026-07-28" // modern, pinned
	MCPLegacyProtocolVersion = "2025-11-25" // newest initialize-era revision
	mcpServerName            = "owletly"
	mcpServerTitle           = "Owletly" // serverInfo.title, what an AI client displays (D-1081)
	mcpServerVersion         = "1.0.0"
	mcpMaxBody               = 1 << 20
)

var mcpLegacyVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

func mcpSupportedVersions() []string {
	return append([]string{MCPProtocolVersion}, mcpLegacyVersions...)
}

// _meta keys (io.modelcontextprotocol/ is reserved for MCP).
const (
	metaProtocolVersion = "io.modelcontextprotocol/protocolVersion"
	metaClientCaps      = "io.modelcontextprotocol/clientCapabilities"
	metaServerInfo      = "io.modelcontextprotocol/serverInfo"
)

// JSON-RPC error codes: standard, MCP-defined, and owletly's own (outside the reserved -32768..-32000 range, as the
// MCP specification asks for application errors).
const (
	rpcParseError         = -32700
	rpcInvalidRequest     = -32600
	rpcMethodNotFound     = -32601
	rpcInvalidParams      = -32602
	rpcInternalError      = -32603
	rpcHeaderMismatch     = -32020
	rpcUnsupportedVersion = -32022
	rpcUnauthorized       = -31001
	rpcForbidden          = -31003
	rpcRateLimited        = -31029
	rpcUnavailable        = -31503
)

const mcpInstructions = "Owletly is the shop owner's back office: orders, stock, prices, the customer inbox " +
	"(Messenger, Instagram, WhatsApp), connected sales channels (Shopify, Daraz, Amazon, WooCommerce...) and payouts. " +
	"Money is in integer minor units (100 = 1.00) with an ISO currency; quantities are decimal strings. Read tools never " +
	"change anything. Write tools act as the owner's API key, follow every Owletly rule (stock reservations, the 24-hour " +
	"messaging window, kill switches) and are audited: confirm with the user before calling them, and pass a fresh " +
	"idempotency_key per intended action so a retry never doubles it. Customer phone numbers and street addresses are " +
	"never returned (only masked)."

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// apiKeyScopesFunc is identity's API-key resolution for surfaces outside the REST router (identity scopes.go,
// APIKeyScopesFunc): an unnamed function type, so this declaration is the identical port type without importing
// identity. mcpKeyAuthenticator is the same method asserted on an undecorated httpx.Authenticator port.
type apiKeyScopesFunc = func(ctx context.Context, secret string) (httpx.Principal, []string, rbac.Set, error)

// mcpKeyAuthenticator: see apiKeyScopesFunc.
type mcpKeyAuthenticator interface {
	AuthenticateAPIKeyScopes(ctx context.Context, secret string) (httpx.Principal, []string, rbac.Set, error)
}

// mcpSession is everything one MCP request knows about its caller.
type mcpSession struct {
	op        *openPlatform
	r         *http.Request
	tid       uuid.UUID
	key       httpx.Principal // the key's REST principal (audit actor)
	scopes    []string
	perms     rbac.Set // the key's role permissions ∩ its creator's (identity)
	modern    bool
	version   string
	requestID string
	calls     int
	cfg       openSettings
}

func (s *mcpSession) hasScope(sc string) bool {
	if slices.Contains(s.scopes, sc) {
		return true
	}
	return sc == "mcp:read" && slices.Contains(s.scopes, "mcp:write")
}

func writeRPC(w http.ResponseWriter, status int, resp rpcResponse) {
	resp.JSONRPC = "2.0"
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

func rpcFail(w http.ResponseWriter, status int, id json.RawMessage, code int, msg string, data any) {
	writeRPC(w, status, rpcResponse{ID: id, Error: &rpcError{Code: code, Message: msg, Data: data}})
}

// originAllowed: a request without Origin (desktop / CLI clients) passes; a browser origin must be one the console
// is served from (OWLETLY_CORS_ORIGINS).
func (op *openPlatform) originAllowed(origin string) bool {
	if origin == "" {
		return true
	}
	origin = strings.TrimRight(origin, "/")
	for _, o := range op.d.Config.CORSOrigins {
		o = strings.TrimRight(strings.TrimSpace(o), "/")
		if o == "*" || strings.EqualFold(o, origin) {
			return true
		}
	}
	return false
}

func (op *openPlatform) serveMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		rpcFail(w, http.StatusMethodNotAllowed, nil, rpcInvalidRequest, "POST JSON-RPC messages to this endpoint (no GET stream, no sessions)", nil)
		return
	}
	if !op.originAllowed(r.Header.Get("Origin")) {
		rpcFail(w, http.StatusForbidden, nil, rpcForbidden, "origin not allowed", nil)
		return
	}
	if secs, ok := op.ipAllowed(r); !ok { // before the key is even looked at: guessing and floods
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		rpcFail(w, http.StatusTooManyRequests, nil, rpcRateLimited, "rate limited: too many MCP requests from this address", map[string]any{"retry_after": secs})
		return
	}
	sess, status, rerr := op.authenticateMCP(r)
	if rerr != nil {
		op.recordMCPUsage(r.Context(), sess, mcpOutcome{refused: status == http.StatusForbidden, limited: status == http.StatusTooManyRequests,
			failed: status != http.StatusForbidden && status != http.StatusTooManyRequests})
		if status == http.StatusUnauthorized { // RFC 9728 §5.1: where to find the authorization server (P2q)
			errCode := "invalid_token"
			if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
				errCode = "" // no credential sent: a plain challenge (RFC 6750 §3.1)
			}
			w.Header().Set("WWW-Authenticate", op.bearerChallenge(errCode, strings.Join(mcpScopes, " ")))
		}
		if status == http.StatusForbidden && rerr.Code == rpcForbidden {
			if d, ok := rerr.Data.(map[string]any); ok && d["required_scope"] != nil {
				w.Header().Set("WWW-Authenticate", op.bearerChallenge("insufficient_scope", fmt.Sprint(d["required_scope"])))
			}
		}
		if status == http.StatusTooManyRequests {
			if d, ok := rerr.Data.(map[string]any); ok {
				w.Header().Set("Retry-After", fmt.Sprint(d["retry_after"]))
			}
		}
		writeRPC(w, status, rpcResponse{Error: rerr})
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, mcpMaxBody+1))
	if err != nil || len(raw) > mcpMaxBody {
		rpcFail(w, http.StatusRequestEntityTooLarge, nil, rpcInvalidRequest, "the request body exceeds 1 MiB", nil)
		return
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '[' {
		rpcFail(w, http.StatusBadRequest, nil, rpcInvalidRequest, "JSON-RPC batches are not supported: send one message per POST", nil)
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		rpcFail(w, http.StatusBadRequest, nil, rpcParseError, "parse error: the body is not a JSON-RPC message", nil)
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		rpcFail(w, http.StatusBadRequest, req.ID, rpcInvalidRequest, `invalid request: "jsonrpc" must be "2.0" and "method" is required`, nil)
		return
	}
	if len(req.ID) == 0 { // a notification (notifications/initialized, notifications/cancelled): accepted, nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if string(req.ID) == "null" || !(req.ID[0] == '"' || req.ID[0] == '-' || (req.ID[0] >= '0' && req.ID[0] <= '9')) {
		rpcFail(w, http.StatusBadRequest, nil, rpcInvalidRequest, "invalid request: id must be a string or an integer", nil)
		return
	}
	status, resp := sess.handle(req)
	resp.ID = req.ID
	op.recordMCPUsage(r.Context(), sess, outcomeOf(req.Method, status, resp))
	if status == http.StatusForbidden && resp.Error != nil { // a write tool with a look-only key or token: step-up
		if d, ok := resp.Error.Data.(map[string]any); ok && d["required_scope"] != nil {
			w.Header().Set("WWW-Authenticate", op.bearerChallenge("insufficient_scope", fmt.Sprint(d["required_scope"])))
		}
	}
	writeRPC(w, status, resp)
}

// authenticateMCP resolves the key, the tenant's switches, the rate limit and the base scope.
func (op *openPlatform) authenticateMCP(r *http.Request) (*mcpSession, int, *rpcError) {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	cred := ""
	if len(authz) > 7 && strings.EqualFold(authz[:7], "bearer ") {
		cred = strings.TrimSpace(authz[7:])
	}
	if !auth.IsAPIKey(cred) && !auth.IsOAuthAccessToken(cred) {
		return nil, http.StatusUnauthorized, &rpcError{Code: rpcUnauthorized, Message: "sign in to Owletly (OAuth: see the WWW-Authenticate header's resource_metadata) or send Authorization: Bearer owletly_sk_... (an Owletly API key with the mcp:read or mcp:write scope)"}
	}
	resolve, perr := ports.Get[apiKeyScopesFunc](op.d.Ports)
	if perr != nil { // fall back to the authenticator port itself when nothing decorates it
		authn, aerr := ports.Get[httpx.Authenticator](op.d.Ports)
		ka, isKA := authn.(mcpKeyAuthenticator)
		if aerr != nil || !isKA {
			return nil, http.StatusServiceUnavailable, &rpcError{Code: rpcUnavailable, Message: "API-key authentication is not available"}
		}
		resolve = ka.AuthenticateAPIKeyScopes
	}
	ctx := r.Context()
	p, scopes, perms, err := resolve(ctx, cred)
	if err != nil {
		ae := apperr.From(err)
		if ae.Status() == http.StatusUnauthorized || ae.Status() == http.StatusForbidden {
			return nil, http.StatusUnauthorized, &rpcError{Code: rpcUnauthorized, Message: ae.Message}
		}
		httpx.Log(ctx).Error("mcp: authenticate", "err", err)
		return nil, http.StatusInternalServerError, &rpcError{Code: rpcInternalError, Message: "internal error"}
	}
	tid := p.TenantID
	sess := &mcpSession{op: op, r: r, tid: tid, key: p, scopes: scopes, perms: perms, requestID: httpx.RequestID(ctx)}
	// from here on the key is known: refusals are counted in the workspace's MCP usage (the session is returned too)
	if !sess.hasScope("mcp:read") {
		return sess, http.StatusForbidden, &rpcError{Code: rpcForbidden, Message: "this API key has no MCP scope: create a key with mcp:read (or mcp:write)",
			Data: map[string]any{"required_scope": "mcp:read"}}
	}
	if err := op.d.RefuseIfKilled(ctx, tid); err != nil {
		return nil, http.StatusServiceUnavailable, &rpcError{Code: rpcUnavailable, Message: apperr.From(err).Message}
	}
	if !op.d.Flags.Enabled(ctx, tid, FlagOpenMCP) {
		return sess, http.StatusForbidden, &rpcError{Code: rpcForbidden, Message: "the MCP server is switched off for this workspace (mcp_disabled)"}
	}
	if sess.cfg, err = op.s.openSettings(ctx, tid); err != nil {
		return nil, http.StatusInternalServerError, &rpcError{Code: rpcInternalError, Message: "internal error"}
	}
	rate := cache.PerMinute(sess.cfg.OpenPlatform.MCPRatePerMinute)
	if d, err := cache.RateLimit(ctx, op.d.Cache, "rl:mcp:"+p.APIKeyID.String(), rate); err == nil && !d.Allowed {
		secs := max(int(d.RetryAfter.Round(time.Second)/time.Second), 1)
		return sess, http.StatusTooManyRequests, &rpcError{Code: rpcRateLimited, Message: fmt.Sprintf("rate limited: at most %d MCP requests per minute for this key", rate.Limit),
			Data: map[string]any{"retry_after": secs}}
	}
	return sess, 0, nil
}

// ipAllowed is the pre-authentication limit per client address (global setting mcp_ip_rate_per_minute): it runs
// before the API key is resolved, so guessing keys or flooding /mcp costs no database work. It answers the seconds
// to wait when refused. A cache failure lets the request through (the per-key limit still applies).
func (op *openPlatform) ipAllowed(r *http.Request) (int, bool) {
	ctx := r.Context()
	gcfg, err := op.s.openSettings(ctx, uuid.Nil)
	if err != nil {
		return 0, true
	}
	ip := httpx.ClientIP(ctx)
	if ip == "" {
		ip = "unknown"
	}
	d, err := cache.RateLimit(ctx, op.d.Cache, "rl:mcp:ip:"+ip, cache.PerMinute(gcfg.OpenPlatform.MCPIPRatePerMinute))
	if err != nil || d.Allowed {
		return 0, true
	}
	return max(int(d.RetryAfter.Round(time.Second)/time.Second), 1), false
}

// mcpOutcome classifies one MCP request for the usage counters (connect.mcp_usage, ops health).
type mcpOutcome struct {
	toolCall, failed, refused, limited bool
}

func outcomeOf(method string, status int, resp rpcResponse) mcpOutcome {
	o := mcpOutcome{toolCall: method == "tools/call"}
	switch {
	case status == http.StatusForbidden:
		o.refused = true
	case status == http.StatusTooManyRequests:
		o.limited = true
	case resp.Error != nil:
		o.failed = true
	default:
		if m, ok := resp.Result.(map[string]any); ok && m["isError"] == true {
			o.failed = true
		}
	}
	return o
}

const mcpUsageRetention = 30 * 24 * time.Hour

// recordMCPUsage adds one request to the workspace's hourly counters per key. Best effort: a failure is logged and
// never fails the MCP request.
func (op *openPlatform) recordMCPUsage(ctx context.Context, sess *mcpSession, o mcpOutcome) {
	if sess == nil || sess.key.APIKeyID == nil || sess.tid == uuid.Nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	now := op.s.now()
	b := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	err := op.d.DB.InTenantTx(ctx, sess.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO connect.mcp_usage (tenant_id, api_key_id, hour, requests, tool_calls, errors, refused, rate_limited, last_call_at)
			VALUES ($1,$2,$3,1,$4,$5,$6,$7,$8)
			ON CONFLICT (tenant_id, api_key_id, hour) DO UPDATE SET requests=connect.mcp_usage.requests+1,
			  tool_calls=connect.mcp_usage.tool_calls+EXCLUDED.tool_calls, errors=connect.mcp_usage.errors+EXCLUDED.errors,
			  refused=connect.mcp_usage.refused+EXCLUDED.refused, rate_limited=connect.mcp_usage.rate_limited+EXCLUDED.rate_limited,
			  last_call_at=greatest(connect.mcp_usage.last_call_at, EXCLUDED.last_call_at)`,
			sess.tid, *sess.key.APIKeyID, now.Truncate(time.Hour), b(o.toolCall), b(o.failed), b(o.refused), b(o.limited), now)
		return err
	})
	if err != nil {
		op.d.Log.Warn("mcp: usage not recorded", "tenant_id", sess.tid, "err", err)
	}
}

// handle routes one JSON-RPC request (era detection, version and header validation, methods).
func (s *mcpSession) handle(req rpcRequest) (int, rpcResponse) {
	var params struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if len(req.Params) > 0 && req.Params[0] == '{' {
		_ = json.Unmarshal(req.Params, &params)
	}
	hdrVersion := strings.TrimSpace(s.r.Header.Get("MCP-Protocol-Version"))
	var metaVersion string
	if v, ok := params.Meta[metaProtocolVersion]; ok {
		if err := json.Unmarshal(v, &metaVersion); err != nil || metaVersion == "" {
			return http.StatusBadRequest, errResp(rpcInvalidParams, "invalid _meta "+metaProtocolVersion, nil)
		}
	}
	switch {
	case req.Method == "initialize": // legacy handshake
		return s.initialize(req)
	case metaVersion != "": // modern request
		if hdrVersion == "" {
			return http.StatusBadRequest, errResp(rpcHeaderMismatch, "Header mismatch: the MCP-Protocol-Version header is required", nil)
		}
		if hdrVersion != metaVersion {
			return http.StatusBadRequest, errResp(rpcHeaderMismatch, fmt.Sprintf("Header mismatch: MCP-Protocol-Version header value '%s' does not match body value '%s'", hdrVersion, metaVersion), nil)
		}
		if metaVersion != MCPProtocolVersion {
			return http.StatusBadRequest, errResp(rpcUnsupportedVersion, "Unsupported protocol version",
				map[string]any{"supported": mcpSupportedVersions(), "requested": metaVersion})
		}
		if _, ok := params.Meta[metaClientCaps]; !ok {
			return http.StatusBadRequest, errResp(rpcInvalidParams, "Invalid params: _meta "+metaClientCaps+" is required", nil)
		}
		if m := s.r.Header.Get("Mcp-Method"); m != req.Method {
			return http.StatusBadRequest, errResp(rpcHeaderMismatch, fmt.Sprintf("Header mismatch: Mcp-Method header value '%s' does not match body value '%s'", m, req.Method), nil)
		}
		s.modern, s.version = true, metaVersion
	default: // legacy request after initialize (no session: the header names the version)
		v := hdrVersion
		if v == "" {
			v = "2025-03-26" // clients before 2025-06-18 sent no header
		}
		if v == MCPProtocolVersion {
			return http.StatusBadRequest, errResp(rpcInvalidParams, "Invalid params: a "+MCPProtocolVersion+" request must carry _meta "+metaProtocolVersion, nil)
		}
		if !slices.Contains(mcpLegacyVersions, v) {
			return http.StatusBadRequest, errResp(rpcUnsupportedVersion, "Unsupported protocol version",
				map[string]any{"supported": mcpSupportedVersions(), "requested": v})
		}
		s.version = v
	}
	switch req.Method {
	case "server/discover":
		if !s.modern {
			return s.notFound(req.Method)
		}
		return http.StatusOK, s.ok(map[string]any{"supportedVersions": mcpSupportedVersions(), "capabilities": serverCapabilities(),
			"instructions": mcpInstructions, "ttlMs": 300000, "cacheScope": "private"})
	case "ping":
		if s.modern { // removed in 2026-07-28
			return s.notFound(req.Method)
		}
		return http.StatusOK, s.ok(map[string]any{})
	case "tools/list":
		res := map[string]any{"tools": s.op.toolList(s.hasScope("mcp:write"))}
		if s.modern {
			res["ttlMs"], res["cacheScope"] = 60000, "private"
		}
		return http.StatusOK, s.ok(res)
	case "tools/call":
		return s.callTool(req)
	}
	return s.notFound(req.Method)
}

func serverCapabilities() map[string]any {
	return map[string]any{"tools": map[string]any{"listChanged": false}}
}

func errResp(code int, msg string, data any) rpcResponse {
	return rpcResponse{Error: &rpcError{Code: code, Message: msg, Data: data}}
}

func (s *mcpSession) notFound(method string) (int, rpcResponse) {
	status := http.StatusOK
	if s.modern {
		status = http.StatusNotFound
	}
	return status, errResp(rpcMethodNotFound, "Method not found: "+method, nil)
}

// ok wraps a result: modern results carry resultType and the server's identity in _meta.
func (s *mcpSession) ok(result map[string]any) rpcResponse {
	if s.modern {
		result["resultType"] = "complete"
		result["_meta"] = map[string]any{metaServerInfo: map[string]any{"name": mcpServerName, "version": mcpServerVersion}}
	}
	return rpcResponse{Result: result}
}

func (s *mcpSession) initialize(req rpcRequest) (int, rpcResponse) {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ProtocolVersion == "" {
		return http.StatusBadRequest, errResp(rpcInvalidParams, "Invalid params: initialize needs protocolVersion", nil)
	}
	v := p.ProtocolVersion
	if !slices.Contains(mcpLegacyVersions, v) {
		v = MCPLegacyProtocolVersion // the client picks a supported version or disconnects (modern clients use server/discover)
	}
	// title is display text AI clients show (D-1081, BUG-1142); name stays the lower-case identifier clients key on.
	return http.StatusOK, rpcResponse{Result: map[string]any{"protocolVersion": v, "capabilities": serverCapabilities(),
		"serverInfo": map[string]any{"name": mcpServerName, "title": mcpServerTitle, "version": mcpServerVersion}, "instructions": mcpInstructions}}
}

// callTool validates the call (name, scope, Mcp-Name header, arguments) and runs the tool. Business failures are tool
// results with isError (the model can correct itself); protocol failures are JSON-RPC errors.
func (s *mcpSession) callTool(req rpcRequest) (int, rpcResponse) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return s.badParams("Invalid params: tools/call needs a tool name")
	}
	if s.modern {
		hn := s.r.Header.Get("Mcp-Name")
		if strings.HasPrefix(hn, "=?base64?") && strings.HasSuffix(hn, "?=") {
			if b, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(hn, "=?base64?"), "?=")); err == nil {
				hn = string(b)
			}
		}
		if hn != p.Name {
			return http.StatusBadRequest, errResp(rpcHeaderMismatch, fmt.Sprintf("Header mismatch: Mcp-Name header value '%s' does not match body value '%s'", hn, p.Name), nil)
		}
	}
	t, ok := toolByName[p.Name]
	if !ok {
		return s.badParams("Unknown tool: " + p.Name)
	}
	if t.Write && !s.hasScope("mcp:write") {
		s.auditWrite(t.Name, "", &toolErr{Status: http.StatusForbidden, Code: "insufficient_scope"}) // refused attempts are audited too
		return http.StatusForbidden, errResp(rpcForbidden, "insufficient_scope: "+p.Name+" changes data and needs an API key with the mcp:write scope",
			map[string]any{"required_scope": "mcp:write", "tool": p.Name})
	}
	if p.Arguments == nil {
		p.Arguments = map[string]any{}
	}
	if err := t.schema.Validate(p.Arguments); err != nil {
		return http.StatusOK, s.ok(toolError(err))
	}
	c := &mcpCall{sess: s, ctx: s.r.Context(), tool: t}
	out, summary, err := t.run(c, p.Arguments)
	if t.Write {
		s.auditWrite(t.Name, c.idemKey, err)
	}
	if err != nil {
		return http.StatusOK, s.ok(toolError(err))
	}
	return http.StatusOK, s.ok(toolResult(summary, out))
}

func (s *mcpSession) badParams(msg string) (int, rpcResponse) {
	status := http.StatusOK
	if s.modern {
		status = http.StatusBadRequest
	}
	return status, errResp(rpcInvalidParams, msg, nil)
}

func toolResult(summary string, out any) map[string]any {
	b, _ := json.Marshal(out)
	text := string(b)
	if summary != "" {
		text = summary + "\n" + text
	}
	res := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": false}
	if out != nil {
		res["structuredContent"] = out
	}
	return res
}

// toolError turns an error into an isError result the model can act on (code, message, field errors); internal
// failures are not described.
func toolError(err error) map[string]any {
	var te *toolErr
	var ae *apperr.Error
	body := map[string]any{}
	switch {
	case errors.As(err, &te):
		body["code"], body["message"], body["status"] = te.Code, te.Message, te.Status
		if len(te.Fields) > 0 {
			body["errors"] = te.Fields
		}
	case errors.As(err, &ae) && ae.Kind != apperr.KindInternal:
		body["code"], body["message"], body["status"] = ae.Code, ae.Message, ae.Status()
		if len(ae.Fields) > 0 {
			body["errors"] = ae.Fields
		}
	default:
		body["code"], body["message"] = "internal", "Owletly could not complete the call; try again later"
	}
	b, _ := json.Marshal(body)
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": "Error: " + string(b)}}, "isError": true}
}

// auditWrite records every write tool call with the key id (the actor), the tool and the outcome: never its inputs,
// which may hold customer data. The modules the tool called audit their own changes under the same actor.
func (s *mcpSession) auditWrite(tool, idem string, callErr error) {
	outcome, code := "ok", ""
	if callErr != nil {
		outcome = "error"
		var te *toolErr
		if errors.As(callErr, &te) {
			code = te.Code
		} else {
			code = apperr.From(callErr).Code
		}
	}
	ctx := httpx.WithPrincipal(context.WithoutCancel(s.r.Context()), s.key)
	err := s.op.d.DB.InTenantTx(ctx, s.tid, func(tx pgx.Tx) error {
		return s.op.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.mcp.tool_called", Resource: "connect.mcp_tool", ResourceID: tool,
			After: map[string]any{"tool": tool, "outcome": outcome, "error_code": code, "idempotency_key": idem,
				"protocol_version": s.version, "request_id": s.requestID, "api_key_id": s.key.APIKeyID}})
	})
	if err != nil {
		s.op.d.Log.Error("mcp: audit write tool", "tool", tool, "err", err)
	}
}

// --- in-process REST calls -----------------------------------------------------------------------------------------

// toolErr is a failed REST call as the model sees it.
type toolErr struct {
	Status  int                 `json:"status"`
	Code    string              `json:"code"`
	Message string              `json:"message"`
	Fields  []apperr.FieldError `json:"errors,omitempty"`
}

func (e *toolErr) Error() string { return e.Code + ": " + e.Message }

func badArg(field, msg string) error {
	return &toolErr{Status: 400, Code: "invalid_arguments", Message: msg, Fields: []apperr.FieldError{apperr.Field(field, "invalid", msg)}}
}

// memWriter is an in-memory http.ResponseWriter for in-process calls.
type memWriter struct {
	h      http.Header
	status int
	buf    bytes.Buffer
}

func (w *memWriter) Header() http.Header { return w.h }
func (w *memWriter) WriteHeader(s int) {
	if w.status == 0 {
		w.status = s
	}
}
func (w *memWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.buf.Write(b)
}

// mcpCall is one tool invocation.
type mcpCall struct {
	sess    *mcpSession
	ctx     context.Context
	tool    *mcpTool
	idemKey string
}

// principal is who the tool acts as inside owletly: the API key (audit actor, idempotency scope) with its roles'
// permissions narrowed to its creator's, and never the owner wildcard.
func (c *mcpCall) principal() httpx.Principal {
	k := c.sess.key
	return httpx.Principal{TenantID: c.sess.tid, APIKeyID: k.APIKeyID, Name: k.Name + " (MCP)", Permissions: c.sess.perms}
}

// rest calls owletly's own REST API in process (the full router: module guard, kill switches, RBAC, validation,
// idempotency, audit), decoding a 2xx answer into out.
func (c *mcpCall) rest(method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	if c.sess.op.self == nil {
		return apperr.Unavailable("mcp_unavailable", "the MCP server is not wired to the API")
	}
	c.sess.calls++
	// a fresh chi routing context (the outer /mcp request's must not leak into the inner routing), the key's principal
	ctx := context.WithValue(c.ctx, chi.RouteCtxKey, (*chi.Context)(nil))
	ctx = httpx.WithPrincipal(ctx, c.principal())
	req, err := http.NewRequestWithContext(ctx, method, path, rd)
	if err != nil {
		return err
	}
	req.RemoteAddr = c.sess.r.RemoteAddr
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.sess.requestID != "" {
		req.Header.Set(httpx.HeaderRequestID, c.sess.requestID+":mcp"+strconv.Itoa(c.sess.calls))
	}
	if c.idemKey != "" && method == http.MethodPost {
		req.Header.Set(httpx.HeaderIdempotencyKey, "mcp:"+c.tool.Name+":"+c.idemKey)
	}
	w := &memWriter{h: http.Header{}}
	c.sess.op.self().ServeHTTP(w, req)
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.status >= 300 {
		var prob struct {
			Code   string              `json:"code"`
			Detail string              `json:"detail"`
			Title  string              `json:"title"`
			Errors []apperr.FieldError `json:"errors"`
		}
		_ = json.Unmarshal(w.buf.Bytes(), &prob)
		if prob.Code == "" {
			prob.Code = "error"
		}
		msg := prob.Detail
		if msg == "" {
			msg = prob.Title
		}
		if w.status >= 500 && w.status != http.StatusServiceUnavailable && w.status != http.StatusBadGateway {
			msg = "Owletly could not complete the call; try again later"
		}
		return &toolErr{Status: w.status, Code: prob.Code, Message: msg, Fields: prob.Errors}
	}
	if out == nil || w.buf.Len() == 0 {
		return nil
	}
	return json.Unmarshal(w.buf.Bytes(), out)
}
