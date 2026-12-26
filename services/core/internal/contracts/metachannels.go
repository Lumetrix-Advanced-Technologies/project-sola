// Owned by module closer. Consumers must not edit; request changes from the owner.
// Added 2026-12-04 for ADR-0025 §4 (one-click Meta connect); additive.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// MetaChannels is provided by closer: one-click connect of a seller's Facebook Pages, Instagram professional
// accounts (Facebook Login for Business) and WhatsApp Business numbers (Embedded Signup v4, Tech Provider) to
// owletly's Meta app. closer stores the tokens sealed (vault, one purpose per asset), subscribes the webhooks and
// fills its channel accounts, so the inbox, the AI agent, comment replies and broadcasts work without a pasted
// token. connect mounts the owner-facing API (/v1/connect/meta, ADR-0025 "Apps & channels") on this port.
//
// Nothing here ever returns a token: results carry hints, expiries and states only.
type MetaChannels interface {
	// MetaStatus lists the Meta logins and connected assets with their health.
	MetaStatus(ctx context.Context, tenantID uuid.UUID) (MetaConnectStatus, error)
	// StartMetaConnect opens a consent session (15 minutes, single use). Live: what the console's JS SDK needs
	// (app id, configuration id, Graph version); simulator: the TEST consent page URL.
	StartMetaConnect(ctx context.Context, tenantID uuid.UUID, in MetaStartInput) (MetaStart, error)
	// CompleteFacebook exchanges the Facebook Login for Business code and connects the granted Pages and their
	// Instagram accounts (all of them, or the ids given).
	CompleteFacebook(ctx context.Context, tenantID uuid.UUID, in MetaFacebookComplete) (MetaConnectStatus, error)
	// CompleteWhatsApp finishes Embedded Signup: code → business token, app subscribed to the WABA, number
	// registered for the Cloud API with its PIN (within Meta's 14-day window), channel account created.
	CompleteWhatsApp(ctx context.Context, tenantID uuid.UUID, in MetaWhatsAppComplete) (MetaConnectStatus, error)
	// ResubscribeMeta subscribes the app's webhooks again (one asset, or every active asset when assetID is nil).
	ResubscribeMeta(ctx context.Context, tenantID uuid.UUID, assetID *uuid.UUID) (MetaConnectStatus, error)
	// CheckMetaTokens checks token health (debug_token, expiry), re-derives page tokens from the login, re-seals
	// them with the current vault key and retries a pending WhatsApp registration.
	CheckMetaTokens(ctx context.Context, tenantID uuid.UUID, loginID *uuid.UUID) (MetaConnectStatus, error)
	// DisconnectMeta unsubscribes the webhooks, deletes the sealed tokens and disconnects the channel accounts
	// (one asset, one login with its assets, or everything). Conversations and orders stay.
	DisconnectMeta(ctx context.Context, tenantID uuid.UUID, in MetaDisconnectInput) (MetaConnectStatus, error)
	// SimulateMetaInbound posts a simulated, signed Meta webhook for a connected asset through closer's real
	// webhook path (simulator mode only).
	SimulateMetaInbound(ctx context.Context, tenantID uuid.UUID, in MetaSimulatedInbound) (MetaSimulatedResult, error)
}

// MetaKind is one of the meta connect kinds below.
type MetaKind = string

// Meta connect kinds.
const (
	MetaKindFacebook MetaKind = "facebook" // Pages + Instagram (Facebook Login for Business)
	MetaKindWhatsApp MetaKind = "whatsapp" // WhatsApp Embedded Signup v4
)

// MetaStartInput opens a consent session. ReturnURL is where the TEST consent page sends the owner back (the
// caller restricts it to the console origin).
type MetaStartInput struct {
	Kind      string `json:"kind"`
	ReturnURL string `json:"return_url,omitempty"`
	// PublicBaseURL is the public origin serving /public/v1 (connect's callback_base_url); the simulator's TEST
	// consent page is served there unless closer's meta_public_base_url overrides it.
	PublicBaseURL string `json:"public_base_url,omitempty"`
}

// MetaStart is what the console needs to run the consent step.
type MetaStart struct {
	Kind      MetaKind        `json:"kind"`
	Mode      IntegrationMode `json:"mode"` // simulator | live
	State     string          `json:"state"`
	ExpiresAt time.Time       `json:"expires_at"`
	// Simulator: the TEST consent page.
	ConsentURL string `json:"consent_url,omitempty"`
	// Live: FB.init / FB.login parameters (Facebook Login for Business with config_id, response_type=code,
	// override_default_response_type=true; WhatsApp: extras {setup: {}, featureType, sessionInfoVersion}).
	AppID        string         `json:"app_id,omitempty"`
	ConfigID     string         `json:"config_id,omitempty"`
	GraphVersion string         `json:"graph_version,omitempty"`
	LoginOptions map[string]any `json:"login_options,omitempty"`
}

// MetaFacebookComplete finishes the Pages / Instagram login. PageIDs / InstagramIDs narrow the granted assets
// (empty = every granted page and its linked Instagram account).
type MetaFacebookComplete struct {
	State        string   `json:"state"`
	Code         string   `json:"code"`
	PageIDs      []string `json:"page_ids,omitempty"`
	InstagramIDs []string `json:"instagram_ids,omitempty"`
}

// MetaWhatsAppComplete finishes Embedded Signup with the session info the JS SDK message event carried.
// PIN is the number's two-step verification PIN (6 digits); empty = owletly chooses one and keeps it sealed.
type MetaWhatsAppComplete struct {
	State         string `json:"state"`
	Code          string `json:"code"`
	WABAID        string `json:"waba_id"`
	PhoneNumberID string `json:"phone_number_id"`
	BusinessID    string `json:"business_id,omitempty"`
	PIN           string `json:"pin,omitempty"`
}

// MetaDisconnectInput selects what to disconnect (exactly one of AssetID, LoginID, All).
type MetaDisconnectInput struct {
	AssetID *uuid.UUID `json:"asset_id,omitempty"`
	LoginID *uuid.UUID `json:"login_id,omitempty"`
	All     bool       `json:"all,omitempty"`
	Reason  string     `json:"reason,omitempty"`
}

// MetaSimulatedInbound is a simulated customer message or comment.
type MetaSimulatedInbound struct {
	AssetID  uuid.UUID `json:"asset_id" ts:"!"`
	Kind     string    `json:"kind" ts:"'comment' | 'message'"` // message (default) | comment
	SenderID string    `json:"sender_id,omitempty"`
	Name     string    `json:"sender_name,omitempty"`
	Text     string    `json:"text" ts:"!"`
	AdID     string    `json:"ad_id,omitempty"` // a click-to-message ad referral
}

// MetaSimulatedResult reports what closer did with the simulated webhook.
type MetaSimulatedResult struct {
	Status         string     `json:"status"`
	Stored         int        `json:"stored"`
	Duplicates     int        `json:"duplicates"`
	Ignored        int        `json:"ignored"`
	ConversationID *uuid.UUID `json:"conversation_id,omitempty"`
	MessageID      string     `json:"provider_message_id"`
}

// MetaLogin is one Meta login (a Facebook Login for Business grant or a WhatsApp business token).
type MetaLogin struct {
	ID            uuid.UUID       `json:"id"`
	Kind          MetaKind        `json:"kind"`
	ExternalID    string          `json:"external_id"` // Meta user / system user id, or the WABA id
	Name          string          `json:"name"`
	BusinessID    string          `json:"business_id,omitempty"`
	Mode          IntegrationMode `json:"mode"`
	TokenType     string          `json:"token_type"`
	TokenHint     string          `json:"token_hint"`
	Scopes        []string        `json:"scopes"`
	ExpiresAt     *time.Time      `json:"expires_at,omitempty"`        // nil = never expires
	Status        string          `json:"status" ts:"MetaStatusValue"` // active | reauth_required | disconnected
	LastCheckedAt *time.Time      `json:"last_checked_at,omitempty"`
	LastError     string          `json:"last_error,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
}

// MetaAsset is a connected Page, Instagram account or WhatsApp number.
type MetaAsset struct {
	ID                uuid.UUID         `json:"id"`
	LoginID           uuid.UUID         `json:"login_id"`
	ChannelAccountID  *uuid.UUID        `json:"channel_account_id,omitempty"`
	Channel           string            `json:"channel" ts:"MetaChannel"` // messenger | instagram | whatsapp
	AccountID         string            `json:"account_id"`               // page id / Instagram account id / phone number id
	ParentID          string            `json:"parent_id,omitempty"`
	Name              string            `json:"name"`
	Info              map[string]string `json:"info,omitempty"` // username, display number, verified name, quality rating
	Status            string            `json:"status" ts:"MetaStatusValue"`
	TokenHint         string            `json:"token_hint"`
	TokenExpiresAt    *time.Time        `json:"token_expires_at,omitempty"`
	TokenValid        bool              `json:"token_valid"`
	TokenCheckedAt    *time.Time        `json:"token_checked_at,omitempty"`
	SubscribedFields  []string          `json:"subscribed_fields"`
	SubscriptionState string            `json:"subscription_state" ts:"MetaSubscriptionState"` // unknown | subscribed | partial | failed | unsubscribed
	RegistrationState string            `json:"registration_state" ts:"MetaRegistrationState"` // not_applicable | pending | registered | failed | expired
	RegisterBy        *time.Time        `json:"register_by,omitempty"`
	LastError         string            `json:"last_error,omitempty"`
	ReauthRequired    bool              `json:"reauth_required"`
}

// MetaCAPIStatus summarises Conversions API events (closer settings capi_mode, flag closer.capi).
type MetaCAPIStatus struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode" ts:"CAPIMode"` // off | meta_sources | all_orders
	Sent24h int    `json:"sent_24h"`
	Failed  int    `json:"failed_24h"`
	Pending int    `json:"pending"`
}

// MetaConnectStatus is the owner's view of Meta connect.
type MetaConnectStatus struct {
	Mode     IntegrationMode `json:"mode"`
	Enabled  bool            `json:"enabled"`   // flag closer.meta_connect
	AppReady bool            `json:"app_ready"` // live: owletly's Meta app is configured
	// AppSource says where owletly's Meta app comes from (added 2026-12-04): "platform_env" (the server environment's
	// OWLETLY_META_APP_ID / _APP_SECRET / _VERIFY_TOKEN, D-1676; the one source of the app's id and secret since
	// 2026-12-22, CRED-2), "closer_settings" (closer's meta_app_id setting: the public id alone, a development fallback
	// that is never ready without the environment) or "" (none). The sealed connect row of the pre-D-1676 flow
	// ("connect_app_credentials") is gone.
	AppSource    string         `json:"app_source,omitempty" ts:"'closer_settings' | 'platform_env'"`
	GraphVersion string         `json:"graph_version"` // pinned Graph API version
	Logins       []MetaLogin    `json:"logins"`
	Assets       []MetaAsset    `json:"assets"`
	CAPI         MetaCAPIStatus `json:"capi"`
	// Warnings of the call that produced this status (a page another workspace holds, a failed subscription, ...).
	Warnings []string `json:"warnings,omitempty"`
}

// --- Meta privacy (added 2026-12-05, owletly connect run 4) ------------------------------------------------------

// MetaPrivacy is provided by closer: the side of Meta's data deletion callback other modules and ops need.
type MetaPrivacy interface {
	// MetaUserHash is closer's HMAC of an app-scoped Facebook user id (the same value closer keeps on its data
	// deletion requests). Since 2026-12-05 it is keyed with OWLETLY_PII_PEPPER (ADR-0010) and a purpose label, not
	// with the Meta app secret, so rotating the app secret no longer breaks the match; closer still matches hashes
	// stored before (keyed with the app secret) as a fallback. connect stores it on Meta catalog connections so a
	// deletion request of that person can be matched without keeping the id. Error only for an invalid id.
	MetaUserHash(ctx context.Context, appScopedUserID string) (string, error)
	// MetaDataDeletions lists data deletion / deauthorize requests, newest first (ids, counters and workspace ids
	// only — never the Facebook user id). For the ops control plane; the caller authorises platform admins.
	MetaDataDeletions(ctx context.Context, q MetaDataDeletionQuery) ([]MetaDataDeletion, error)
}

// MetaDataDeletionQuery filters MetaPrivacy.MetaDataDeletions.
type MetaDataDeletionQuery struct {
	Status string     // received | completed | failed ("" = all)
	Code   string     // one confirmation code
	Before *time.Time // keyset: requested_at < Before
	Limit  int        // 1..200 (default 50)
}

// MetaDataDeletion is one Meta data deletion request as ops sees it.
type MetaDataDeletion struct {
	ID                 uuid.UUID   `json:"id"`
	ConfirmationCode   string      `json:"confirmation_code"`
	Kind               string      `json:"kind"`   // data_deletion | deauthorize
	Status             string      `json:"status"` // received | completed | failed
	WorkspaceIDs       []uuid.UUID `json:"workspace_ids"`
	Workspaces         int         `json:"workspaces"`
	LoginsErased       int         `json:"logins_erased"`
	AssetsDisconnected int         `json:"assets_disconnected"`
	// CatalogFlagged counts the Meta catalog connections (connect) of the same person flagged for review.
	CatalogFlagged int        `json:"catalog_flagged"`
	Attempts       int        `json:"attempts"`
	LastError      string     `json:"last_error,omitempty"`
	RequestedAt    time.Time  `json:"requested_at"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
}
