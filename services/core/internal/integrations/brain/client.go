// Package brain is the owletly-brain integration kind (contract §8, §9): an
// HTTP client for the Python NLP/LLM service with a timeout and a local,
// deterministic heuristic fallback, so conversational flows keep working
// (degraded) when owletly-brain is not running.
//
// Owned by module closer. Consumers must not edit; request changes from the owner.
package brain

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
)

// Languages.
const (
	LangBengali  = "bn"
	LangEnglish  = "en"
	LangBanglish = "banglish"
	LangMixed    = "mixed"
)

// Intent is one of the intents (closed set, contract §9) below.
type Intent = string

// Intents (closed set, contract §9).
const (
	IntentGreeting       Intent = "greeting"
	IntentProductInquiry Intent = "product_inquiry"
	IntentPriceInquiry   Intent = "price_inquiry"
	IntentAvailability   Intent = "availability"
	IntentOrderIntent    Intent = "order_intent"
	IntentProvidePhone   Intent = "provide_phone"
	IntentProvideAddress Intent = "provide_address"
	IntentConfirmOrder   Intent = "confirm_order"
	IntentCancelOrder    Intent = "cancel_order"
	IntentOrderStatus    Intent = "order_status"
	IntentComplaint      Intent = "complaint"
	IntentHumanHandoff   Intent = "human_handoff"
	IntentSmalltalk      Intent = "smalltalk"
	IntentUnknown        Intent = "unknown"
)

// Providers reported in results.
const (
	ProviderBrain     = "owletly-brain"
	ProviderHeuristic = "core-heuristic" // local fallback in owletly-core
)

// UnderstandRequest is POST /v1/understand.
type UnderstandRequest struct {
	Text       string         `json:"text"`
	LocaleHint string         `json:"locale_hint,omitempty"`
	Context    map[string]any `json:"context,omitempty"`
}

// Entities extracted from a message.
type Entities struct {
	Phone        string   `json:"phone,omitempty"` // E.164
	Address      string   `json:"address,omitempty"`
	District     string   `json:"district,omitempty"`
	ProductCodes []string `json:"product_codes"`
	Quantity     *int     `json:"quantity,omitempty"`
	Size         string   `json:"size,omitempty"`
	Color        string   `json:"color,omitempty"`
}

// Sentiment is {label, score}; owletly-brain may also send a bare label string.
type Sentiment struct {
	Label string  `json:"label"` // positive | neutral | negative
	Score float64 `json:"score"` // [-1, 1]
}

// UnmarshalJSON accepts "negative" or {"label":"negative","score":-0.6}.
func (s *Sentiment) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &s.Label)
	}
	type plain Sentiment
	return json.Unmarshal(b, (*plain)(s))
}

// Understanding is the /v1/understand response.
type Understanding struct {
	Language       string    `json:"language"`
	NormalizedText string    `json:"normalized_text"`
	Intent         string    `json:"intent"`
	Confidence     float64   `json:"confidence"`
	Entities       Entities  `json:"entities"`
	Sentiment      Sentiment `json:"sentiment"`
	// SentimentScore is owletly-brain's separate score field (copied into
	// Sentiment.Score when the label arrived as a bare string).
	SentimentScore float64 `json:"sentiment_score,omitempty"`
	Provider       string  `json:"provider,omitempty"` // filled by the client
}

// Reply modes (owletly-brain ReplyRequest.mode).
const (
	ModeAuto     = "auto"     // LLM when owletly-brain has a provider, else templates
	ModeTemplate = "template" // deterministic templates only (tenant has not enabled the LLM, D-058)
	ModeLLM      = "llm"
)

// ReplyRequest is POST /v1/reply. Guardrail: the reply may only state
// prices/stock present in Facts.
type ReplyRequest struct {
	Intent   string         `json:"intent"`
	Language string         `json:"language"`
	Facts    map[string]any `json:"facts"`
	Persona  map[string]any `json:"persona,omitempty"`
	Message  string         `json:"message,omitempty"` // the customer's message, for tone
	Mode     string         `json:"mode,omitempty"`    // auto (default) | template | llm
	// WorkspaceID keys owletly-brain's per-workspace daily LLM budget (an opaque tenant id, never PII).
	// Empty: the call counts toward a shared "unknown workspace" budget.
	WorkspaceID string `json:"workspace_id,omitempty"`
	// Variant asks for Owletly's own model ("own", closer's flag closer.llm_variant; beta D5, D-1693). Empty: the base.
	// The brain serves it only while its adapter gate is open and says otherwise in VariantFallbackReason.
	Variant string `json:"variant,omitempty"`
}

// Reply is the /v1/reply response.
type Reply struct {
	Text                string   `json:"text"`
	Provider            string   `json:"provider"`
	Language            string   `json:"language,omitempty"`
	Model               string   `json:"model,omitempty"`
	FallbackReason      string   `json:"fallback_reason,omitempty"`
	GuardrailViolations []string `json:"guardrail_violations,omitempty"`
	// Variant is the variant that phrased it: own only when Owletly's own model wrote the text, else base (the base
	// chain or the templates). VariantFallbackReason says why own was asked for and did not phrase it
	// (own_model_not_served, own_model_gate_closed, own_model_failed), or template_path when the brain's routing
	// answered with the template and no model was asked. closer records both on the message, except template_path.
	Variant               string `json:"variant,omitempty"`
	VariantFallbackReason string `json:"variant_fallback_reason,omitempty"`
}

// Embeddings is the /v1/embed response.
type Embeddings struct {
	Model   string      `json:"model"`
	Dim     int         `json:"dim"`
	Vectors [][]float32 `json:"vectors"`
}

// VoiceScriptRequest is POST /v1/voice/script.
type VoiceScriptRequest struct {
	Order    map[string]any `json:"order"`
	Language string         `json:"language"`
}

// VoiceScript is the /v1/voice/script response.
type VoiceScript struct {
	Turns []string `json:"turns"`
	SSML  string   `json:"ssml"`
	// TurnDetails carries owletly-brain's structured turns (id, ssml, expected
	// DTMF, branching) when it sent objects; Turns always holds their text.
	TurnDetails []VoiceTurn `json:"turn_details,omitempty"`
	Language    string      `json:"language,omitempty"`
}

// VoiceTurn is one structured call-script turn from owletly-brain.
type VoiceTurn struct {
	ID       string            `json:"id"`
	Text     string            `json:"text"`
	SSML     string            `json:"ssml,omitempty"`
	Expect   map[string]any    `json:"expect,omitempty"`
	Next     map[string]string `json:"next,omitempty"`
	Reprompt string            `json:"reprompt,omitempty"`
	Outcome  string            `json:"outcome,omitempty"`
}

// UnmarshalJSON accepts turns as strings (heuristic / older brains) or as
// owletly-brain's objects {id, text, ssml, ...} (BUG: the plain []string decode
// failed on objects, silently forcing the heuristic script).
func (v *VoiceScript) UnmarshalJSON(b []byte) error {
	var raw struct {
		Turns       []json.RawMessage `json:"turns"`
		SSML        string            `json:"ssml"`
		Language    string            `json:"language"`
		TurnDetails []VoiceTurn       `json:"turn_details"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*v = VoiceScript{SSML: raw.SSML, Language: raw.Language, TurnDetails: raw.TurnDetails}
	for _, t := range raw.Turns {
		t = bytes.TrimSpace(t)
		if len(t) > 0 && t[0] == '"' {
			var s string
			if err := json.Unmarshal(t, &s); err != nil {
				return err
			}
			v.Turns = append(v.Turns, s)
			continue
		}
		var vt VoiceTurn
		if err := json.Unmarshal(t, &vt); err != nil {
			return err
		}
		v.Turns = append(v.Turns, vt.Text)
		v.TurnDetails = append(v.TurnDetails, vt)
	}
	return nil
}

// TranscribeRequest is POST /v1/stt (JSON form).
type TranscribeRequest struct {
	Audio       []byte `json:"-"`
	ContentType string `json:"content_type"`
	Language    string `json:"language"` // bn (default) | en
}

// Transcript is the /v1/stt response.
type Transcript struct {
	Text       string   `json:"text"`
	Language   string   `json:"language"`
	Confidence *float64 `json:"confidence,omitempty"`
	Provider   string   `json:"provider"`
}

// ErrSTTUnavailable means no speech-to-text is configured (owletly-brain answered
// 501, or OWLETLY_BRAIN_URL is empty): callers ask the customer to type instead.
var ErrSTTUnavailable = errors.New("brain: speech-to-text is not configured")

// Transcriber is implemented by brain clients that support /v1/stt. It is a
// separate interface so existing Client fakes keep compiling.
type Transcriber interface {
	Transcribe(ctx context.Context, req TranscribeRequest) (Transcript, error)
}

// Client is the brain API. The default implementation (New) never fails
// Understand/Reply/VoiceScript/Embed because of brain outages: it falls back
// to local heuristics and reports Provider = "core-heuristic".
type Client interface {
	Understand(ctx context.Context, req UnderstandRequest) (Understanding, error)
	Reply(ctx context.Context, req ReplyRequest) (Reply, error)
	Embed(ctx context.Context, texts []string) (Embeddings, error)
	VoiceScript(ctx context.Context, req VoiceScriptRequest) (VoiceScript, error)
	// Health returns nil when owletly-brain is reachable (ErrNotConfigured when no URL).
	Health(ctx context.Context) error
}

// ErrNotConfigured is returned by Health when OWLETLY_BRAIN_URL is empty.
var ErrNotConfigured = errors.New("brain: OWLETLY_BRAIN_URL not configured (local heuristics only)")

// DefaultReplyTimeout bounds POST /v1/reply. owletly-brain may phrase a reply with a CPU-served model or a chain of
// APIs and always answers within its own OWLETLY_BRAIN_LLM_DEADLINE_S (default 12 s), falling back to its template;
// this timeout must stay longer than that deadline, or core would drop brain's template for its own heuristic.
// The other calls (understand, embed, voice script) are deterministic and keep the short timeout.
const DefaultReplyTimeout = 15 * time.Second

// Option configures an HTTPClient.
type Option func(*HTTPClient)

// WithAPIKey sends the shared secret OWLETLY_BRAIN_API_KEY as "Authorization: Bearer <key>" on every call
// (owletly-brain requires it on /v1/* when it is set there; security.md §2.6). Empty = no header.
func WithAPIKey(key string) Option { return func(c *HTTPClient) { c.apiKey = strings.TrimSpace(key) } }

// LiveDataHeader marks a request as carrying real customer data (value "live").
const LiveDataHeader = "X-Owletly-Data"

// WithLiveData marks every request as real customer data (owletly-core runs OWLETLY_INTEGRATIONS_MODE=live; review
// 2026-12-08): owletly-brain then never hands it to an AI backend whose terms let it train on prompts (D-746), even
// when OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN was left on from the alpha.
func WithLiveData(live bool) Option { return func(c *HTTPClient) { c.liveData = live } }

// HTTPClient calls owletly-brain and falls back to heuristics on any error.
type HTTPClient struct {
	baseURL   string
	apiKey    string
	liveData  bool // WithLiveData
	http      *http.Client
	replyHTTP *http.Client // longer timeout: replies may be phrased by an LLM
	log       *slog.Logger
	local     *Heuristic

	llmMu sync.Mutex // ListingLLM's cached answer
	llmAt time.Time
	llmOn bool
}

// New returns a client for baseURL ("" = heuristics only). timeout bounds
// every call except POST /v1/reply (default 4s); replies use DefaultReplyTimeout,
// never less than timeout.
func New(baseURL string, timeout time.Duration, log *slog.Logger, opts ...Option) *HTTPClient {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	if log == nil {
		log = slog.Default()
	}
	c := &HTTPClient{baseURL: strings.TrimRight(baseURL, "/"), http: &http.Client{Timeout: timeout}, log: log, local: NewHeuristic()}
	c.replyHTTP = &http.Client{Timeout: max(timeout, DefaultReplyTimeout)}
	for _, o := range opts {
		o(c)
	}
	return c
}

// authorize adds the shared secret, when one is configured, and the live-data mark (WithLiveData).
func (c *HTTPClient) authorize(req *http.Request) {
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	if c.liveData {
		req.Header.Set(LiveDataHeader, "live")
	}
}

// DataPolicy is owletly-brain's report of the AI backends it may call whose terms let them train on prompts
// (GET /v1/info, data_policy; added 2026-12-08). Graduation reads it (platform/alpha BrainGate).
type DataPolicy struct {
	// AllowMayTrain: OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN is on (meant for the alpha's made-up data only).
	AllowMayTrain bool `json:"allow_may_train"`
	// MayTrainBackends are the configured backends with data_policy may_train (free tiers, some providers' terms).
	MayTrainBackends []string `json:"may_train_backends"`
	// LiveDataGuard: brain skips those backends for requests marked LiveDataHeader.
	LiveDataGuard bool `json:"live_data_guard"`
}

// DataPolicyReporter is implemented by HTTPClient (an optional capability: test doubles of Client need not).
type DataPolicyReporter interface {
	DataPolicy(ctx context.Context) (DataPolicy, error)
}

// ErrNoDataPolicy: owletly-brain answered GET /v1/info without a data policy (a version older than 2026-12-08).
var ErrNoDataPolicy = errors.New("brain: /v1/info has no data_policy (owletly-brain older than 2026-12-08)")

// DataPolicy implements DataPolicyReporter (GET /v1/info with the shared secret).
func (c *HTTPClient) DataPolicy(ctx context.Context) (DataPolicy, error) {
	var info struct {
		DataPolicy *DataPolicy `json:"data_policy"`
	}
	if err := c.info(ctx, &info); err != nil {
		return DataPolicy{}, err
	}
	if info.DataPolicy == nil {
		return DataPolicy{}, ErrNoDataPolicy
	}
	return *info.DataPolicy, nil
}

// Deployment is what owletly-brain reports it runs (GET /v1/info, deployment; beta D4): the server's AI profile, whether
// the self-hosted model is in its backend chain, and the newest committed model review for that profile
// (services/brain/scorecards, carried by the brain image). ops' System page shows it; closer's llm_enabled waits for
// a review that is accepted and valid (kb/runbooks/ai-models.md §4.6).
type Deployment struct {
	// AIProfile is OWLETLY_AI_PROFILE (deploy/ai/profiles, e.g. vps-16gb); "" = no local model (the 8 GB default).
	AIProfile string `json:"ai_profile" ts:"?"`
	// SelfHosted: the self-hosted model (llama.cpp on the private network) is a backend of the chain.
	SelfHosted bool `json:"selfhosted" ts:"?"`
	// ModelReview is nil when no review is committed for the profile.
	ModelReview *ModelReview `json:"model_review" ts:"?"`
}

// ModelReview is one committed review (services/brain/scorecards/<run>/REVIEW.md): never the rater's name.
type ModelReview struct {
	Run             string `json:"run"`    // the run folder, <YYYY-MM-DD>-<label>
	Status          string `json:"status"` // pending | accepted | rejected
	Valid           bool   `json:"valid"`  // the folder passes `python -m owletly_brain.scorecards check`
	Date            string `json:"date,omitempty"`
	Profile         string `json:"profile,omitempty"`
	ModelFile       string `json:"model_file,omitempty"`
	AcceptedReplies int    `json:"accepted_replies"`
	RejectedReplies int    `json:"rejected_replies"`
}

// Accepted reports a review that lets the model phrase replies for consenting workspaces on its profile.
func (r *ModelReview) Accepted() bool { return r != nil && r.Valid && r.Status == "accepted" }

// ReviewAccepted reports an accepted, valid review for the profile this server runs. A server without a profile (the
// 8 GB default: no local model) or a review of another profile never counts, whatever the brain sends.
func (d Deployment) ReviewAccepted() bool {
	return d.AIProfile != "" && d.ModelReview.Accepted() && d.ModelReview.Profile == d.AIProfile
}

// DeploymentReporter is implemented by HTTPClient (optional, like DataPolicyReporter).
type DeploymentReporter interface {
	Deployment(ctx context.Context) (Deployment, error)
}

// ErrNoDeployment: owletly-brain answered GET /v1/info without a deployment block (older than beta D4).
var ErrNoDeployment = errors.New("brain: /v1/info has no deployment (owletly-brain older than beta D4)")

// Deployment implements DeploymentReporter (GET /v1/info with the shared secret).
func (c *HTTPClient) Deployment(ctx context.Context) (Deployment, error) {
	var info struct {
		Deployment *Deployment `json:"deployment"`
	}
	if err := c.info(ctx, &info); err != nil {
		return Deployment{}, err
	}
	if info.Deployment == nil {
		return Deployment{}, ErrNoDeployment
	}
	return *info.Deployment, nil
}

// info decodes GET /v1/info into out.
func (c *HTTPClient) info(ctx context.Context, out any) error {
	if c.baseURL == "" {
		return ErrNotConfigured
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/info", nil)
	if err != nil {
		return ikit.SafeURLError(err)
	}
	c.authorize(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return ikit.SafeURLError(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return &httpStatusError{path: "/v1/info", status: resp.StatusCode, body: truncate(string(body), 200)}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("brain /v1/info: %w", err)
	}
	return nil
}

// httpStatusError is a non-2xx answer from owletly-brain.
type httpStatusError struct {
	path   string
	status int
	body   string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("brain %s: HTTP %d: %s", e.path, e.status, e.body)
}

func (c *HTTPClient) post(ctx context.Context, path string, in, out any) error {
	if c.baseURL == "" {
		return ErrNotConfigured
	}
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(b))
	if err != nil {
		return ikit.SafeURLError(err)
	}
	req.Header.Set("Content-Type", "application/json")
	c.authorize(req)
	client := c.http
	if path == "/v1/reply" {
		client = c.replyHTTP
	}
	resp, err := client.Do(req)
	if err != nil {
		return ikit.SafeURLError(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return &httpStatusError{path: path, status: resp.StatusCode, body: truncate(string(body), 200)}
	}
	return json.Unmarshal(body, out)
}

// Transcribe implements Transcriber. There is no local fallback: without a
// configured STT provider it returns ErrSTTUnavailable.
func (c *HTTPClient) Transcribe(ctx context.Context, req TranscribeRequest) (Transcript, error) {
	if len(req.Audio) == 0 {
		return Transcript{}, errors.New("brain: empty audio")
	}
	lang := req.Language
	if lang == "" {
		lang = LangBengali
	}
	ct := req.ContentType
	if ct == "" {
		ct = "audio/ogg"
	}
	var out Transcript
	err := c.post(ctx, "/v1/stt", map[string]any{"audio_base64": base64.StdEncoding.EncodeToString(req.Audio),
		"content_type": ct, "language": lang}, &out)
	var se *httpStatusError
	switch {
	case errors.Is(err, ErrNotConfigured):
		return Transcript{}, ErrSTTUnavailable
	case errors.As(err, &se) && se.status == http.StatusNotImplemented:
		return Transcript{}, ErrSTTUnavailable
	case err != nil:
		return Transcript{}, err
	}
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func (c *HTTPClient) fallback(op string, err error) {
	if !errors.Is(err, ErrNotConfigured) {
		c.log.Warn("brain: falling back to local heuristics", "op", op, "err", err)
	}
}

// Understand implements Client.
func (c *HTTPClient) Understand(ctx context.Context, req UnderstandRequest) (Understanding, error) {
	var out Understanding
	if err := c.post(ctx, "/v1/understand", req, &out); err != nil {
		c.fallback("understand", err)
		return c.local.Understand(ctx, req)
	}
	if out.Entities.ProductCodes == nil {
		out.Entities.ProductCodes = []string{}
	}
	if out.Sentiment.Score == 0 && out.SentimentScore != 0 {
		out.Sentiment.Score = out.SentimentScore
	}
	out.Provider = ProviderBrain
	return out, nil
}

// Reply implements Client.
func (c *HTTPClient) Reply(ctx context.Context, req ReplyRequest) (Reply, error) {
	var out Reply
	if err := c.post(ctx, "/v1/reply", req, &out); err != nil {
		c.fallback("reply", err)
		return c.local.Reply(ctx, req)
	}
	if out.Provider == "" {
		out.Provider = ProviderBrain
	}
	return out, nil
}

// Embed implements Client.
func (c *HTTPClient) Embed(ctx context.Context, texts []string) (Embeddings, error) {
	var out Embeddings
	if err := c.post(ctx, "/v1/embed", map[string]any{"texts": texts}, &out); err != nil {
		c.fallback("embed", err)
		return c.local.Embed(ctx, texts)
	}
	return out, nil
}

// VoiceScript implements Client.
func (c *HTTPClient) VoiceScript(ctx context.Context, req VoiceScriptRequest) (VoiceScript, error) {
	var out VoiceScript
	if err := c.post(ctx, "/v1/voice/script", req, &out); err != nil {
		c.fallback("voice_script", err)
		return c.local.VoiceScript(ctx, req)
	}
	return out, nil
}

// Health implements Client.
func (c *HTTPClient) Health(ctx context.Context) error {
	if c.baseURL == "" {
		return ErrNotConfigured
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/healthz", nil)
	if err != nil {
		return ikit.SafeURLError(err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return ikit.SafeURLError(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("brain /healthz: HTTP %d", resp.StatusCode)
	}
	return nil
}
