// Owned by module connect. Added 2026-12-04 (owletly connect follow-up: one Meta app configuration); additive.

package contracts

import (
	"context"

	"github.com/google/uuid"
)

// MetaApp is provided by connect: owletly's ONE Meta app. Its id, secret and webhook verify token come from the
// server environment (OWLETLY_META_APP_ID, OWLETLY_META_APP_SECRET, OWLETLY_META_VERIFY_TOKEN; D-1676, read once into
// the integrations hub, never stored in the database since CRED-2, 2026-12-22); the public configuration ids are the
// operator's, kept in connect with the action connect.set_app_extras for platform "meta_catalog" (extra config_id =
// the Facebook Login for Business configuration, extra whatsapp_config_id = the WhatsApp Embedded Signup
// configuration, api_version = the Graph version). closer reads it for one-click connect, webhook signatures and the
// Conversions API; its own meta_app_id setting remains only as the development fallback for the public id. In-process
// only: the secret is never returned by an API, logged or put in an event.
type MetaApp interface {
	// MetaAppConfig returns the configured app; ok is false when the operator has not set one (PublicBaseURL is
	// still filled).
	MetaAppConfig(ctx context.Context) (cfg MetaAppConfig, ok bool, err error)
}

// MetaAppConfig is owletly's Meta app.
type MetaAppConfig struct {
	AppID            string `json:"app_id"`
	AppSecret        string `json:"-"`
	LoginConfigID    string `json:"config_id,omitempty"`          // Facebook Login for Business (Pages, Instagram, catalog)
	WhatsAppConfigID string `json:"whatsapp_config_id,omitempty"` // WhatsApp Embedded Signup
	VerifyToken      string `json:"-"`                            // webhook verify token (App Dashboard → Webhooks)
	GraphVersion     string `json:"graph_version,omitempty"`      // api_version of the app credentials ("" = the pinned default)
	// PublicBaseURL is the public origin serving /public and /hooks (connect's callback_base_url); filled even when
	// no app is configured (ok false), e.g. for the data-deletion status page URL.
	PublicBaseURL string `json:"public_base_url,omitempty"`
}

// MetaAppPlatform is the connect platform whose app credentials hold owletly's Meta app.
const MetaAppPlatform = "meta_catalog"

// MetaCatalogReview is provided by connect (added 2026-12-05): closer's Meta data deletion job flags the Meta
// catalog connections granted by the same Facebook user (matched by MetaPrivacy.MetaUserHash) for an operator's
// review; the operator disconnects them (or clears the flag) with the action connect.resolve_privacy_review.
type MetaCatalogReview interface {
	// FlagMetaCatalogUser flags every live meta_catalog connection of userHash with ref (the request's confirmation
	// code) and returns them. Idempotent.
	FlagMetaCatalogUser(ctx context.Context, userHash, ref string) ([]ConnectionRef, error)
}

// ConnectionRef identifies a connect connection.
type ConnectionRef struct {
	TenantID     uuid.UUID `json:"tenant_id"`
	ConnectionID uuid.UUID `json:"connection_id"`
}
