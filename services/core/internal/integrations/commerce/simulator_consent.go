package commerce

import (
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"html/template"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

func apperrInvalid(err error) error { return apperr.BadRequest("invalid_request", err.Error()) }

func apperrConflict(code, msg string) error { return apperr.Conflict(code, msg) }

// The simulator's hosted TEST consent page (ADR-0025 §1). connect serves it at
// GET <callback base>/public/v1/connect/simulator/consent (the origin of the OAuth redirect URI, so a dev console
// that proxies /public to owletly-core shows it on its own origin) and posts the decision back to the same path;
// Approve answers with the redirect to the OAuth callback (?code=&state= or ?error=access_denied&state=), exactly
// like a platform's consent screen would. The page says TEST on every line: it never asks for a password and
// never touches a real platform.

// ConsentView is what the consent page shows.
type ConsentView struct {
	Platform      string
	Name          string
	Kind          string
	Auth          string
	Scopes        []string
	Capabilities  []string
	State         string
	RedirectURI   string
	CodeChallenge string
	Shop          string
	Currency      string
	LiveGate      string
	// Account is the simulated account being reconnected ("" = a new connection: a new account is created).
	Account string
}

var stateRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
var challengeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
var currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)
var simAccountRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,40}-[a-z]{3}-[0-9a-f]{10}$`)

// ConsentPage validates the consent query (from AuthorizeURL) and builds the view. sameOrigin is the origin the
// page is served on: the redirect URI must be on it (no open redirect).
func (s *Simulator) ConsentPage(q url.Values, sameOrigin string) (ConsentView, error) {
	platform := q.Get("platform")
	prof, ok := profiles[platform]
	if !ok {
		return ConsentView{}, apperr.BadRequest("unknown_platform", "unknown platform")
	}
	v := ConsentView{Platform: platform, Name: prof.Name, Kind: prof.Kind, Auth: prof.Auth, Capabilities: prof.Capabilities.Strings(),
		State: q.Get("state"), RedirectURI: q.Get("redirect_uri"), CodeChallenge: q.Get("code_challenge"), Shop: q.Get("shop"),
		Currency: strings.ToUpper(cmp.Or(q.Get("currency"), "BDT")), LiveGate: prof.LiveGate, Account: strings.TrimSpace(q.Get("account"))}
	if sc := strings.TrimSpace(q.Get("scope")); sc != "" {
		v.Scopes = strings.Fields(sc)
	}
	if !stateRe.MatchString(v.State) {
		return ConsentView{}, apperr.BadRequest("invalid_state", "missing or malformed state")
	}
	if v.CodeChallenge != "" && !challengeRe.MatchString(v.CodeChallenge) {
		return ConsentView{}, apperr.BadRequest("invalid_challenge", "malformed PKCE challenge")
	}
	if prof.Auth == AuthOAuth2PKCE && v.CodeChallenge == "" {
		return ConsentView{}, apperr.BadRequest("pkce_required", prof.Name+" requires PKCE")
	}
	if !currencyRe.MatchString(v.Currency) {
		return ConsentView{}, apperr.BadRequest("invalid_currency", "malformed currency")
	}
	o, err := originOf(v.RedirectURI)
	if err != nil || (sameOrigin != "" && !strings.EqualFold(o, sameOrigin)) {
		return ConsentView{}, apperr.BadRequest("invalid_redirect_uri", "the redirect URI must be on this origin")
	}
	if len(v.Shop) > 200 {
		return ConsentView{}, apperr.BadRequest("invalid_shop", "shop too long")
	}
	if v.Account != "" && !simAccountRe.MatchString(v.Account) {
		return ConsentView{}, apperr.BadRequest("invalid_account", "malformed simulated account")
	}
	return v, nil
}

// ConsentDecision is the owner's answer on the TEST consent page.
type ConsentDecision struct {
	View     ConsentView
	Allow    bool
	ShopName string
	// OtherAccount: on a reconnect page, the owner signed in to a different simulated account (connect refuses it:
	// a reconnect keeps the same platform account).
	OtherAccount bool
}

// Approve records the decision and returns where the browser goes next (the OAuth callback).
func (s *Simulator) Approve(d ConsentDecision) (string, error) {
	v := d.View
	u, err := url.Parse(v.RedirectURI)
	if err != nil {
		return "", apperr.BadRequest("invalid_redirect_uri", "invalid redirect URI")
	}
	q := u.Query()
	q.Set("state", v.State)
	if !d.Allow {
		q.Set("error", "access_denied")
		q.Set("error_description", "The owner declined on the TEST consent page")
		u.RawQuery = q.Encode()
		return u.String(), nil
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	code := "simcode_" + base64.RawURLEncoding.EncodeToString(b)
	acct := newAccountID(v.Platform, v.Currency)
	if v.Account != "" && !d.OtherAccount { // a reconnect signs in to the same simulated account
		acct = v.Account
	}
	name := strings.TrimSpace(d.ShopName)
	if len(name) > 120 {
		name = name[:120]
	}
	if name == "" {
		name = "Demo " + v.Name + " shop"
	}
	shop := strings.ToLower(strings.TrimSpace(v.Shop))
	if shop == "" || (v.Account != "" && d.OtherAccount) {
		shop = acct + "." + v.Platform + ".sim.owletly.test"
	}
	s.mu.Lock()
	if a, ok := s.accounts[key(v.Platform, acct)]; ok && v.Account != "" && !d.OtherAccount {
		name = a.name // the account keeps its own name
	}
	for k, c := range s.codes { // drop expired codes
		if s.now().After(c.expires) {
			delete(s.codes, k)
		}
	}
	s.codes[code] = &simCode{platform: v.Platform, account: acct, name: name, shop: shop, currency: v.Currency,
		challenge: v.CodeChallenge, redirect: v.RedirectURI, scopes: v.Scopes, expires: s.now().Add(10 * time.Minute)}
	s.mu.Unlock()
	q.Set("code", code)
	if v.Shop != "" || v.Account != "" {
		q.Set("shop", shop)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

var consentTpl = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex"><title>TEST · Connect {{.V.Name}} to Owletly</title>
<style>
:root{--bg:#F3F8F7;--ink:#0E2E32;--muted:#415F62;--teal:#239588;--beak:#FCBF5A;--card:#fff;--line:#d9e6e4}
@media (prefers-color-scheme:dark){:root{--bg:#0b1f22;--ink:#e8f3f1;--muted:#a9c3c0;--card:#11292d;--line:#24464b}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--ink);font:16px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:520px;margin:32px auto;padding:0 16px}.test{background:var(--beak);color:#0E2E32;font-weight:700;padding:8px 12px;border-radius:8px;text-align:center}
.card{background:var(--card);border:1px solid var(--line);border-radius:14px;padding:20px;margin-top:16px}
h1{font-size:1.3rem;margin:0 0 8px}p{color:var(--muted);margin:6px 0}ul{padding-left:20px;margin:8px 0}code{font-size:.85em}
label{display:block;margin-top:12px;font-weight:600}input[type=text]{width:100%;padding:10px;border:1px solid var(--line);border-radius:8px;background:transparent;color:inherit;font:inherit}
.row{display:flex;gap:12px;margin-top:20px}button{flex:1;padding:12px;border-radius:10px;border:1px solid var(--line);font:inherit;font-weight:700;cursor:pointer}
.allow{background:var(--teal);border-color:var(--teal);color:#fff}.deny{background:transparent;color:inherit}
</style></head><body><main>
<div class="test">TEST MODE · simulated {{.V.Name}} · no real account, no password</div>
<div class="card"><h1>Connect {{.V.Name}} to Owletly</h1>
<p>Owletly connect is asking for access to a <strong>simulated</strong> {{.V.Name}} {{.V.Kind}}{{if .V.Shop}} (<code>{{.V.Shop}}</code>){{end}}.</p>
{{if .V.Scopes}}<p>Requested permissions:</p><ul>{{range .V.Scopes}}<li><code>{{.}}</code></li>{{end}}</ul>{{end}}
<p>Capabilities: {{range $i, $c := .V.Capabilities}}{{if $i}}, {{end}}{{$c}}{{end}}.</p>
<p>Before live mode: {{.V.LiveGate}}.</p>
<form method="post" action="{{.Action}}">
<input type="hidden" name="platform" value="{{.V.Platform}}"><input type="hidden" name="state" value="{{.V.State}}">
<input type="hidden" name="redirect_uri" value="{{.V.RedirectURI}}"><input type="hidden" name="code_challenge" value="{{.V.CodeChallenge}}">
<input type="hidden" name="shop" value="{{.V.Shop}}"><input type="hidden" name="currency" value="{{.V.Currency}}">
<input type="hidden" name="scope" value="{{range $i, $s := .V.Scopes}}{{if $i}} {{end}}{{$s}}{{end}}">
{{if .V.Account}}<input type="hidden" name="account" value="{{.V.Account}}">
<p>Reconnecting the simulated account <code>{{.V.Account}}</code>.</p>
<label><input type="radio" name="account_choice" value="same" checked> Sign in to the same account</label>
<label><input type="radio" name="account_choice" value="other"> Sign in to a different simulated account (Owletly refuses it)</label>
{{else}}<label for="shop_name">Simulated shop name</label><input id="shop_name" type="text" name="shop_name" maxlength="120" value="Demo {{.V.Name}} shop">{{end}}
<div class="row"><button class="deny" type="submit" name="decision" value="deny">Deny</button>
<button class="allow" type="submit" name="decision" value="allow">Allow (TEST)</button></div>
</form></div></main></body></html>`))

// RenderConsent writes the TEST consent page; action is the form's POST target (the same consent path).
func RenderConsent(w io.Writer, v ConsentView, action string) error {
	if err := consentTpl.Execute(w, map[string]any{"V": v, "Action": action}); err != nil {
		return fmt.Errorf("render consent: %w", err)
	}
	return nil
}
