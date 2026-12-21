// Owned by module shield. Consumers must not edit; request changes from the owner.

package telephony

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// Simulator is a deterministic, thread-safe, inspectable telephony gateway.
// PlaceCall returns status "queued"; GetCall / ResultWebhook return the final
// result, derived from the LAST DIGIT of the callee number:
//
//	0-4 completed+confirmed (DTMF 1) · 5 completed+declined (DTMF 2)
//	6 completed+address_changed (DTMF 3) · 7 no_answer · 8 busy · 9 failed
//
// Call ids are self-describing (SIMCALL-<queued unix base36>-<digit><hash6>), so
// GetCall also answers for calls placed by another process or before a restart.
//
// Overrides: SetOutcome(phone, status, outcome), FailWith(op, err).
type Simulator struct {
	name   string
	clk    clock.Clock
	secret string

	mu        sync.Mutex
	seq       int
	calls     map[string]*Call
	order     []string
	byRef     map[string]string
	overrides map[string][2]string
	failures  map[string]error
}

// NewSimulator builds a simulator.
func NewSimulator(cfg ikit.Config) *Simulator {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	name := cfg.Name
	if name == "" {
		name = ikit.SimulatorName
	}
	return &Simulator{name: name, clk: clk, secret: cfg.WebhookSecret, calls: map[string]*Call{}, byRef: map[string]string{},
		overrides: map[string][2]string{}, failures: map[string]error{}}
}

// Name implements Provider.
func (s *Simulator) Name() string { return s.name }

// FailWith makes op ("place", "get") fail until cleared with nil.
func (s *Simulator) FailWith(op string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.failures, op)
		return
	}
	s.failures[op] = err
}

// SetOutcome forces the result for calls to phone.
func (s *Simulator) SetOutcome(phone, status, outcome string) {
	s.mu.Lock()
	s.overrides[phone] = [2]string{status, outcome}
	s.mu.Unlock()
}

// Calls lists placed calls (with final results) in order.
func (s *Simulator) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Call, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, s.final(s.calls[id]))
	}
	return out
}

// PlaceCall implements Provider (idempotent per Ref).
func (s *Simulator) PlaceCall(ctx context.Context, req CallRequest) (Call, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["place"]; err != nil {
		return Call{}, err
	}
	if strings.TrimSpace(req.To) == "" {
		return Call{}, apperr.Invalid("invalid call", apperr.Field("to", "required", "callee number is required"))
	}
	if req.Ref != "" {
		if id, ok := s.byRef[req.Ref]; ok {
			return *s.calls[id], nil
		}
	}
	s.seq++
	now := s.clk.Now()
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d", req.Ref, req.To, s.seq)))
	id := fmt.Sprintf("SIMCALL-%s-%d%s", strconv.FormatInt(now.Unix(), 36), ikit.LastDigit(req.To), strings.ToUpper(hex.EncodeToString(sum[:3])))
	c := &Call{Provider: s.name, ID: id, Ref: req.Ref, To: req.To, Status: StatusQueued, QueuedAt: now}
	s.calls[id] = c
	s.order = append(s.order, id)
	if req.Ref != "" {
		s.byRef[req.Ref] = id
	}
	return *c, nil
}

// decodeCallID recovers the queue time and callee digit of a simulator call id.
func decodeCallID(id string) (time.Time, int, bool) {
	parts := strings.Split(id, "-")
	if len(parts) != 3 || parts[0] != "SIMCALL" || len(parts[2]) != 7 {
		return time.Time{}, 0, false
	}
	secs, err := strconv.ParseInt(parts[1], 36, 64)
	if err != nil || secs <= 0 || parts[2][0] < '0' || parts[2][0] > '9' {
		return time.Time{}, 0, false
	}
	return time.Unix(secs, 0).UTC(), int(parts[2][0] - '0'), true
}

func (s *Simulator) final(c *Call) Call {
	return s.finalDigit(c, ikit.LastDigit(c.To))
}

func (s *Simulator) finalDigit(c *Call, digit int) Call {
	out := *c
	status, outcome, dtmf := StatusCompleted, OutcomeConfirmed, "1"
	if o, ok := s.overrides[c.To]; ok && c.To != "" {
		status, outcome, dtmf = o[0], o[1], ""
		if outcome == OutcomeConfirmed {
			dtmf = "1"
		}
	} else {
		switch d := digit; {
		case d <= 4:
		case d == 5:
			outcome, dtmf = OutcomeDeclined, "2"
		case d == 6:
			outcome, dtmf = OutcomeAddressChanged, "3"
		case d == 7:
			status, outcome, dtmf = StatusNoAnswer, OutcomeNone, ""
		case d == 8:
			status, outcome, dtmf = StatusBusy, OutcomeNone, ""
		default:
			status, outcome, dtmf = StatusFailed, OutcomeNone, ""
		}
	}
	out.Status, out.Outcome, out.DTMF = status, outcome, dtmf
	ended := c.QueuedAt.Add(45 * time.Second)
	out.EndedAt = &ended
	if status == StatusCompleted {
		out.DurationSec = 38
		out.Transcript = map[string]string{OutcomeConfirmed: "ji, order confirm", OutcomeDeclined: "na, cancel korun",
			OutcomeAddressChanged: "confirm, kintu address change"}[outcome]
		if outcome == OutcomeAddressChanged {
			out.NewAddress = "House 12, Road 5, Dhanmondi, Dhaka"
		}
	}
	return out
}

// GetCall implements Provider (always returns the final simulated result).
func (s *Simulator) GetCall(ctx context.Context, callID string) (Call, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["get"]; err != nil {
		return Call{}, err
	}
	c, ok := s.calls[callID]
	if !ok {
		at, digit, dok := decodeCallID(callID)
		if !dok {
			return Call{}, apperr.NotFound("call", callID)
		}
		return s.finalDigit(&Call{Provider: s.name, ID: callID, Status: StatusQueued, QueuedAt: at}, digit), nil
	}
	return s.final(c), nil
}

// ResultWebhook builds the signed result webhook the gateway would POST.
func (s *Simulator) ResultWebhook(callID string) ([]byte, http.Header, error) {
	c, err := s.GetCall(context.Background(), callID)
	if err != nil {
		return nil, nil, err
	}
	body, _ := json.Marshal(c)
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	if s.secret != "" {
		h.Set(ikit.SignatureHeader, "sha256="+ikit.SignHex(s.secret, body))
	}
	return body, h, nil
}

// ParseResultWebhook implements Provider.
func (s *Simulator) ParseResultWebhook(body []byte, h http.Header) (Call, error) {
	if s.secret != "" && !ikit.VerifyHex(s.secret, body, h.Get(ikit.SignatureHeader)) {
		return Call{}, apperr.Unauthorized("invalid webhook signature")
	}
	var c Call
	if err := json.Unmarshal(body, &c); err != nil {
		return Call{}, apperr.BadRequest("invalid_payload", err.Error())
	}
	if c.ID == "" || c.Status == "" {
		return Call{}, apperr.BadRequest("invalid_payload", "id and status are required")
	}
	return c, nil
}

// AsSimulator returns p as *Simulator (tests).
func AsSimulator(p Provider) (*Simulator, error) {
	s, ok := p.(*Simulator)
	if !ok {
		return nil, errors.New("telephony: provider is not a simulator")
	}
	return s, nil
}
