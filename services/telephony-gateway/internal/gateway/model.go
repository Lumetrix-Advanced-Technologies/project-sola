// Package gateway is owletly-voice-gateway: the HTTP service owletly-core's telephony "gateway" adapter calls
// (services/core/internal/integrations/telephony/gateway.go), driving Asterisk over ARI.
//
//	POST /calls        Authorization: Bearer <OWLETLY_VOICE_GATEWAY_API_KEY>, Idempotency-Key: <ref>, body CallRequest
//	                   → 201 Call (queued); the same key again → 200 with that call; another body under it → 409
//	GET  /calls/{id}   → Call (core's poll when no webhook arrives)
//	result webhook     POST <callback_url>, body Call, X-Owletly-Signature: sha256=hex(HMAC-SHA256(webhook secret, body))
//	GET  /healthz      alive;  GET /readyz: ARI connected (and the trunk's state)
//
// A call: render every prompt (speech) into the media directory Asterisk mounts read-only, originate through the trunk into the Stasis application, and once the
// customer answers walk the script: owletly-brain's turns (say / ask / end, keys mapped to answers, reprompts and
// no-input branches) or, for a plain list of turns, read them and ask for one key (1 confirm, 2 cancel, 3 change the
// address). Hang up, record the result, sign and deliver it. Max duration, quiet hours, destination prefixes and
// call caps are enforced here as well as in core: the gateway is the last line before a real phone rings.
package gateway

import (
	"regexp"
	"time"
)

// Call statuses (owletly-core telephony.Status*).
const (
	StatusQueued    = "queued"
	StatusRinging   = "ringing"
	StatusCompleted = "completed"
	StatusNoAnswer  = "no_answer"
	StatusBusy      = "busy"
	StatusFailed    = "failed"
)

// Outcomes of a completed call (owletly-core telephony.Outcome*).
const (
	OutcomeConfirmed      = "confirmed"
	OutcomeDeclined       = "declined"
	OutcomeAddressChanged = "address_changed" // the customer wants another address (no new address without speech recognition)
	OutcomeAgent          = "agent"           // the customer asked for a person
	OutcomeWrongPerson    = "wrong_person"    // whoever answered is not the customer
	OutcomeUnclear        = "unclear"         // no usable answer (no key, hung up, max duration)
)

// Provider is the provider name the gateway reports.
const Provider = "owletly-voice"

// CallRequest is POST /calls (owletly-core telephony.CallRequest).
type CallRequest struct {
	Ref            string       `json:"ref"`
	To             string       `json:"to"`
	From           string       `json:"from,omitempty"`
	Language       string       `json:"language"`
	Turns          []string     `json:"turns,omitempty"`
	SSML           string       `json:"ssml,omitempty"`
	Script         []ScriptTurn `json:"script,omitempty"`
	CallbackURL    string       `json:"callback_url,omitempty"`
	MaxDurationSec int          `json:"max_duration_sec,omitempty"`
}

// ScriptTurn is one turn of owletly-brain's call script (/v1/voice/script, ai.md §8).
type ScriptTurn struct {
	ID       string            `json:"id"`
	Kind     string            `json:"kind,omitempty"` // say | ask | end; empty: inferred (outcome → end, expected keys → ask)
	Text     string            `json:"text"`
	SSML     string            `json:"ssml,omitempty"`
	Expect   *Expect           `json:"expect,omitempty"`
	Next     map[string]string `json:"next,omitempty"` // answer (yes, no, agent, no_input, default) → turn id
	Reprompt string            `json:"reprompt,omitempty"`
	Outcome  string            `json:"outcome,omitempty"` // closing turns: confirmed | cancelled | address_change | wrong_person | agent | no_response
}

// Expect is what an ask turn waits for.
type Expect struct {
	DTMF       map[string]string `json:"dtmf,omitempty"` // key → answer
	TimeoutS   int               `json:"timeout_s,omitempty"`
	MaxRetries int               `json:"max_retries,omitempty"`
}

func (t ScriptTurn) kind() string {
	switch {
	case t.Kind == "say" || t.Kind == "ask" || t.Kind == "end":
		return t.Kind
	case t.Outcome != "":
		return "end"
	case t.Expect != nil && len(t.Expect.DTMF) > 0:
		return "ask"
	}
	return "say"
}

// Call is a placed call and its result (owletly-core telephony.Call, plus what the gateway saw).
type Call struct {
	Provider    string     `json:"provider"`
	ID          string     `json:"id"`
	Ref         string     `json:"ref"`
	To          string     `json:"to"`
	Status      string     `json:"status"`
	Outcome     string     `json:"outcome,omitempty"`
	DTMF        string     `json:"dtmf,omitempty"` // the keys accepted as answers, in order
	DurationSec int        `json:"duration_sec"`   // answered time
	QueuedAt    time.Time  `json:"queued_at"`
	AnsweredAt  *time.Time `json:"answered_at,omitempty"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	Reason      string     `json:"reason,omitempty"`       // why a call failed or ended early (machine words)
	HangupCause int        `json:"hangup_cause,omitempty"` // Q.850 cause from the network, when one ended the call
	Played      []string   `json:"played,omitempty"`       // the prompts played, in order (turn ids)
	SpokenSec   float64    `json:"spoken_sec,omitempty"`   // seconds of script audio played to the customer
	TTS         string     `json:"tts,omitempty"`          // the speech provider that rendered the prompts
}

// Final reports whether a status is final.
func Final(status string) bool { return status != StatusQueued && status != StatusRinging }

var (
	e164Re     = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)
	callerIDRe = regexp.MustCompile(`^\+?[0-9]{3,20}$`)
	prefixRe   = regexp.MustCompile(`^\+[0-9]{1,14}$`)
	turnIDRe   = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	keyRe      = regexp.MustCompile(`^[0-9*#]$`)
	idemRe     = regexp.MustCompile(`^[\x21-\x7E]{1,200}$`)
)

// brainOutcome maps a closing turn's outcome to the gateway's.
func brainOutcome(o string) string {
	switch o {
	case "confirmed":
		return OutcomeConfirmed
	case "cancelled", "declined":
		return OutcomeDeclined
	case "address_change", "address_changed":
		return OutcomeAddressChanged
	case "wrong_person":
		return OutcomeWrongPerson
	case "agent":
		return OutcomeAgent
	}
	return OutcomeUnclear // no_response and anything unknown
}

// causeStatus maps the Q.850 cause of a call that ended before it was answered.
func causeStatus(cause int) string {
	switch cause {
	case 17, 21: // user busy; call rejected (the customer declined the ringing call)
		return StatusBusy
	case 0, 16, 18, 19, 31: // ended or timed out while ringing
		return StatusNoAnswer
	}
	return StatusFailed // unallocated number, no route, congestion, network out of order, ...
}
