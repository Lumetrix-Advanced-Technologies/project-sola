package connect

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
)

// metaAppPort implements contracts.MetaApp for platform meta_catalog: Owletly's one Meta app as the server environment
// holds it (OWLETLY_META_*, D-1676, through the integrations hub) with the configuration ids and the API version the
// operator keeps in connect (connect.set_app_extras), for the catalog login, one-click Pages / Instagram / WhatsApp
// connect, webhooks and the Conversions API. closer asks on every settings read, so the configuration is cached for
// metaAppTTL in this process and dropped when connect.set_app_extras changes it here; another process sees a change
// within metaAppTTL.
type metaAppPort struct{ s *service }

var _ contracts.MetaApp = metaAppPort{}

const metaAppTTL = 30 * time.Second

type metaAppCache struct {
	mu  sync.Mutex
	at  time.Time
	cfg contracts.MetaAppConfig
	ok  bool
}

func (c *metaAppCache) drop() {
	c.mu.Lock()
	c.at = time.Time{}
	c.mu.Unlock()
}

func (p metaAppPort) MetaAppConfig(ctx context.Context) (contracts.MetaAppConfig, bool, error) {
	s := p.s
	c := &s.metaApp
	now := time.Now()
	c.mu.Lock()
	if !c.at.IsZero() && now.Sub(c.at) < metaAppTTL {
		cfg, ok := c.cfg, c.ok
		c.mu.Unlock()
		return cfg, ok, nil
	}
	c.mu.Unlock()
	app, ok, err := s.appCreds(ctx, contracts.MetaAppPlatform)
	if err != nil {
		return contracts.MetaAppConfig{}, false, err
	}
	cfg := contracts.MetaAppConfig{}
	if gcfg, err := s.settings(ctx, uuid.Nil); err == nil {
		cfg.PublicBaseURL = strings.TrimRight(gcfg.CallbackBaseURL, "/")
	}
	if ok {
		cfg = contracts.MetaAppConfig{AppID: strings.TrimSpace(app.ClientID), AppSecret: app.ClientSecret,
			LoginConfigID: strings.TrimSpace(app.Extra["config_id"]), WhatsAppConfigID: strings.TrimSpace(app.Extra["whatsapp_config_id"]),
			VerifyToken: app.Extra["verify_token"], GraphVersion: strings.TrimSpace(app.APIVersion), PublicBaseURL: cfg.PublicBaseURL}
	}
	c.mu.Lock()
	c.at, c.cfg, c.ok = now, cfg, ok
	c.mu.Unlock()
	return cfg, ok, nil
}
