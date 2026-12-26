package connect

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// Account API keys (run 2): a single business may connect a platform whose Profile.APIKeyPaste is set (Whop Account
// API keys) by pasting the key instead of the consent flow. The key is checked against the platform (Account) before
// anything is stored, sealed by the vault exactly like an OAuth token, never returned (token hint only), and the
// connection is marked credential_kind api_key (no refresh; the owner revokes it in the platform's dashboard).

// APIKeyInput connects with a pasted account API key.
type APIKeyInput struct {
	Platform    commerce.Platform `json:"platform" ts:"!"`
	APIKey      string            `json:"api_key" ts:"!"`
	AccountID   string            `json:"account_id" ts:"!"` // the platform's business / account id (Whop biz_…; case-sensitive)
	DisplayName string            `json:"display_name,omitempty"`
	Settings    *SettingsPatch    `json:"settings,omitempty"`
}

// ConnectAPIKey creates a connection from a pasted account API key.
func (s *service) ConnectAPIKey(ctx context.Context, tid uuid.UUID, in APIKeyInput, actor string) (Connection, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return Connection{}, err
	}
	in.Platform = strings.ToLower(strings.TrimSpace(in.Platform))
	prof, err := profileOf(in.Platform)
	if err != nil {
		return Connection{}, err
	}
	if !prof.APIKeyPaste {
		return Connection{}, apperr.Unprocessable("api_key_not_supported", prof.Name+" connects through its consent page, not with a pasted key")
	}
	if !s.platformEnabled(ctx, tid, prof.Platform) {
		return Connection{}, apperr.Unavailable("platform_disabled", prof.Name+" is switched off by operations").WithMeta("platform", prof.Platform)
	}
	key := strings.TrimSpace(in.APIKey)
	acct := strings.TrimSpace(in.AccountID)
	var fes []apperr.FieldError
	if len(key) < 16 || len(key) > 500 || strings.ContainsAny(key, " \t\r\n") {
		fes = append(fes, apperr.Field("api_key", "invalid", "paste the account API key exactly as the platform shows it"))
	}
	if acct == "" && !s.d.Integr.Simulated() {
		fes = append(fes, apperr.Field("account_id", "required", "the platform's business / account id"))
	}
	if len(acct) > 200 || strings.ContainsAny(acct, " \t\r\n") {
		fes = append(fes, apperr.Field("account_id", "invalid", "an account id without spaces"))
	}
	if len(fes) > 0 {
		return Connection{}, apperr.Invalid("invalid API key connection", fes...)
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return Connection{}, err
	}
	var initial []byte
	if in.Settings != nil {
		if _, err := in.Settings.apply(defaultConnSettings(prof, cfg.DefaultBuffer), prof); err != nil {
			return Connection{}, err
		}
		initial, _ = json.Marshal(in.Settings)
	}
	if !s.d.Integr.Simulated() {
		if _, ok, err := s.appCreds(ctx, prof.Platform); err != nil {
			return Connection{}, err
		} else if !ok {
			return Connection{}, apperr.Unprocessable("live_gate_pending", prof.Name+" is not available yet: "+prof.LiveGate).WithMeta("platform", prof.Platform)
		}
	}
	g := commerce.Grant{AccessToken: key, AccountID: acct, Extra: map[string]string{"credential": "api_key"}}
	// the key must work for that account before anything is stored
	probe := Connection{Platform: prof.Platform, Settings: defaultConnSettings(prof, cfg.DefaultBuffer)}
	p, err := s.d.Integr.Commerce(prof.Platform, s.commerceConfig(ctx, probe, g))
	if err != nil {
		return Connection{}, apperr.Unprocessable("api_key_invalid", "the key was not accepted: "+apperr.From(err).Message)
	}
	info, err := p.Account(ctx)
	if err != nil {
		if apperr.HasCode(err, commerce.ErrUnauthorized.Code) {
			return Connection{}, apperr.Unprocessable("api_key_invalid", "the platform refused the key")
		}
		return Connection{}, err
	}
	if acct != "" && info.ExternalID != acct {
		return Connection{}, apperr.Unprocessable("api_key_account_mismatch", "the key belongs to another account than "+cleanText(acct, 60))
	}
	g.AccountID, g.AccountName = info.ExternalID, info.Name
	st := stateRow{ID: ids.New(), Platform: prof.Platform, DisplayName: cleanText(in.DisplayName, 120), Settings: initial, CreatedBy: actor}
	c, err := s.createConnection(ctx, tid, prof, st, g, "api_key")
	if err != nil {
		return Connection{}, err
	}
	s.afterConnect(ctx, tid, c)
	return s.Detail(ctx, tid, c.ID)
}

func (m *Module) connectAPIKey(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	var in APIKeyInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	c, err := m.svc.ConnectAPIKey(r.Context(), tid, in, audit.ActorFrom(r.Context()).String())
	return httpx.ReplyStatus(w, http.StatusCreated, c, err)
}
