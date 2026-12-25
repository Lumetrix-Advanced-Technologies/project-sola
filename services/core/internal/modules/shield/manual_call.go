package shield

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/telephony"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// The manual call queue (public beta, track D2; D-1683). shield.voice_enabled is off until a licensed SIP trunk exists
// (gate G2), so a voice_confirm order goes to manual review ("Needs your review" in the console): staff call the
// customer from their own phone (the normalised number, a tel: link) reading the Bangla script owletly-brain writes for
// the automated call (GET …/call-script, the same /v1/voice/script), then mark the call as confirmed, declined or no
// answer (POST …/manual-call). The result is a VoiceCall with provider "manual" that goes through the same state machine
// as an automated one (applyCallResultTx → afterCall): confirmed approves the order, declined cancels it, no answer
// waits in the queue for the next try (no automated call while voice is off) until voice_max_attempts, then
// voice_exhausted_action. A manual call uses no action tokens and no telephony.

// ProviderManual is the provider of a call staff placed themselves and marked.
const ProviderManual = "manual"

// Manual call results (POST /v1/shield/orders/{order_id}/manual-call).
const (
	ManualConfirmed = "confirmed"
	ManualDeclined  = "declined"
	ManualNoAnswer  = "no_answer"
)

// maxCallNote bounds the note staff may keep with a marked call.
const maxCallNote = 500

// ManualCallInput is the body of POST /v1/shield/orders/{order_id}/manual-call.
type ManualCallInput struct {
	Result string `json:"result"` // confirmed | declined | no_answer
	// Attempt is the attempt being marked: the verification's voice_attempts + 1 as staff saw it. A second request for
	// the same attempt (a double click, a retry after a lost answer without its Idempotency-Key) is refused with 409
	// attempt_already_marked instead of counting another unanswered call toward voice_max_attempts.
	Attempt int    `json:"attempt"`
	Note    string `json:"note"` // optional, what the customer said (kept as the call's transcript)
}

func (in *ManualCallInput) validate() error {
	in.Note = strings.TrimSpace(in.Note)
	var fes []apperr.FieldError
	switch in.Result {
	case ManualConfirmed, ManualDeclined, ManualNoAnswer:
	default:
		fes = append(fes, apperr.Field("result", "invalid", "result must be confirmed, declined or no_answer"))
	}
	if in.Attempt < 1 {
		fes = append(fes, apperr.Field("attempt", "required", "the attempt being marked (the verification's voice_attempts + 1)"))
	}
	if utf8.RuneCountInString(in.Note) > maxCallNote {
		fes = append(fes, apperr.Field("note", "too_long", fmt.Sprintf("at most %d characters", maxCallNote)))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid call result", fes...)
	}
	return nil
}

// telephonyResult is the provider result a marked call stands for.
func (in ManualCallInput) telephonyResult() telephony.Call {
	switch in.Result {
	case ManualConfirmed:
		return telephony.Call{Status: telephony.StatusCompleted, Outcome: telephony.OutcomeConfirmed, Transcript: in.Note}
	case ManualDeclined:
		return telephony.Call{Status: telephony.StatusCompleted, Outcome: telephony.OutcomeDeclined, Transcript: in.Note}
	}
	return telephony.Call{Status: telephony.StatusNoAnswer, Transcript: in.Note}
}

// unansweredReason names an inconclusive call in a review reason.
func unansweredReason(vc *VoiceCall) string {
	if vc.Provider == ProviderManual {
		return "no answer when the shop called"
	}
	return "no conclusive answer on the call"
}

// manualCallStates are the verification states a staff call may be recorded in: the order waits for the customer's
// answer (manual review, between automated attempts, or after the last one). Not while an automated call is ringing.
var manualCallStates = map[string]bool{StManualReview: true, StRetryWait: true, StVoicePending: true, StExhausted: true}

// markCalled records a call staff made themselves and applies its result like an automated one (see the file comment).
func (s *service) markCalled(ctx context.Context, tenantID, orderID uuid.UUID, in ManualCallInput) (Verification, error) {
	if err := in.validate(); err != nil {
		return Verification{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Verification{}, err
	}
	snap, err := s.orderOf(ctx, tenantID, orderID)
	if err != nil {
		return Verification{}, err
	}
	if snap.Status != contracts.StatusVoiceConfirming {
		return Verification{}, apperr.Conflict("not_voice_confirming",
			fmt.Sprintf("the order is %s: only an order waiting for its confirmation call can be marked as called", snap.Status))
	}
	actor := audit.ActorFrom(ctx)
	var out Verification
	var ended *VoiceCall
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		v, err := s.st.verification(ctx, tx, orderID, true)
		if err != nil {
			return err
		}
		switch {
		case v.State == StCalling:
			return apperr.Conflict("call_in_progress", "an automated confirmation call is in progress: wait for its result")
		case !manualCallStates[v.State]:
			return apperr.Conflict("not_callable", fmt.Sprintf("verification is %s", v.State))
		case in.Attempt != v.VoiceAttempts+1:
			return apperr.Conflict("attempt_already_marked", fmt.Sprintf("attempt %d was already recorded: the order has had %d call(s); "+
				"reload it and mark attempt %d", in.Attempt, v.VoiceAttempts, v.VoiceAttempts+1)).WithMeta("voice_attempts", v.VoiceAttempts)
		}
		now := s.now()
		script, _ := json.Marshal(map[string]any{"manual": true, "by": actor.ID, "language": cfg.VoiceLanguage})
		vc := VoiceCall{ID: ids.New(), VerificationID: v.ID, OrderID: v.OrderID, Attempt: v.VoiceAttempts + 1, Provider: ProviderManual,
			Status: CallQueued, Script: script, StartedAt: &now, CreatedAt: now}
		if err := s.st.insertCall(ctx, tx, tenantID, vc); err != nil {
			return err
		}
		// the call is the attempt in progress, as an automated one is while it rings (afterCall drives the state machine)
		v.Decision, v.VoiceAttempts, v.State, v.NextAttemptAt = contracts.DecisionVoiceConfirm, vc.Attempt, StCalling, nil
		if err := s.st.updateVerification(ctx, tx, &v, now); err != nil {
			return err
		}
		if ended, err = s.applyCallResultTx(ctx, tx, tenantID, cfg, vc.ID, in.telephonyResult(), 0); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.voice_call.marked", Resource: "shield.voice_call", ResourceID: vc.ID.String(),
			After: map[string]any{"order_id": orderID, "attempt": vc.Attempt, "result": in.Result, "note": in.Note != ""}, At: now}); err != nil {
			return err
		}
		out, err = s.st.verification(ctx, tx, orderID, false)
		return err
	})
	if err == nil && ended != nil {
		s.meterCall(ctx, tenantID, *ended) // a no-op for a manual call, kept for symmetry with applyCallResult
	}
	return out, err
}

// CallNumber is a customer's number ready to dial, normalised on the server (contracts.NormalizePhone, the rule shield
// uses everywhere): Phone in E.164 ("" when it is not a callable number), PhoneLocal the way it is dialled in the
// country (Bangladesh: 01XXXXXXXXX), TelURL the tel: link.
type CallNumber struct {
	Phone      string `json:"phone"`
	PhoneLocal string `json:"phone_local"`
	TelURL     string `json:"tel_url"`
}

// callNumber normalises a phone as an order stores it; ok is false when it is not a callable number.
func callNumber(raw string) (CallNumber, bool) {
	e164, err := contracts.NormalizePhone(raw)
	if err != nil {
		return CallNumber{}, false
	}
	n := CallNumber{Phone: e164, PhoneLocal: e164, TelURL: "tel:" + e164}
	if rest, ok := strings.CutPrefix(e164, "+880"); ok {
		n.PhoneLocal = "0" + rest
	}
	return n, true
}

// VerificationWithCall is a row of GET /v1/shield/verifications?include=call: a verification in manual review carries
// the customer's number to call (nil when the order has none, its personal data was erased, or the caller cannot see
// the order, e.g. another branch's).
type VerificationWithCall struct {
	Verification
	Call *CallNumber `json:"call,omitempty"`
}

// withCallNumbers adds the number to call to every row waiting in manual review (the console's review tab), read
// through sales as the caller (branch scope applies).
func (s *service) withCallNumbers(ctx context.Context, tenantID uuid.UUID, rows []Verification) []VerificationWithCall {
	out := make([]VerificationWithCall, len(rows))
	for i, v := range rows {
		out[i].Verification = v
		if v.State != StManualReview {
			continue
		}
		o, err := s.orderOf(ctx, tenantID, v.OrderID)
		if err != nil {
			if !expectedNoCall(err) && s.d.Log != nil {
				s.d.Log.Warn("shield: the order of a review row could not be read", "order_id", v.OrderID, "err", err)
			}
			continue
		}
		if n, ok := callNumber(o.Customer.Phone); ok {
			out[i].Call = &n
		}
	}
	return out
}

// expectedNoCall reports whether a review row's order read failed the way a list expects: the order is gone, or it is
// another branch's (sales answers a branch-scoped caller 403 branch_forbidden, httpx.BranchScope). The console's
// review tab refetches every 30 s, so neither is worth a warning.
func expectedNoCall(err error) bool {
	if apperr.IsNotFound(err) {
		return true
	}
	a := apperr.From(err)
	return a.Kind == apperr.KindForbidden && a.Code == "branch_forbidden"
}

// CallScript is GET /v1/shield/orders/{order_id}/call-script: what staff need to call the customer themselves.
type CallScript struct {
	OrderID uuid.UUID `json:"order_id"`
	// Phone, PhoneLocal and TelURL are the customer's number (CallNumber; empty when it is not a callable number).
	CallNumber
	Language string `json:"language"`
	// Turns are owletly-brain's call script (POST /v1/voice/script, the automated call's script) as text, in order.
	Turns []CallScriptTurn `json:"turns"`
}

// CallScriptTurn is one line staff read.
type CallScriptTurn struct {
	ID   string `json:"id,omitempty"`
	Text string `json:"text"`
}

func (s *service) callScript(ctx context.Context, tenantID, orderID uuid.UUID, lang string) (CallScript, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return CallScript{}, err
	}
	switch lang {
	case "":
		lang = "bn" // the script card is Bangla unless asked otherwise
	case "bn", "en":
	default:
		return CallScript{}, apperr.Invalid("invalid language", apperr.Field("language", "invalid", "language must be bn or en"))
	}
	o, err := s.orderOf(ctx, tenantID, orderID)
	if err != nil {
		return CallScript{}, err
	}
	out := CallScript{OrderID: orderID, Language: lang, Turns: []CallScriptTurn{}}
	out.CallNumber, _ = callNumber(o.Customer.Phone)
	cfg.VoiceLanguage = lang
	vs := s.voiceScript(ctx, tenantID, cfg, o)
	if len(vs.TurnDetails) > 0 {
		for _, t := range vs.TurnDetails {
			out.Turns = append(out.Turns, CallScriptTurn{ID: t.ID, Text: t.Text})
		}
	} else {
		for _, t := range vs.Turns {
			out.Turns = append(out.Turns, CallScriptTurn{Text: t})
		}
	}
	return out, nil
}

func (m *Module) markCalled(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	oid, err := httpx.URLParamUUID(r, "order_id")
	if err != nil {
		return err
	}
	var in ManualCallInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.markCalled(r.Context(), tid, oid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) getCallScript(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	oid, err := httpx.URLParamUUID(r, "order_id")
	if err != nil {
		return err
	}
	cs, err := m.svc.callScript(r.Context(), tid, oid, r.URL.Query().Get("language"))
	if err != nil {
		return err
	}
	return httpx.OK(w, cs)
}
