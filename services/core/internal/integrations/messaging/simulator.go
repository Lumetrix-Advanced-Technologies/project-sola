package messaging

import (
	"context"
	"strings"
	"sync"
	"time"
)

// MailSimulator captures mail in memory (dev and test). Real() is false: the notify module records the message
// as "simulated" and identity keeps showing one-time passwords to the operator (nothing reached a person).
// Addresses at "bounce.test" fail permanently and "tempfail.test" temporarily, so tests drive both paths.
type MailSimulator struct {
	mu   sync.Mutex
	sent []SimulatedEmail
	max  int
}

// SimulatedEmail is a captured message.
type SimulatedEmail struct {
	Email
	MessageID string
	At        time.Time
}

// NewMailSimulator keeps the last max messages (default 200).
func NewMailSimulator(max int) *MailSimulator {
	if max <= 0 {
		max = 200
	}
	return &MailSimulator{max: max}
}

// Name implements Mailer.
func (s *MailSimulator) Name() string { return ProviderSimulator }

// Real implements Mailer.
func (s *MailSimulator) Real() bool { return false }

// Send implements Mailer.
func (s *MailSimulator) Send(_ context.Context, e Email) (SendResult, error) {
	_, msgID, err := BuildMIME(e)
	if err != nil {
		return SendResult{}, err
	}
	switch DomainOf(e.To.Address) {
	case "bounce.test":
		return SendResult{}, Permanent("550", "5.1.1 mailbox does not exist (simulator)")
	case "tempfail.test":
		return SendResult{}, &tempError{"451 4.3.0 try again later (simulator)"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, SimulatedEmail{Email: e, MessageID: msgID, At: time.Now()})
	if len(s.sent) > s.max {
		s.sent = append([]SimulatedEmail(nil), s.sent[len(s.sent)-s.max:]...)
	}
	return SendResult{Transport: ProviderSimulator, MessageID: msgID}, nil
}

// Sent returns a copy of the captured messages, oldest first.
func (s *MailSimulator) Sent() []SimulatedEmail {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SimulatedEmail(nil), s.sent...)
}

// To returns the captured messages to addr (case-insensitive).
func (s *MailSimulator) To(addr string) []SimulatedEmail {
	var out []SimulatedEmail
	for _, m := range s.Sent() {
		if strings.EqualFold(m.To.Address, addr) {
			out = append(out, m)
		}
	}
	return out
}

// Reset forgets every captured message.
func (s *MailSimulator) Reset() {
	s.mu.Lock()
	s.sent = nil
	s.mu.Unlock()
}

type tempError struct{ msg string }

func (e *tempError) Error() string { return e.msg }
