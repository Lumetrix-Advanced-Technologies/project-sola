package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// The live console stream (GET /v1/live/sessions/{id}/stream, Server-Sent Events).
//
// Every write to live.comments / live.claims / live.sessions stamps changed_at with the database clock
// (trigger live.touch_rev), so a connection can ask "what changed since T" with one clock across all API and
// worker instances. Changes made in this process wake the connection immediately through the in-process broker;
// changes made elsewhere (the worker processing comments, another API instance) are picked up by polling every
// stream_poll_ms. Because changed_at is taken before commit, a row can become visible slightly after a poll that
// already moved past it; every poll therefore re-reads an overlap window and drops (id, rev) pairs it already
// sent. The event id is the cursor (unix nanoseconds of the newest change sent): a reconnecting EventSource
// sends it back as Last-Event-ID and receives only newer changes (plus the overlap, which clients dedupe by
// id + rev).

// broker wakes stream connections of a session when this process changed it.
type broker struct {
	mu   sync.Mutex
	subs map[[2]uuid.UUID]map[chan struct{}]struct{}
}

func newBroker() *broker { return &broker{subs: map[[2]uuid.UUID]map[chan struct{}]struct{}{}} }

func (b *broker) subscribe(tenantID, sessionID uuid.UUID) (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	k := [2]uuid.UUID{tenantID, sessionID}
	b.mu.Lock()
	if b.subs[k] == nil {
		b.subs[k] = map[chan struct{}]struct{}{}
	}
	b.subs[k][ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs[k], ch)
		if len(b.subs[k]) == 0 {
			delete(b.subs, k)
		}
		b.mu.Unlock()
	}
}

// notify wakes every connection of the session (non-blocking; a pending wake-up is enough).
func (b *broker) notify(tenantID, sessionID uuid.UUID) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs[[2]uuid.UUID{tenantID, sessionID}] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (b *broker) connections() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, m := range b.subs {
		n += len(m)
	}
	return n
}

// streamOverlap is how far back each poll re-reads (covers commits that land after their changed_at).
const streamOverlap = 3 * time.Second

// streamBatch caps the rows sent per kind and poll (the next poll continues).
const streamBatch = 200

// Feed is one batch of changes (GET /sessions/{id}/feed and the SSE payloads).
type Feed struct {
	Session  *Session  `json:"session,omitempty"`
	Comments []Comment `json:"comments"`
	Claims   []Claim   `json:"claims"`
	Stats    *Stats    `json:"stats,omitempty"`
	Cursor   string    `json:"cursor"`
	More     bool      `json:"more"`
}

// encodeStreamCursor / decodeStreamCursor: unix nanoseconds of the DB clock.
func encodeStreamCursor(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }

func decodeStreamCursor(s string) (time.Time, bool, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}, false, apperr.BadRequest("invalid_cursor", "cursor must be the id of a previous stream event")
	}
	return time.Unix(0, n).UTC(), true, nil
}

// feedState tracks what one connection (or one feed call) has sent.
type feedState struct {
	cursor     time.Time            // newest changed_at sent
	sent       map[string]int       // "c:<id>" / "k:<id>" -> rev sent
	sentAt     map[string]time.Time // changed_at of the sent rev (pruning)
	sessionRev int
}

func newFeedState(since time.Time) *feedState {
	return &feedState{cursor: since, sent: map[string]int{}, sentAt: map[string]time.Time{}}
}

func (f *feedState) fresh(key string, rev int, at time.Time) bool {
	if r, ok := f.sent[key]; ok && r >= rev {
		return false
	}
	f.sent[key], f.sentAt[key] = rev, at
	if at.After(f.cursor) {
		f.cursor = at
	}
	return true
}

func (f *feedState) prune() {
	limit := f.cursor.Add(-2 * streamOverlap)
	for k, at := range f.sentAt {
		if at.Before(limit) {
			delete(f.sent, k)
			delete(f.sentAt, k)
		}
	}
}

// changes reads what changed in a session after the state's cursor (minus the overlap window).
func (s *service) changes(ctx context.Context, tenantID, sessionID uuid.UUID, fs *feedState, initial bool) (Feed, error) {
	var out Feed
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		sess, err := s.st.getSession(ctx, tx, sessionID, "")
		if err != nil {
			return err
		}
		if initial || sess.Rev != fs.sessionRev {
			if sess.Featured, err = s.st.listMappings(ctx, tx, sessionID); err != nil {
				return err
			}
			cfg, err := s.settings(ctx, tenantID)
			if err != nil {
				return err
			}
			sess.EffectiveLockTTLMinutes = int(cfg.lockTTL(sess) / time.Minute) // same as GET /sessions/{id}
			fs.sessionRev = sess.Rev
			out.Session = &sess
		}
		since := fs.cursor.Add(-streamOverlap)
		var comments []Comment
		var claims []Claim
		if fs.cursor.IsZero() {
			// first connection without a cursor: the most recent activity only (the console lists the rest)
			if comments, err = s.st.listComments(ctx, tx, commentFilter{SessionID: sessionID}, nil, 50, true); err != nil {
				return err
			}
			reverseComments(comments)
			if claims, err = s.st.listClaims(ctx, tx, claimFilter{SessionID: &sessionID}, nil, 50); err != nil {
				return err
			}
			reverseClaims(claims)
			now, err := s.st.dbNow(ctx, tx)
			if err != nil {
				return err
			}
			fs.cursor = now // later polls re-read from now - overlap (late commits)
		} else {
			if comments, err = s.st.commentsChangedSince(ctx, tx, sessionID, since, streamBatch); err != nil {
				return err
			}
			if claims, err = s.st.claimsChangedSince(ctx, tx, sessionID, since, streamBatch); err != nil {
				return err
			}
			out.More = len(comments) == streamBatch || len(claims) == streamBatch
		}
		out.Comments, out.Claims = []Comment{}, []Claim{}
		for _, c := range comments {
			if fs.fresh("c:"+c.ID.String(), c.Rev, c.changedAt) {
				out.Comments = append(out.Comments, c)
			}
		}
		for _, c := range claims {
			if fs.fresh("k:"+c.ID.String(), c.Rev, c.changedAt) {
				out.Claims = append(out.Claims, c)
			}
		}
		if initial || len(out.Comments) > 0 || len(out.Claims) > 0 || out.Session != nil {
			st, err := s.statsTx(ctx, tx, sess)
			if err != nil {
				return err
			}
			out.Stats = &st
		}
		return nil
	})
	fs.prune()
	out.Cursor = encodeStreamCursor(fs.cursor)
	return out, err
}

func reverseComments(c []Comment) {
	for i, j := 0, len(c)-1; i < j; i, j = i+1, j-1 {
		c[i], c[j] = c[j], c[i]
	}
}

func reverseClaims(c []Claim) {
	for i, j := 0, len(c)-1; i < j; i, j = i+1, j-1 {
		c[i], c[j] = c[j], c[i]
	}
}

// Feed returns the changes of a session after cursor (JSON polling alternative to the stream).
func (s *service) Feed(ctx context.Context, tenantID, sessionID uuid.UUID, cursor string) (Feed, error) {
	since, ok, err := decodeStreamCursor(cursor)
	if err != nil {
		return Feed{}, err
	}
	fs := newFeedState(since)
	return s.changes(ctx, tenantID, sessionID, fs, !ok)
}

// streamWriteGrace bounds one SSE write. The http.Server's WriteTimeout (60 s) is a deadline for the whole
// response, which would cut every stream after a minute; each write instead pushes the connection's write
// deadline this far ahead, so a healthy stream lives until stream_max_minutes and a stuck peer is still
// dropped.
const streamWriteGrace = 30 * time.Second

// sseWriter writes Server-Sent Events.
type sseWriter struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

// arm extends the write deadline before a write (no-op where unsupported, e.g. httptest recorders).
func (e sseWriter) arm() {
	if err := e.rc.SetWriteDeadline(time.Now().Add(streamWriteGrace)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		_ = err // the next write reports a broken connection
	}
}

func (e sseWriter) event(name, id string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	e.arm()
	var sb strings.Builder
	if id != "" {
		sb.WriteString("id: " + id + "\n")
	}
	sb.WriteString("event: " + name + "\n")
	sb.WriteString("data: ")
	sb.Write(b)
	sb.WriteString("\n\n")
	if _, err := e.w.Write([]byte(sb.String())); err != nil {
		return err
	}
	return e.flush()
}

func (e sseWriter) comment(text string) error {
	e.arm()
	if _, err := fmt.Fprintf(e.w, ": %s\n\n", text); err != nil {
		return err
	}
	return e.flush()
}

func (e sseWriter) flush() error {
	if err := e.rc.Flush(); err != nil && err != http.ErrNotSupported {
		return err
	}
	return nil
}

// streamOpts are per-connection options.
type streamOpts struct {
	Since        string
	SnapshotOnly bool
	RevealLinks  bool // the principal may see checkout links (live.session.manage)
}

// redactFeed blanks checkout links (bearer secrets) for principals that may not act on claims.
func redactFeed(f *Feed, reveal bool) {
	if !reveal {
		redactClaims(f.Claims, false)
	}
}

// Stream serves one SSE connection until the client goes away, the session ends (after a final batch) or
// stream_max_minutes elapse. Events: "snapshot" (first batch), "session", "comment", "claim", "stats", "end".
func (s *service) Stream(ctx context.Context, w http.ResponseWriter, tenantID, sessionID uuid.UUID, o streamOpts) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	since, hasCursor, err := decodeStreamCursor(o.Since)
	if err != nil {
		return err
	}
	fs := newFeedState(since)
	first, err := s.changes(ctx, tenantID, sessionID, fs, true) // 404 before any byte is written
	if err != nil {
		return err
	}
	redactFeed(&first, o.RevealLinks)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	out := sseWriter{w: w, rc: http.NewResponseController(w)}
	if s.m.streams != nil {
		s.m.streams.WithLabelValues().Inc()
		defer s.m.streams.WithLabelValues().Dec()
	}
	wake, unsubscribe := s.bus.subscribe(tenantID, sessionID)
	defer unsubscribe()

	out.arm()
	if _, err := fmt.Fprintf(w, "retry: %d\n\n", 3000); err != nil {
		return nil
	}
	if !hasCursor || o.SnapshotOnly {
		if err := out.event("snapshot", first.Cursor, first); err != nil {
			return nil
		}
	} else if err := s.sendBatch(out, first); err != nil {
		return nil
	}
	if o.SnapshotOnly {
		return nil
	}
	poll := time.NewTicker(time.Duration(cfg.StreamPollMS) * time.Millisecond)
	defer poll.Stop()
	beat := time.NewTicker(time.Duration(cfg.StreamHeartbeatSeconds) * time.Second)
	defer beat.Stop()
	deadline := time.NewTimer(time.Duration(cfg.StreamMaxMinutes) * time.Minute)
	defer deadline.Stop()
	// Ending a session commits the status first and releases locked claims (and re-freezes the stats
	// snapshot) in later transactions, so "end" is sent only after the session has been ended AND the stream
	// saw no further change for streamEndQuiet; a session that ended long before the connection ends at once.
	ended := first.Session != nil && first.Session.Status == SessionEnded
	var quietUntil time.Time
	if ended && (first.Session.EndedAt == nil || s.now().Sub(*first.Session.EndedAt) < streamEndSettled) {
		quietUntil = time.Now().Add(streamEndQuiet)
	}
	quietT := time.NewTimer(time.Hour)
	quietT.Stop()
	defer quietT.Stop()
	for {
		var quiet <-chan time.Time
		if ended {
			wait := time.Until(quietUntil)
			if wait <= 0 {
				_ = out.event("end", encodeStreamCursor(fs.cursor), map[string]any{"reason": "session_ended"})
				return nil
			}
			quietT.Reset(wait)
			quiet = quietT.C
		}
		select {
		case <-ctx.Done():
			return nil
		case <-deadline.C:
			_ = out.event("end", encodeStreamCursor(fs.cursor), map[string]any{"reason": "max_duration"})
			return nil
		case <-beat.C:
			if err := out.comment("keep-alive"); err != nil {
				return nil
			}
			continue
		case <-quiet:
			continue
		case <-wake:
		case <-poll.C:
		}
		quietT.Stop()
		f, err := s.changes(ctx, tenantID, sessionID, fs, false)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			s.d.Log.Warn("live: stream poll failed", "tenant_id", tenantID, "session_id", sessionID, "err", err)
			continue
		}
		redactFeed(&f, o.RevealLinks)
		if err := s.sendBatch(out, f); err != nil {
			return nil
		}
		changed := f.Session != nil || len(f.Comments) > 0 || len(f.Claims) > 0
		if f.Session != nil && f.Session.Status == SessionEnded {
			ended = true
		}
		if ended && changed {
			quietUntil = time.Now().Add(streamEndQuiet)
		}
	}
}

// streamEndQuiet is how long a stream keeps reading after its session ended without seeing a change
// (end-of-session releases commit after the status change); streamEndSettled is the age after which an
// ended session has nothing more to send.
const (
	streamEndQuiet   = 1500 * time.Millisecond
	streamEndSettled = time.Minute
)

func (s *service) sendBatch(out sseWriter, f Feed) error {
	if f.Session != nil {
		if err := out.event("session", f.Cursor, f.Session); err != nil {
			return err
		}
	}
	for _, c := range f.Comments {
		if err := out.event("comment", f.Cursor, c); err != nil {
			return err
		}
	}
	for _, c := range f.Claims {
		if err := out.event("claim", f.Cursor, c); err != nil {
			return err
		}
	}
	if f.Stats != nil {
		return out.event("stats", f.Cursor, f.Stats)
	}
	return nil
}
