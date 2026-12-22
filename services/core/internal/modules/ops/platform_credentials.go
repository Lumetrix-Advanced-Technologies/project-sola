package ops

import (
	"net/http"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// Platform credentials (D-1676): Owletly's own accounts at external providers live in the server environment as
// OWLETLY_<PROVIDER>_<FIELD> (template deploy/prod/.env.example §5.7, checked by deploy/prod/gen-secrets.sh --check),
// are read once at start into the integrations hub and are never stored or entered through ops. This read view shows
// their PRESENCE so an operator can see which provider is configured and which variable is still missing: names,
// set / unset, the last four characters of a set value (vault.Hint) and the whole value of public identifiers only
// (app ids, client ids, publishable keys, sender ids). A secret value never leaves the process.

// PlatformCredentialVariable is one OWLETLY_<PROVIDER>_<FIELD> variable.
type PlatformCredentialVariable struct {
	config.CredentialVariable
	Hint  string `json:"hint,omitempty"`  // ••••last4 of a set value
	Value string `json:"value,omitempty"` // public identifiers only
}

// PlatformCredentialProvider is one provider's section: configured when every required variable is set.
type PlatformCredentialProvider struct {
	Provider   string                       `json:"provider"`
	Configured bool                         `json:"configured"`
	Variables  []PlatformCredentialVariable `json:"variables"`
}

// PlatformCredentialsView answers GET /ops/v1/credentials (and its alias /ops/v1/platform-credentials).
type PlatformCredentialsView struct {
	Providers  []PlatformCredentialProvider `json:"providers"`
	Configured []string                     `json:"configured"` // provider names (sorted)
	Template   string                       `json:"template"`   // where the variables are documented
}

func (s *service) platformCredentialsView() PlatformCredentialsView {
	pc := s.d.Integr.Platform()
	out := PlatformCredentialsView{Providers: []PlatformCredentialProvider{}, Configured: pc.ConfiguredProviders(), Template: "deploy/prod/.env.example §5.7"}
	if out.Configured == nil {
		out.Configured = []string{}
	}
	for _, name := range config.CredentialProviders() {
		p := PlatformCredentialProvider{Provider: name, Configured: pc.Configured(name), Variables: []PlatformCredentialVariable{}}
		values := pc.SetValues(name) // every set variable, configured or not: a half-set provider shows its hints too
		for _, v := range pc.Variables(name) {
			pv := PlatformCredentialVariable{CredentialVariable: v}
			if v.Set {
				if val := values[v.Key]; val != "" {
					pv.Hint = vault.Hint(val)
					if v.Public {
						pv.Value = val
					}
				}
			}
			p.Variables = append(p.Variables, pv)
		}
		out.Providers = append(out.Providers, p)
	}
	return out
}

func (m *Module) platformCredentials(w http.ResponseWriter, r *http.Request) error {
	return httpx.OK(w, m.svc.platformCredentialsView())
}
