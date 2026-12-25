// Package telephony is the outbound voice-call integration kind (contract §8):
// a generic SIP/PSTN gateway driven over HTTP, used for Bengali voice
// confirmation calls.
//
// Owned by module shield. Consumers must not edit; request changes from the owner.
package telephony

import (
	"context"
	"net/http"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
)

// Call statuses (transport level).
const (
	StatusQueued    = "queued"
	StatusRinging   = "ringing"
	StatusCompleted = "completed" // answered and finished
	StatusNoAnswer  = "no_answer"
	StatusBusy      = "busy"
	StatusFailed    = "failed"
	StatusVoicemail = "voicemail"
)

// Outcomes (conversation level, only for completed calls).
const (
	OutcomeConfirmed      = "confirmed"       // DTMF 1 / "ji, confirm"
	OutcomeDeclined       = "declined"        // DTMF 2 / cancel
	OutcomeAddressChanged = "address_changed" // confirmed, with another address (NewAddress, when speech captured it)
	OutcomeUnclear        = "unclear"
	OutcomeAgent          = "agent"        // the customer asked for a person from the shop (owletly-brain's script, key 3)
	OutcomeWrongPerson    = "wrong_person" // whoever answered said they are not the customer
	OutcomeNone           = ""
)

// CallRequest places a call.
type CallRequest struct {
	Ref            string   `json:"ref"` // e.g. "<order_id>:voice:1" (idempotency)
	To             string   `json:"to"`  // E.164
	From           string   `json:"from,omitempty"`
	Language       string   `json:"language"`        // "bn" | "en"
	Turns          []string `json:"turns,omitempty"` // script turns (from owletly-brain /v1/voice/script)
	SSML           string   `json:"ssml,omitempty"`
	CallbackURL    string   `json:"callback_url,omitempty"`
	MaxDurationSec int      `json:"max_duration_sec,omitempty"`
	// Script is owletly-brain's structured script (brain.VoiceScript.TurnDetails) for a gateway that walks it
	// (Owletly's voice gateway, services/telephony-gateway): say / ask / end turns, keys mapped to answers, the next
	// turn per answer and a closing outcome. Empty: the gateway reads Turns and asks for one key (1 / 2 / 3).
	Script []ScriptTurn `json:"script,omitempty"`
}

// ScriptTurn is one turn of a structured call script (owletly-brain /v1/voice/script, ai.md §8).
type ScriptTurn struct {
	ID       string            `json:"id"`
	Text     string            `json:"text"`
	SSML     string            `json:"ssml,omitempty"`
	Expect   map[string]any    `json:"expect,omitempty"` // {dtmf: {key: answer}, timeout_s, max_retries, ...}
	Next     map[string]string `json:"next,omitempty"`   // answer → turn id
	Reprompt string            `json:"reprompt,omitempty"`
	Outcome  string            `json:"outcome,omitempty"` // closing turns: confirmed | cancelled | address_change | wrong_person | agent | no_response
}

// Call is a placed call and (once finished) its result.
type Call struct {
	Provider    string     `json:"provider"`
	ID          string     `json:"id"`
	Ref         string     `json:"ref"`
	To          string     `json:"to"`
	Status      string     `json:"status"`
	Outcome     string     `json:"outcome,omitempty"`
	DTMF        string     `json:"dtmf,omitempty"`
	Transcript  string     `json:"transcript,omitempty"`
	NewAddress  string     `json:"new_address,omitempty"` // when Outcome = address_changed
	DurationSec int        `json:"duration_sec"`
	QueuedAt    time.Time  `json:"queued_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
}

// Provider is implemented by every telephony adapter.
type Provider interface {
	Name() string
	PlaceCall(ctx context.Context, req CallRequest) (Call, error)
	GetCall(ctx context.Context, callID string) (Call, error)
	// ParseResultWebhook verifies and parses a call-result webhook.
	ParseResultWebhook(body []byte, h http.Header) (Call, error)
}

// Factory builds an adapter.
type Factory func(cfg ikit.Config) (Provider, error)

var registry ikit.Registry[Factory]

// Register adds a live adapter factory.
func Register(name string, f Factory) { registry.Register(name, f) }

// Lookup finds an adapter factory.
func Lookup(name string) (Factory, bool) { return registry.Lookup(name) }

// Names lists registered adapters.
func Names() []string { return registry.Names() }

func init() {
	Register(ikit.SimulatorName, func(cfg ikit.Config) (Provider, error) { return NewSimulator(cfg), nil })
}
