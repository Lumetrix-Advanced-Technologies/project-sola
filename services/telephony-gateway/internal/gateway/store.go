package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// record is what the store keeps of a call: the public Call, the request (its script and turns only until the call
// ends: the customer's name, items and address are not kept past the call), the idempotency key and the webhook's
// delivery state.
type record struct {
	Call    Call        `json:"call"`
	Key     string      `json:"idempotency_key"`
	Hash    string      `json:"request_hash"`
	Request CallRequest `json:"request"`
	Webhook webhookInfo `json:"webhook"`
}

type webhookInfo struct {
	Attempts    int        `json:"attempts"`
	DeliveredAt *time.Time `json:"delivered_at,omitempty"`
	GaveUp      bool       `json:"gave_up,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
}

var errConflict = errors.New("idempotency key reused with another request")

// Store holds the calls in memory and, with a directory, one JSON file per call (mode 0600, written atomically) so
// idempotency, polls and undelivered webhooks survive a restart. Records older than the retention go.
type Store struct {
	dir       string
	retention time.Duration
	now       func() time.Time

	mu    sync.Mutex
	recs  map[string]*record
	byKey map[string]string
}

// OpenStore loads dir ("" = memory only).
func OpenStore(dir string, retention time.Duration, now func() time.Time) (*Store, error) {
	s := &Store{dir: dir, retention: retention, now: now, recs: map[string]*record{}, byKey: map[string]string{}}
	if dir == "" {
		return s, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var r record
		if err := json.Unmarshal(b, &r); err != nil || r.Call.ID == "" {
			return nil, fmt.Errorf("store: %s is not a call record: %v", filepath.Base(f), err)
		}
		s.recs[r.Call.ID] = &r
		s.byKey[r.Key] = r.Call.ID
	}
	return s, nil
}

func (s *Store) path(id string) string { return filepath.Join(s.dir, id+".json") }

func (s *Store) persist(r *record) error {
	if s.dir == "" {
		return nil
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".call-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), s.path(r.Call.ID))
}

// lookup finds the call of an idempotency key: (nil, nil) when the key is new, errConflict when it was used for
// another request.
func (s *Store) lookup(key, hash string) (*record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.byKey[key]
	if !ok {
		return nil, nil
	}
	r := s.recs[id]
	if r.Hash != hash {
		return nil, errConflict
	}
	c := *r
	return &c, nil
}

// create stores a new record.
func (s *Store) create(r *record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byKey[r.Key]; ok {
		return errConflict
	}
	c := *r
	if err := s.persist(&c); err != nil {
		return err
	}
	s.recs[c.Call.ID] = &c
	s.byKey[c.Key] = c.Call.ID
	return nil
}

// get returns a copy of a record.
func (s *Store) get(id string) (record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.recs[id]
	if !ok {
		return record{}, false
	}
	return *r, true
}

// update changes a record and persists it.
func (s *Store) update(id string, fn func(*record)) (record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.recs[id]
	if !ok {
		return record{}, fmt.Errorf("store: no call %s", id)
	}
	c := *r
	fn(&c)
	if err := s.persist(&c); err != nil {
		return record{}, err
	}
	*r = c
	return c, nil
}

// list returns copies of the records that match, oldest first.
func (s *Store) list(match func(*record) bool) []record {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []record
	for _, r := range s.recs {
		if match == nil || match(r) {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Call.QueuedAt.Before(out[j].Call.QueuedAt) })
	return out
}

// counts are the calls queued since a time: all of them, and those to one number.
func (s *Store) counts(since time.Time, to string) (all, toNumber int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.recs {
		if r.Call.QueuedAt.Before(since) {
			continue
		}
		all++
		if r.Call.To == to {
			toNumber++
		}
	}
	return all, toNumber
}

// purge removes final records past the retention whose webhook is settled.
func (s *Store) purge() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := s.now().Add(-s.retention)
	n := 0
	for id, r := range s.recs {
		settled := r.Request.CallbackURL == "" || r.Webhook.DeliveredAt != nil || r.Webhook.GaveUp
		if !Final(r.Call.Status) || !settled || !r.Call.QueuedAt.Before(cut) {
			continue
		}
		if s.dir != "" {
			if err := os.Remove(s.path(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
				continue
			}
		}
		delete(s.byKey, r.Key)
		delete(s.recs, id)
		n++
	}
	return n
}

// maskPhone keeps a number's country and operator digits and its last two (logs never carry a whole number).
func maskPhone(p string) string {
	if len(p) <= 8 {
		return strings.Repeat("*", len(p))
	}
	return p[:6] + strings.Repeat("*", len(p)-8) + p[len(p)-2:]
}
