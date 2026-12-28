package identity_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// oauthEnv is a seeded identity environment that keeps the module (for the metadata-document test hook).
type oauthEnv struct {
	*testkit.Env
	t   *testing.T
	mod *identity.Module
	sa  scopedAuthn
}

func newOAuthEnv(t *testing.T) *oauthEnv {
	t.Helper()
	m := identity.New()
	env := testkit.New(t, m)
	_, err := seed.Run(context.Background(), env.Deps)
	must.NoErr(t, err)
	return &oauthEnv{Env: env, t: t, mod: m.(*identity.Module), sa: mustScoped(t, env)}
}

func (e *oauthEnv) form(path string, v url.Values, basic ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	h := []string{"Content-Type", "application/x-www-form-urlencoded"}
	if len(basic) == 2 {
		h = append(h, "Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(basic[0]+":"+basic[1])))
	}
	return e.Do(e.t, "POST", path, "", v.Encode(), h...)
}

func jsonMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("not json (%d): %s", rec.Code, rec.Body)
	}
	return m
}

type pkce struct{ verifier, challenge string }

func newPKCE() pkce {
	v := strings.ReplaceAll(uuid.NewString()+uuid.NewString(), "-", "")
	sum := sha256.Sum256([]byte(v))
	return pkce{v, base64.RawURLEncoding.EncodeToString(sum[:])}
}

const claudeCallback = "https://claude.ai/api/mcp/auth_callback"

// authorize runs GET /oauth/authorize and returns the pending request id from the consent redirect.
func (e *oauthEnv) authorize(clientID string, p pkce, extra url.Values) string {
	e.t.Helper()
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {claudeCallback}, "state": {"st-123"},
		"code_challenge": {p.challenge}, "code_challenge_method": {"S256"}, "resource": {e.Deps.Config.APIBaseURL() + "/mcp"}}
	for k, v := range extra {
		q[k] = v
	}
	rec := e.Do(e.t, "GET", "/oauth/authorize?"+q.Encode(), "", nil)
	if rec.Code != http.StatusFound {
		e.t.Fatalf("authorize: %d %s", rec.Code, rec.Body)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if loc.Path != "/oauth/consent" || loc.Query().Get("request") == "" {
		e.t.Fatalf("not sent to the consent screen: %s", loc)
	}
	return loc.Query().Get("request")
}

// consent approves (or denies) as the session and returns the redirect back to the client.
func (e *oauthEnv) consent(token, id string, body map[string]any) *url.URL {
	e.t.Helper()
	rec := e.Do(e.t, "POST", "/v1/identity/oauth/requests/"+id, token, body)
	out := testkit.StatusJSON[identity.ConsentResult](e.t, rec, 200)
	u, _ := url.Parse(out.RedirectTo)
	return u
}

func (e *oauthEnv) exchange(clientID, code string, p pkce) *httptest.ResponseRecorder {
	return e.form("/oauth/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {code},
		"code_verifier": {p.verifier}, "redirect_uri": {claudeCallback}, "resource": {e.Deps.Config.APIBaseURL() + "/mcp"}})
}

func (e *oauthEnv) register(body map[string]any) map[string]any {
	e.t.Helper()
	rec := e.Do(e.t, "POST", "/oauth/register", "", body)
	testkit.Status(e.t, rec, 201)
	return jsonMap(e.t, rec)
}

// connect runs the whole flow for clientID with the owner's approval and returns the token response.
func (e *oauthEnv) connect(token, clientID string, decision map[string]any) map[string]any {
	e.t.Helper()
	p := newPKCE()
	id := e.authorize(clientID, p, nil)
	back := e.consent(token, id, decision)
	rec := e.exchange(clientID, back.Query().Get("code"), p)
	testkit.Status(e.t, rec, 200)
	return jsonMap(e.t, rec)
}

func TestOAuthAuthorizationServer(t *testing.T) {
	e := newOAuthEnv(t)
	ctx := context.Background()
	owner := login(t, e.Env, "owner@dhakathreads.test", pw)
	issuer := e.Deps.Config.APIBaseURL()

	// RFC 8414 metadata: PKCE S256 advertised (MCP clients refuse to proceed without it), iss supported
	md := jsonMap(t, e.Do(t, "GET", "/.well-known/oauth-authorization-server", "", nil))
	if md["issuer"] != issuer || md["token_endpoint"] != issuer+"/oauth/token" || md["registration_endpoint"] != issuer+"/oauth/register" ||
		md["authorization_response_iss_parameter_supported"] != true || md["client_id_metadata_document_supported"] != true {
		t.Fatalf("metadata %v", md)
	}
	if m, _ := json.Marshal(md["code_challenge_methods_supported"]); string(m) != `["S256"]` {
		t.Fatalf("pkce methods %s", m)
	}

	// dynamic registration (RFC 7591): https or localhost redirect URIs only
	for _, bad := range []string{"http://evil.example/cb", "myapp://cb", "https://claude.ai/cb#frag"} {
		rec := e.Do(t, "POST", "/oauth/register", "", map[string]any{"redirect_uris": []string{bad}})
		if rec.Code != 400 || jsonMap(t, rec)["error"] != "invalid_redirect_uri" {
			t.Fatalf("redirect %s registered: %d %s", bad, rec.Code, rec.Body)
		}
	}
	reg := e.register(map[string]any{"redirect_uris": []string{claudeCallback, "http://localhost:6274/cb"}, "client_name": "Claude",
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}})
	client := reg["client_id"].(string)
	if !strings.HasPrefix(client, "owletly_cl_") || reg["client_secret"] != nil {
		t.Fatalf("public client %v", reg)
	}

	// authorization endpoint: never redirects to an unregistered address; other errors before consent show a page
	// with a link back (the error, state and iss on it), never an automatic redirect
	p := newPKCE()
	if rec := e.Do(t, "GET", "/oauth/authorize?client_id=nobody&response_type=code", "", nil); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "not registered") {
		t.Fatalf("unknown client %d", rec.Code)
	}
	q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {"https://claude.ai/elsewhere"},
		"code_challenge": {p.challenge}, "code_challenge_method": {"S256"}}
	if rec := e.Do(t, "GET", "/oauth/authorize?"+q.Encode(), "", nil); rec.Code != 400 || rec.Header().Get("Location") != "" {
		t.Fatalf("unregistered redirect %d %s", rec.Code, rec.Header().Get("Location"))
	}
	for name, bad := range map[string]url.Values{
		"invalid_request":           {"code_challenge_method": {"plain"}},
		"invalid_scope":             {"scope": {"admin"}},
		"invalid_target":            {"resource": {"https://other.example/mcp"}},
		"unsupported_response_type": {"response_type": {"token"}},
	} {
		q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {claudeCallback}, "state": {"s1"},
			"code_challenge": {p.challenge}, "code_challenge_method": {"S256"}}
		for k, v := range bad {
			q[k] = v
		}
		rec := e.Do(t, "GET", "/oauth/authorize?"+q.Encode(), "", nil)
		if rec.Code != 400 || rec.Header().Get("Location") != "" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Header().Get("Location"))
		}
		back, _ := url.Parse(oauthPageLink(t, rec.Body.String()))
		if back.Host != "claude.ai" || back.Query().Get("error") != name || back.Query().Get("state") != "s1" || back.Query().Get("iss") != issuer {
			t.Fatalf("%s: link back %s", name, back)
		}
	}

	// the consent screen's API: a signed-in person who may manage keys; never an API key; never more than they have
	id := e.authorize(client, p, nil)
	sales := login(t, e.Env, "sales@dhakathreads.test", pw)
	if rec := e.Do(t, "GET", "/v1/identity/oauth/requests/"+id, sales.AccessToken, nil); rec.Code != 403 {
		t.Fatalf("sales saw the consent screen: %d", rec.Code)
	}
	key := testkit.JSON[identity.CreatedKey](t, e.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken,
		map[string]any{"name": "k", "roles": []string{"admin"}, "scopes": []string{"read", "write"}}))
	if rec := e.Do(t, "GET", "/v1/identity/oauth/requests/"+id, key.Secret, nil); rec.Code != 403 || testkit.ProblemCode(rec) != "api_key_not_allowed" {
		t.Fatalf("an API key on the consent screen: %d %s", rec.Code, rec.Body)
	}
	rec := e.Do(t, "GET", "/v1/identity/oauth/requests/"+id, owner.AccessToken, nil)
	cr := testkit.StatusJSON[identity.ConsentRequest](t, rec, 200)
	if cr.Client.Name != "Claude" || cr.RedirectHost != "claude.ai" || cr.LocalRedirect || cr.DefaultRole != "sales" ||
		len(cr.Scopes) != 2 || !cr.Scopes[1].Requested || cr.Workspace.Slug != owner.Tenant.Slug || cr.Resource != issuer+"/mcp" {
		t.Fatalf("consent request %+v", cr)
	}
	if rec := e.Do(t, "POST", "/v1/identity/oauth/requests/"+id, owner.AccessToken, map[string]any{"approve": true, "role": "owner"}); rec.Code != 422 ||
		testkit.ProblemCode(rec) != "assistant_key_owner_refused" {
		t.Fatalf("owner role for an assistant: %d %s", rec.Code, rec.Body)
	}
	back := e.consent(owner.AccessToken, id, map[string]any{"approve": true})
	code := back.Query().Get("code")
	if back.Host != "claude.ai" || code == "" || back.Query().Get("state") != "st-123" || back.Query().Get("iss") != issuer {
		t.Fatalf("redirect back %s", back)
	}
	if rec := e.Do(t, "POST", "/v1/identity/oauth/requests/"+id, owner.AccessToken, map[string]any{"approve": true}); rec.Code < 400 {
		t.Fatalf("a request decided twice: %d", rec.Code)
	}

	// token endpoint: PKCE is checked, then the code is spent; a second use revokes what it issued
	if rec := e.exchange(client, code, newPKCE()); rec.Code != 400 || jsonMap(t, rec)["error"] != "invalid_grant" {
		t.Fatalf("wrong verifier: %d %s", rec.Code, rec.Body)
	}
	rec = e.exchange(client, code, p)
	testkit.Status(t, rec, 200)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("token response cacheable")
	}
	tok := jsonMap(t, rec)
	access, refresh := tok["access_token"].(string), tok["refresh_token"].(string)
	if tok["token_type"] != "Bearer" || tok["scope"] != "mcp:read mcp:write" || tok["expires_in"].(float64) != 3600 ||
		!strings.HasPrefix(access, "owletly_at_") || !strings.HasPrefix(refresh, "owletly_rt_") {
		t.Fatalf("tokens %v", tok)
	}
	pr, scopes, perms, err := e.sa.AuthenticateAPIKeyScopes(ctx, access)
	if err != nil || pr.TenantID != owner.Tenant.ID || !slices.Equal(scopes, []string{"mcp:read", "mcp:write"}) ||
		!perms.Allows(identity.PermUserRead) || perms.Allows(identity.PermAPIKeyManage) {
		t.Fatalf("access token for MCP: %+v %v %v %v", pr, scopes, perms.Keys(), err)
	}
	// its audience is the MCP server: the REST API refuses it
	if rec := e.Do(t, "GET", "/v1/identity/me", access, nil); rec.Code != 401 {
		t.Fatalf("an OAuth token worked on REST: %d", rec.Code)
	}
	// the connection is listed like a key (kind oauth), never full access
	list := testkit.JSON[struct {
		Data []identity.APIKeyView `json:"data"`
	}](t, e.Do(t, "GET", "/v1/identity/api-keys", owner.AccessToken, nil))
	var grant identity.APIKeyView
	for _, k := range list.Data {
		if k.Kind == identity.KeyKindOAuth {
			grant = k
		}
	}
	if grant.OAuthClientName != "Claude" || !slices.Equal(grant.Roles, []string{"sales"}) || grant.FullAccess || grant.CreatedBy == nil {
		t.Fatalf("grant %+v", grant)
	}
	// and announced like a key, with kind oauth (BUG-0424, event-catalog.md §3.1)
	var announced bool
	for _, ev := range publishedEvents(t, e.Env, owner.Tenant.ID, identity.EventAPIKeyCreated) {
		if ev.Subject == grant.ID.String() {
			if d := ev.Data; announced || d["api_key_id"] != grant.ID.String() || d["kind"] != identity.KeyKindOAuth ||
				!slices.Equal(jsonStrings(d["roles"]), []string{"sales"}) || !slices.Equal(jsonStrings(d["scopes"]), []string{"mcp:read", "mcp:write"}) ||
				strings.Contains(ev.Raw, access) || strings.Contains(ev.Raw, refresh) {
				t.Fatalf("api_key.created of the grant: %+v", ev)
			}
			announced = true
		}
	}
	if !announced {
		t.Fatal("the grant was not announced (identity.api_key.created)")
	}
	rec = e.exchange(client, code, p)
	if rec.Code != 400 || jsonMap(t, rec)["error"] != "invalid_grant" {
		t.Fatalf("code reused: %d %s", rec.Code, rec.Body)
	}
	if _, _, _, err := e.sa.AuthenticateAPIKeyScopes(ctx, access); err == nil {
		t.Fatal("tokens of a reused code still work")
	}

	// a fresh connection: refresh rotation, and reuse of a spent refresh token revokes the family
	tok = e.connect(owner.AccessToken, client, map[string]any{"approve": true, "scopes": []string{"mcp:read", "mcp:write"}, "role": "admin"})
	access, refresh = tok["access_token"].(string), tok["refresh_token"].(string)
	rec = e.form("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {refresh}})
	testkit.Status(t, rec, 200)
	tok2 := jsonMap(t, rec)
	access2, refresh2 := tok2["access_token"].(string), tok2["refresh_token"].(string)
	if refresh2 == refresh || access2 == access {
		t.Fatal("no rotation")
	}
	if _, _, perms, err := e.sa.AuthenticateAPIKeyScopes(ctx, access2); err != nil || !perms.Allows(identity.PermAPIKeyManage) {
		t.Fatalf("rotated token %v %v", perms.Keys(), err)
	}
	// narrowing at refresh
	rec = e.form("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {refresh2}, "scope": {"mcp:read"}})
	testkit.Status(t, rec, 200)
	tok3 := jsonMap(t, rec)
	if _, sc, _, err := e.sa.AuthenticateAPIKeyScopes(ctx, tok3["access_token"].(string)); err != nil || !slices.Equal(sc, []string{"mcp:read"}) {
		t.Fatalf("narrowed %v %v", sc, err)
	}
	rec = e.form("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {refresh}})
	if rec.Code != 400 || jsonMap(t, rec)["error"] != "invalid_grant" {
		t.Fatalf("spent refresh token: %d %s", rec.Code, rec.Body)
	}
	if _, _, _, err := e.sa.AuthenticateAPIKeyScopes(ctx, tok3["access_token"].(string)); err == nil {
		t.Fatal("the family survived a refresh-token reuse")
	}

	// expiry and console revocation
	tok = e.connect(owner.AccessToken, client, map[string]any{"approve": true, "scopes": []string{"mcp:read"}})
	access = tok["access_token"].(string)
	if _, sc, _, err := e.sa.AuthenticateAPIKeyScopes(ctx, access); err != nil || !slices.Equal(sc, []string{"mcp:read"}) {
		t.Fatalf("look-only %v %v", sc, err)
	}
	e.Clock.Advance(61 * time.Minute)
	if _, _, _, err := e.sa.AuthenticateAPIKeyScopes(ctx, access); err == nil {
		t.Fatal("an expired access token worked")
	}
	rec = e.form("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {tok["refresh_token"].(string)}})
	testkit.Status(t, rec, 200)
	access = jsonMap(t, rec)["access_token"].(string)
	list = testkit.JSON[struct {
		Data []identity.APIKeyView `json:"data"`
	}](t, e.Do(t, "GET", "/v1/identity/api-keys", owner.AccessToken, nil))
	active := 0
	for _, k := range list.Data {
		if k.Kind == identity.KeyKindOAuth && k.RevokedAt == nil {
			active++
			grant = k
		}
	}
	if active != 1 {
		t.Fatalf("a new approval must replace the person's earlier connection: %d active", active)
	}
	testkit.Status(t, e.Do(t, "DELETE", "/v1/identity/api-keys/"+grant.ID.String(), owner.AccessToken, nil), 204)
	if _, _, _, err := e.sa.AuthenticateAPIKeyScopes(ctx, access); err == nil {
		t.Fatal("a token of a disconnected assistant worked")
	}

	// RFC 7009: revoking the refresh token disconnects the assistant
	tok = e.connect(owner.AccessToken, client, map[string]any{"approve": true})
	testkit.Status(t, e.form("/oauth/revoke", url.Values{"client_id": {client}, "token": {tok["refresh_token"].(string)}}), 200)
	if _, _, _, err := e.sa.AuthenticateAPIKeyScopes(ctx, tok["access_token"].(string)); err == nil {
		t.Fatal("revocation did not end the connection")
	}
	testkit.Status(t, e.form("/oauth/revoke", url.Values{"client_id": {client}, "token": {"owletly_rt_unknown"}}), 200)

	// a denied request goes back with access_denied
	back = e.consent(owner.AccessToken, e.authorize(client, newPKCE(), nil), map[string]any{"approve": false})
	if back.Query().Get("error") != "access_denied" || back.Query().Get("iss") != issuer {
		t.Fatalf("denied %s", back)
	}

	// a confidential client must authenticate at the token endpoint
	conf := e.register(map[string]any{"redirect_uris": []string{claudeCallback}, "client_name": "ChatGPT"})
	cid, secret := conf["client_id"].(string), conf["client_secret"].(string)
	if conf["token_endpoint_auth_method"] != "client_secret_basic" || !strings.HasPrefix(secret, "owletly_cs_") {
		t.Fatalf("confidential %v", conf)
	}
	p = newPKCE()
	back = e.consent(owner.AccessToken, e.authorize(cid, p, nil), map[string]any{"approve": true})
	v := url.Values{"grant_type": {"authorization_code"}, "client_id": {cid}, "code": {back.Query().Get("code")}, "code_verifier": {p.verifier}}
	if rec := e.form("/oauth/token", v); rec.Code != 401 || jsonMap(t, rec)["error"] != "invalid_client" {
		t.Fatalf("no secret: %d %s", rec.Code, rec.Body)
	}
	v.Del("client_id")
	testkit.Status(t, e.form("/oauth/token", v, cid, secret), 200)

	// an operator blocks a client: its tokens stop at once, no new consent
	tok = e.connect(owner.AccessToken, client, map[string]any{"approve": true})
	if _, err := invoke(t, e.Env, identity.ActionOAuthBlockClient, map[string]any{"client_id": client, "reason": "abuse"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := e.sa.AuthenticateAPIKeyScopes(ctx, tok["access_token"].(string)); err == nil {
		t.Fatal("a blocked client's token worked")
	}
	q = url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {claudeCallback}, "code_challenge": {p.challenge},
		"code_challenge_method": {"S256"}}
	if rec := e.Do(t, "GET", "/oauth/authorize?"+q.Encode(), "", nil); rec.Code != 400 || rec.Header().Get("Location") != "" ||
		!strings.Contains(rec.Body.String(), "blocked") || strings.Contains(rec.Body.String(), "claude.ai") {
		t.Fatalf("blocked client authorize %d %s %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	clients, err := invoke(t, e.Env, identity.ActionOAuthClients, map[string]any{})
	if err != nil || len(clients["clients"].([]any)) != 2 {
		t.Fatalf("clients %v %v", clients, err)
	}

	for _, a := range []string{"identity.oauth.client_registered", "identity.oauth.consent_granted", "identity.oauth.consent_denied",
		"identity.oauth.code_reused", "identity.oauth.refresh_reused", "identity.oauth.token_revoked", "identity.oauth.client_blocked"} {
		if !auditHas(t, e.Env, a) {
			t.Fatalf("not audited: %s", a)
		}
	}
}

// oauthPageLink is the href of the error page's "Return to" link, HTML-unescaped.
func oauthPageLink(t *testing.T, body string) string {
	t.Helper()
	_, rest, ok := strings.Cut(body, `<a href="`)
	if !ok {
		t.Fatalf("no link back on the page: %s", body)
	}
	href, _, _ := strings.Cut(rest, `"`)
	return html.UnescapeString(href)
}

// CodeQL go/unvalidated-url-redirection (alert 32): anyone may register a client and so pick its redirect URI;
// GET /oauth/authorize must never send a browser there by itself before consent (RFC 9700 §4.11.2), or every
// Owletly link becomes an open redirect. A blocked client gets no link back at all.
func TestOAuthAuthorizeIsNotAnOpenRedirect(t *testing.T) {
	e := newOAuthEnv(t)
	evil := "https://evil.example/cb"
	client := e.register(map[string]any{"redirect_uris": []string{evil}, "token_endpoint_auth_method": "none"})["client_id"].(string)
	p := newPKCE()
	ok := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {evil}, "code_challenge": {p.challenge},
		"code_challenge_method": {"S256"}}
	cases := map[string]url.Values{
		"bad response_type": {"response_type": {"token"}},
		"no PKCE":           {"code_challenge": nil, "code_challenge_method": nil},
		"no redirect_uri":   {"redirect_uri": nil, "response_type": {"x"}}, // the client's only URI is used
	}
	for name, change := range cases {
		q := url.Values{}
		for k, v := range ok {
			q[k] = v
		}
		for k, v := range change {
			if v == nil {
				q.Del(k)
			} else {
				q[k] = v
			}
		}
		rec := e.Do(t, "GET", "/oauth/authorize?"+q.Encode(), "", nil)
		if rec.Code != 400 || rec.Header().Get("Location") != "" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("%s: %d Location=%q", name, rec.Code, rec.Header().Get("Location"))
		}
		if !strings.Contains(rec.Body.String(), "evil.example") { // the host is named, so the person can judge it
			t.Fatalf("%s: the page does not name where the link goes: %s", name, rec.Body)
		}
	}

	// OAuth switched off: no redirect either
	must.NoErr(t, e.Deps.Flags.Set(context.Background(), nil, identity.FlagOAuth, false, "test"))
	if rec := e.Do(t, "GET", "/oauth/authorize?"+ok.Encode(), "", nil); rec.Code != 400 || rec.Header().Get("Location") != "" {
		t.Fatalf("oauth off: %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}
	must.NoErr(t, e.Deps.Flags.Set(context.Background(), nil, identity.FlagOAuth, true, "test"))

	// a blocked client: a page, no redirect and no link to its address
	if _, err := invoke(t, e.Env, identity.ActionOAuthBlockClient, map[string]any{"client_id": client, "reason": "phishing"}); err != nil {
		t.Fatal(err)
	}
	rec := e.Do(t, "GET", "/oauth/authorize?"+ok.Encode(), "", nil)
	if rec.Code != 400 || rec.Header().Get("Location") != "" || strings.Contains(rec.Body.String(), "evil.example") {
		t.Fatalf("blocked: %d Location=%q %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
}

// An assistant's connection never outlives its approver's access: removed from the workspace, or (while the access
// list is on) taken off the list, its tokens stop working; the switches close it too.
func TestOAuthFollowsTheApproverAndTheSwitches(t *testing.T) {
	e := newOAuthEnv(t)
	ctx := context.Background()
	owner := login(t, e.Env, "owner@dhakathreads.test", pw)
	client := e.register(map[string]any{"redirect_uris": []string{claudeCallback}, "token_endpoint_auth_method": "none"})["client_id"].(string)
	access := e.connect(owner.AccessToken, client, map[string]any{"approve": true})["access_token"].(string)
	_, _, _, err := e.sa.AuthenticateAPIKeyScopes(ctx, access)
	must.NoErr(t, err)
	_, err = e.Deps.Settings.Set(ctx, nil, identity.ModuleID, map[string]any{"access_allowlist": true}, "test")
	must.NoErr(t, err)
	e.Clock.Advance(time.Minute)
	if _, _, _, err := e.sa.AuthenticateAPIKeyScopes(ctx, access); err == nil {
		t.Fatal("an unlisted approver's assistant kept working")
	}
	_, err = invoke(t, e.Env, identity.ActionAllowlistAdd, map[string]any{"emails": []string{"owner@dhakathreads.test"}})
	must.NoErr(t, err)
	_, _, _, err = e.sa.AuthenticateAPIKeyScopes(ctx, access)
	must.NoErr(t, err, "listed again")
	// the workspace switch
	must.NoErr(t, e.Deps.Flags.Set(ctx, &owner.Tenant.ID, identity.FlagOAuth, false, "test"))
	if _, _, _, err := e.sa.AuthenticateAPIKeyScopes(ctx, access); err == nil {
		t.Fatal("the workspace's oauth switch did not close the assistant")
	}
}

// Client ID Metadata Documents (the MCP specification's SHOULD): an https client_id is fetched, must name itself, and
// its redirect URIs bind the request.
func TestOAuthClientMetadataDocument(t *testing.T) {
	e := newOAuthEnv(t)
	owner := login(t, e.Env, "owner@dhakathreads.test", pw)
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := srv.URL + r.URL.Path
		if r.URL.Path == "/liar.json" {
			id = "https://claude.ai/oauth/client.json"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": id, "client_name": "Example MCP Client",
			"redirect_uris": []string{claudeCallback, "http://127.0.0.1:33418/callback"}, "token_endpoint_auth_method": "none"})
	}))
	defer srv.Close()
	identity.SetMetadataHTTPClient(e.mod, srv.Client())
	p := newPKCE()
	cid := srv.URL + "/client.json"
	id := e.authorize(cid, p, nil)
	cr := testkit.JSON[identity.ConsentRequest](t, e.Do(t, "GET", "/v1/identity/oauth/requests/"+id, owner.AccessToken, nil))
	if cr.Client.Kind != "metadata_document" || cr.Client.Domain != "127.0.0.1" || cr.Client.Name != "Example MCP Client" {
		t.Fatalf("metadata client %+v", cr.Client)
	}
	back := e.consent(owner.AccessToken, id, map[string]any{"approve": true})
	testkit.Status(t, e.exchange(cid, back.Query().Get("code"), p), 200)
	// a document that names another client id is refused, without a redirect
	q := url.Values{"response_type": {"code"}, "client_id": {srv.URL + "/liar.json"}, "redirect_uri": {claudeCallback},
		"code_challenge": {p.challenge}, "code_challenge_method": {"S256"}}
	if rec := e.Do(t, "GET", "/oauth/authorize?"+q.Encode(), "", nil); rec.Code != 400 || rec.Header().Get("Location") != "" {
		t.Fatalf("a lying document: %d", rec.Code)
	}
}

// The OAuth tables are tenant rows with forced RLS: another workspace sees none of them.
func TestOAuthTablesAreIsolated(t *testing.T) {
	e := newOAuthEnv(t)
	ctx := context.Background()
	owner := login(t, e.Env, "owner@dhakathreads.test", pw)
	client := e.register(map[string]any{"redirect_uris": []string{claudeCallback}, "token_endpoint_auth_method": "none"})["client_id"].(string)
	e.connect(owner.AccessToken, client, map[string]any{"approve": true})
	other := uuid.New()
	must.NoErr(t, e.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.tenants (id, slug, name, status, country, currency, timezone, created_at, updated_at)
			VALUES ($1, 'other-oauth', 'Other', 'active', 'BD', 'BDT', 'Asia/Dhaka', now(), now())`, other)
		return err
	}))
	for _, tbl := range []string{"identity.oauth_tokens", "identity.oauth_codes"} {
		var forced bool
		var mine, theirs int
		_ = e.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT relforcerowsecurity FROM pg_class WHERE oid = $1::regclass`, tbl).Scan(&forced)
		})
		_ = e.DB.InTenantReadTx(ctx, owner.Tenant.ID, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM `+tbl).Scan(&mine)
		})
		_ = e.DB.InTenantReadTx(ctx, other, func(tx pgx.Tx) error { return tx.QueryRow(ctx, `SELECT count(*) FROM `+tbl).Scan(&theirs) })
		if !forced || mine == 0 || theirs != 0 {
			t.Fatalf("%s: forced=%v mine=%d theirs=%d", tbl, forced, mine, theirs)
		}
	}
}
