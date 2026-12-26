package identity

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// OAuth clients: RFC 7591 dynamic registration (POST /oauth/register) and Client ID Metadata Documents (an https
// client_id whose document is fetched on first use). Both end up as rows of identity.oauth_clients.

// clientKind is how an OAuth client registered (identity.oauth_clients.kind).
type clientKind = string

// Client kinds.
const (
	clientDynamic  clientKind = "dynamic"
	clientMetadata clientKind = "metadata_document"
)

// Token endpoint authentication methods.
const (
	authNone   = "none"
	authBasic  = "client_secret_basic"
	authPost   = "client_secret_post"
	clientPref = "owletly_cl_"
	secretPref = "owletly_cs_"
)

// oauthClient is a row of identity.oauth_clients.
type oauthClient struct {
	ClientID     string
	Kind         string
	Name         string
	ClientURI    string
	LogoURI      string
	RedirectURIs []string
	GrantTypes   []string
	AuthMethod   string
	SecretHash   string
	Blocked      bool
	UpdatedAt    time.Time
}

func (c oauthClient) public() bool { return c.AuthMethod == authNone }

// validRedirect applies the MCP rule "redirect URIs MUST be either localhost or use HTTPS": an absolute https URI,
// or http on localhost / 127.0.0.1 / [::1] (native and desktop clients); no fragment, no credentials.
func validRedirect(raw string) bool {
	if len(raw) > 512 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Fragment != "" || u.User != nil || u.Opaque != "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		return isLoopbackHost(u.Hostname())
	}
	return false
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// registration is the RFC 7591 client metadata Owletly reads (others are ignored).
type registration struct {
	RedirectURIs            []string `json:"redirect_uris"`
	ClientName              string   `json:"client_name"`
	ClientURI               string   `json:"client_uri"`
	LogoURI                 string   `json:"logo_uri"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	Scope                   string   `json:"scope"`
	SoftwareID              string   `json:"software_id"`
	SoftwareVersion         string   `json:"software_version"`
	ClientID                string   `json:"client_id"` // metadata documents only
}

// checkMetadata validates client metadata; field names follow RFC 7591 §3.2.2 errors.
func checkMetadata(in *registration, metadataDoc bool) error {
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 10 {
		return oerr(400, "invalid_redirect_uri", "redirect_uris: 1 to 10 URIs are required")
	}
	for _, u := range in.RedirectURIs {
		if !validRedirect(u) {
			return oerr(400, "invalid_redirect_uri", "redirect URIs must use https, or http on localhost: "+truncate(u, 100))
		}
	}
	if len(in.GrantTypes) == 0 {
		in.GrantTypes = []string{"authorization_code", "refresh_token"}
	}
	for _, g := range in.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			return oerr(400, "invalid_client_metadata", "grant_types: only authorization_code and refresh_token are supported")
		}
	}
	if !slices.Contains(in.GrantTypes, "authorization_code") {
		return oerr(400, "invalid_client_metadata", "grant_types must include authorization_code")
	}
	for _, rt := range in.ResponseTypes {
		if rt != "code" {
			return oerr(400, "invalid_client_metadata", "response_types: only code is supported")
		}
	}
	switch in.TokenEndpointAuthMethod {
	case "":
		in.TokenEndpointAuthMethod = authBasic // RFC 7591 §2 default
		if metadataDoc {
			in.TokenEndpointAuthMethod = authNone
		}
	case authNone, authBasic, authPost:
	default:
		return oerr(400, "invalid_client_metadata", "token_endpoint_auth_method: none, client_secret_basic or client_secret_post")
	}
	if metadataDoc && in.TokenEndpointAuthMethod != authNone {
		return oerr(400, "invalid_client_metadata", "a client metadata document client authenticates with none (PKCE)")
	}
	in.ClientName = strings.TrimSpace(in.ClientName)
	if len(in.ClientName) > 200 {
		in.ClientName = in.ClientName[:200]
	}
	if in.ClientName == "" {
		u, _ := url.Parse(in.RedirectURIs[0])
		in.ClientName = "AI assistant at " + u.Hostname()
	}
	for _, p := range []*string{&in.ClientURI, &in.LogoURI} {
		if *p != "" {
			if u, err := url.Parse(*p); err != nil || u.Scheme != "https" || len(*p) > 512 {
				*p = "" // display-only; never fetched by Owletly
			}
		}
	}
	in.SoftwareID, in.SoftwareVersion = truncate(in.SoftwareID, 200), truncate(in.SoftwareVersion, 100)
	return nil
}

// serveRegister is RFC 7591 dynamic client registration (unauthenticated, rate limited per address).
func (s *service) serveRegister(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	o := s.oauthSettings(ctx)
	if !o.DynamicRegistration || !s.oauthOn(ctx, uuid.Nil) {
		writeOAuthErr(w, r, oerr(403, "access_denied", "dynamic client registration is switched off"))
		return
	}
	if d, err := cache.RateLimit(ctx, s.d.Cache, "identity:oauth_register:"+httpx.ClientIP(ctx), cache.Rate{Limit: o.RegistrationsPerHour,
		Per: time.Hour, Burst: o.RegistrationsPerHour}); err == nil && !d.Allowed {
		writeOAuthErr(w, r, oerr(429, "slow_down", "too many registrations from this address; try again later"))
		return
	}
	var in registration
	body, err := io.ReadAll(io.LimitReader(r.Body, oauthMaxBody+1))
	if err != nil || len(body) > oauthMaxBody || json.Unmarshal(body, &in) != nil {
		writeOAuthErr(w, r, oerr(400, "invalid_client_metadata", "the body must be a JSON object of client metadata (at most 16 KiB)"))
		return
	}
	if err := checkMetadata(&in, false); err != nil {
		writeOAuthErr(w, r, err)
		return
	}
	id, err := auth.GenerateOAuthToken(clientPref)
	if err != nil {
		writeOAuthErr(w, r, err)
		return
	}
	c := oauthClient{ClientID: id.Secret, Kind: clientDynamic, Name: in.ClientName, ClientURI: in.ClientURI, LogoURI: in.LogoURI,
		RedirectURIs: in.RedirectURIs, GrantTypes: in.GrantTypes, AuthMethod: in.TokenEndpointAuthMethod}
	secret := ""
	if !c.public() {
		sec, err := auth.GenerateOAuthToken(secretPref)
		if err != nil {
			writeOAuthErr(w, r, err)
			return
		}
		secret, c.SecretHash = sec.Secret, sec.Hash
	}
	now := s.d.Clock.Now()
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if err := insertClient(ctx, tx, c, in.SoftwareID, in.SoftwareVersion, now); err != nil {
			return err
		}
		return s.d.Audit.Record(audit.WithActor(ctx, audit.System("identity.oauth")), tx, audit.Entry{Action: "identity.oauth.client_registered",
			Resource: "identity.oauth_client", ResourceID: c.ClientID, After: map[string]any{"client_name": c.Name, "kind": c.Kind,
				"redirect_hosts": redirectHosts(c.RedirectURIs), "token_endpoint_auth_method": c.AuthMethod, "software_id": in.SoftwareID}})
	})
	if err != nil {
		writeOAuthErr(w, r, err)
		return
	}
	out := map[string]any{"client_id": c.ClientID, "client_id_issued_at": now.Unix(), "client_name": c.Name,
		"redirect_uris": c.RedirectURIs, "grant_types": c.GrantTypes, "response_types": []string{"code"},
		"token_endpoint_auth_method": c.AuthMethod, "scope": strings.Join(OAuthScopes, " ")}
	if c.ClientURI != "" {
		out["client_uri"] = c.ClientURI
	}
	if c.LogoURI != "" {
		out["logo_uri"] = c.LogoURI
	}
	if secret != "" {
		out["client_secret"], out["client_secret_expires_at"] = secret, 0
	}
	writeOAuthJSON(w, http.StatusCreated, out)
}

func redirectHosts(uris []string) []string {
	var out []string
	for _, x := range uris {
		if u, err := url.Parse(x); err == nil && !slices.Contains(out, u.Host) {
			out = append(out, u.Host)
		}
	}
	return out
}

func insertClient(ctx context.Context, tx pgx.Tx, c oauthClient, softwareID, softwareVersion string, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO identity.oauth_clients (client_id, kind, client_name, client_uri, logo_uri, redirect_uris, grant_types,
			token_endpoint_auth_method, secret_hash, software_id, software_version, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$12)
		ON CONFLICT (client_id) DO UPDATE SET client_name=EXCLUDED.client_name, client_uri=EXCLUDED.client_uri, logo_uri=EXCLUDED.logo_uri,
			redirect_uris=EXCLUDED.redirect_uris, grant_types=EXCLUDED.grant_types, updated_at=EXCLUDED.updated_at
		WHERE identity.oauth_clients.kind = 'metadata_document'`,
		c.ClientID, c.Kind, c.Name, c.ClientURI, c.LogoURI, c.RedirectURIs, c.GrantTypes, c.AuthMethod, c.SecretHash, softwareID, softwareVersion, now)
	return err
}

const clientCols = `client_id, kind, client_name, client_uri, logo_uri, redirect_uris, grant_types, token_endpoint_auth_method, secret_hash,
	blocked_at IS NOT NULL, updated_at`

func scanClient(row pgx.Row) (oauthClient, error) {
	var c oauthClient
	err := row.Scan(&c.ClientID, &c.Kind, &c.Name, &c.ClientURI, &c.LogoURI, &c.RedirectURIs, &c.GrantTypes, &c.AuthMethod, &c.SecretHash,
		&c.Blocked, &c.UpdatedAt)
	return c, err
}

// errUnknownClient is returned for a client id that is neither registered nor a valid metadata document.
var errUnknownClient = errors.New("identity: unknown oauth client")

// isMetadataClientID reports a Client ID Metadata Document id: an https URL with a path.
func isMetadataClientID(id string) bool {
	u, err := url.Parse(id)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.Path != "" && u.Path != "/" && u.Fragment == "" && u.User == nil
}

// client loads a client: a registered one, or (client_metadata_documents on) the metadata document behind an https
// client id, fetched at most once a day per client and kept as a row.
func (s *service) client(ctx context.Context, id string) (oauthClient, error) {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 512 {
		return oauthClient{}, errUnknownClient
	}
	c, err := db.PlatformRead(ctx, s.d.DB, func(tx pgx.Tx) (oauthClient, error) {
		return scanClient(tx.QueryRow(ctx, `SELECT `+clientCols+` FROM identity.oauth_clients WHERE client_id=$1`, id))
	})
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return oauthClient{}, err
	}
	if !isMetadataClientID(id) {
		if !found {
			return oauthClient{}, errUnknownClient
		}
		return c, nil
	}
	if found && s.d.Clock.Now().Sub(c.UpdatedAt) < 24*time.Hour {
		return c, nil
	}
	if !s.oauthSettings(ctx).ClientMetadataDocuments {
		return oauthClient{}, errUnknownClient
	}
	fresh, err := s.fetchClientMetadata(ctx, id)
	if err != nil {
		if found { // the document is unreachable for now: keep the last good copy
			s.d.Log.Warn("identity: oauth client metadata refresh failed", "client_id", id, "err", err)
			return c, nil
		}
		return oauthClient{}, err
	}
	fresh.Blocked = c.Blocked
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if err := insertClient(ctx, tx, fresh, "", "", s.d.Clock.Now()); err != nil {
			return err
		}
		if found {
			return nil
		}
		return s.d.Audit.Record(audit.WithActor(ctx, audit.System("identity.oauth")), tx, audit.Entry{Action: "identity.oauth.client_registered",
			Resource: "identity.oauth_client", ResourceID: truncate(id, 200), After: map[string]any{"client_name": fresh.Name,
				"kind": clientMetadata, "redirect_hosts": redirectHosts(fresh.RedirectURIs)}})
	})
	return fresh, err
}

// fetchClientMetadata fetches and validates a Client ID Metadata Document (draft-ietf-oauth-client-id-metadata-
// document-00): through the SSRF-guarded client (public addresses only; http and private addresses only in dev and
// test), at most 32 KiB of JSON, whose client_id equals the URL exactly.
func (s *service) fetchClientMetadata(ctx context.Context, id string) (oauthClient, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, id, nil)
	if err != nil {
		return oauthClient{}, errUnknownClient
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.metadataHTTP().Do(req)
	if err != nil {
		return oauthClient{}, fmt.Errorf("%w: %v", errUnknownClient, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<10+1))
	if err != nil || resp.StatusCode != http.StatusOK || len(body) > 32<<10 {
		return oauthClient{}, fmt.Errorf("%w: status %d", errUnknownClient, resp.StatusCode)
	}
	var in registration
	if err := json.Unmarshal(body, &in); err != nil || in.ClientID != id {
		return oauthClient{}, fmt.Errorf("%w: the document's client_id must equal its URL", errUnknownClient)
	}
	if strings.TrimSpace(in.ClientName) == "" {
		return oauthClient{}, fmt.Errorf("%w: client_name is required", errUnknownClient)
	}
	if err := checkMetadata(&in, true); err != nil {
		return oauthClient{}, fmt.Errorf("%w: %v", errUnknownClient, err)
	}
	return oauthClient{ClientID: id, Kind: clientMetadata, Name: in.ClientName, ClientURI: in.ClientURI, LogoURI: in.LogoURI,
		RedirectURIs: in.RedirectURIs, GrantTypes: in.GrantTypes, AuthMethod: authNone, UpdatedAt: s.d.Clock.Now()}, nil
}

// metadataHTTP is the client metadata documents are fetched with (tests replace it).
func (s *service) metadataHTTP() *http.Client {
	if s.cimdHTTP != nil {
		return s.cimdHTTP
	}
	dev := s.d.Config.Env == config.EnvDev || s.d.Config.Env == config.EnvTest
	return commerce.SafeHTTPClient(5*time.Second, dev)
}

// authenticateClient checks the client's credentials at the token and revocation endpoints (RFC 6749 §2.3):
// HTTP Basic, or client_id (+ client_secret) in the form. A public client presents only its id.
func (s *service) authenticateClient(r *http.Request) (oauthClient, error) {
	id, secret, basic := r.BasicAuth()
	if basic {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id == "" {
		return oauthClient{}, oerr(401, "invalid_client", "client_id is required")
	}
	c, err := s.client(r.Context(), id)
	if errors.Is(err, errUnknownClient) {
		return oauthClient{}, oerr(401, "invalid_client", "unknown client")
	}
	if err != nil {
		return oauthClient{}, err
	}
	if c.Blocked {
		return oauthClient{}, oerr(401, "invalid_client", "this client has been blocked by Owletly")
	}
	if !c.public() {
		if secret == "" || subtle.ConstantTimeCompare([]byte(auth.HashAPIKey(secret)), []byte(c.SecretHash)) != 1 {
			return oauthClient{}, oerr(401, "invalid_client", "client authentication failed")
		}
	}
	return c, nil
}
