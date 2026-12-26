package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/patihash/owletly/telephony-gateway/internal/ari"
)

const maxBody = 256 << 10

// Handler is the gateway's HTTP API.
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /calls", g.authed(g.postCall))
	mux.HandleFunc("GET /calls/{id}", g.authed(g.getCall))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", g.readyz)
	return mux
}

type problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	RetryAt string `json:"retry_at,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, problem{Code: code, Message: msg})
}

func (g *Gateway) authed(h http.HandlerFunc) http.HandlerFunc {
	want := []byte("Bearer " + g.cfg.APIKey)
	return func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			fail(w, http.StatusUnauthorized, "unauthorized", "a valid bearer key is required")
			return
		}
		h(w, r)
	}
}

func (g *Gateway) getCall(w http.ResponseWriter, r *http.Request) {
	rec, ok := g.store.get(r.PathValue("id"))
	if !ok {
		fail(w, http.StatusNotFound, "not_found", "no such call")
		return
	}
	writeJSON(w, http.StatusOK, rec.Call)
}

func (g *Gateway) postCall(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Idempotency-Key")
	if !idemRe.MatchString(key) {
		fail(w, http.StatusBadRequest, "idempotency_key_required", "Idempotency-Key must be 1-200 visible ASCII characters")
		return
	}
	var req CallRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	if err := dec.Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "invalid_json", "the body must be one JSON call request")
		return
	}
	if req.Ref == "" {
		req.Ref = key
	}
	if req.Language == "" {
		req.Language = "bn"
	}
	if err := g.validate(&req); err != nil {
		fail(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	// The key names one call to one number. A retry may carry a re-rendered script (owletly-core asks the brain again
	// when its job retries), so only the destination and the ref decide a conflict: never a second call for one key.
	sum := sha256.Sum256([]byte(req.To + "\x00" + req.Ref))
	hash := hex.EncodeToString(sum[:])

	g.admit.Lock()
	defer g.admit.Unlock()
	existing, err := g.store.lookup(key, hash)
	switch {
	case errors.Is(err, errConflict):
		fail(w, http.StatusConflict, "idempotency_conflict", "this Idempotency-Key was used for a call to another number or ref")
		return
	case existing != nil:
		writeJSON(w, http.StatusOK, existing.Call)
		return
	}
	if status, p := g.refuse(r.Context(), req.To); p != nil {
		if p.Code == "busy" || p.Code == "daily_limit" || p.Code == "callee_limit" {
			w.Header().Set("Retry-After", "60")
		}
		writeJSON(w, status, p)
		return
	}
	now := g.now()
	rec := record{Call: Call{Provider: Provider, ID: newCallID(), Ref: req.Ref, To: req.To, Status: StatusQueued, QueuedAt: now},
		Key: key, Hash: hash, Request: req}
	if err := g.store.create(&rec); err != nil {
		g.log.Error("voice: the call could not be stored", "err", err)
		fail(w, http.StatusInternalServerError, "store_failed", "the call could not be recorded")
		return
	}
	g.start(rec)
	writeJSON(w, http.StatusCreated, rec.Call)
}

// refuse is every reason a new call is not placed now (nil = place it).
func (g *Gateway) refuse(ctx context.Context, to string) (int, *problem) {
	if g.stopping.Load() {
		return http.StatusServiceUnavailable, &problem{Code: "stopping", Message: "the gateway is shutting down"}
	}
	if !g.Ready() {
		return http.StatusServiceUnavailable, &problem{Code: "not_ready", Message: "the SIP engine is not connected"}
	}
	ectx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := g.eng.GetEndpoint(ectx, "PJSIP", g.cfg.Trunk); errors.Is(err, ari.ErrNotFound) {
		return http.StatusServiceUnavailable, &problem{Code: "trunk_not_configured", Message: "no SIP trunk is configured (OWLETLY_SIP_HOST)"}
	} else if err != nil {
		return http.StatusServiceUnavailable, &problem{Code: "not_ready", Message: "the SIP engine does not answer"}
	}
	now := g.now()
	if in, until := g.cfg.Quiet.Inside(now); in {
		return http.StatusUnprocessableEntity, &problem{Code: "quiet_hours", RetryAt: until.UTC().Format(time.RFC3339),
			Message: fmt.Sprintf("no calls during quiet hours (%s %s)", g.cfg.Quiet, g.cfg.Quiet.Loc)}
	}
	g.mu.Lock()
	active := len(g.active)
	g.mu.Unlock()
	if active >= g.cfg.MaxConcurrent {
		return http.StatusTooManyRequests, &problem{Code: "busy", Message: "every line is in use: retry shortly"}
	}
	all, toNumber := g.store.counts(now.Add(-24*time.Hour), to)
	if all >= g.cfg.MaxPerDay {
		return http.StatusTooManyRequests, &problem{Code: "daily_limit", Message: "the gateway's calls for the last 24 hours are used up (OWLETLY_VOICE_MAX_CALLS_PER_DAY)"}
	}
	if toNumber >= g.cfg.MaxPerNumber {
		return http.StatusTooManyRequests, &problem{Code: "callee_limit", Message: "this number was called too often in the last 24 hours"}
	}
	return 0, nil
}

func (g *Gateway) validate(req *CallRequest) error {
	if !e164Re.MatchString(req.To) {
		return errors.New("to must be an E.164 number (+8801711000000)")
	}
	allowed := false
	for _, p := range g.cfg.AllowedPrefixes {
		allowed = allowed || strings.HasPrefix(req.To, p)
	}
	if !allowed {
		return fmt.Errorf("to is outside the destinations this gateway calls (%s)", strings.Join(g.cfg.AllowedPrefixes, ", "))
	}
	if req.From != "" && !callerIDRe.MatchString(req.From) {
		return errors.New("from must be a number")
	}
	if req.Language != "bn" && req.Language != "en" {
		return errors.New("language must be bn or en")
	}
	if len(req.Ref) > 200 {
		return errors.New("ref is longer than 200 characters")
	}
	if req.MaxDurationSec < 0 || req.MaxDurationSec > 3600 {
		return errors.New("max_duration_sec must be 0-3600")
	}
	if req.CallbackURL != "" {
		if err := g.checkCallback(req.CallbackURL); err != nil {
			return err
		}
	}
	text := func(what, s string) error {
		if strings.TrimSpace(s) == "" {
			return fmt.Errorf("%s is empty", what)
		}
		if !utf8.ValidString(s) || utf8.RuneCountInString(s) > 1200 {
			return fmt.Errorf("%s must be valid text of at most 1200 characters", what)
		}
		return nil
	}
	switch {
	case len(req.Script) > 0:
		if len(req.Script) > 24 {
			return errors.New("script has more than 24 turns")
		}
		ids := map[string]bool{}
		for _, t := range req.Script {
			if !turnIDRe.MatchString(t.ID) || ids[t.ID] {
				return fmt.Errorf("script turn id %q is missing, malformed or repeated", t.ID)
			}
			ids[t.ID] = true
		}
		for _, t := range req.Script {
			if err := text("turn "+t.ID, t.Text); err != nil {
				return err
			}
			if len(t.SSML) > 8000 || (t.Reprompt != "" && text("reprompt of "+t.ID, t.Reprompt) != nil) {
				return fmt.Errorf("turn %s: ssml over 8000 bytes or a malformed reprompt", t.ID)
			}
			for answer, to := range t.Next {
				if len(answer) > 32 || (to != "" && !ids[to]) {
					return fmt.Errorf("turn %s: next[%q] names no turn of the script", t.ID, answer)
				}
			}
			if t.Expect != nil {
				for k, v := range t.Expect.DTMF {
					if !keyRe.MatchString(k) || len(v) > 32 {
						return fmt.Errorf("turn %s: expect.dtmf key %q", t.ID, k)
					}
				}
			}
		}
	case len(req.Turns) > 0:
		if len(req.Turns) > 24 {
			return errors.New("more than 24 turns")
		}
		for i, t := range req.Turns {
			if err := text("turn "+strconv.Itoa(i), t); err != nil {
				return err
			}
		}
	default:
		return errors.New("a call needs a script or turns")
	}
	return nil
}

func (g *Gateway) checkCallback(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || len(raw) > 2000 {
		return errors.New("callback_url must be an http(s) URL without credentials")
	}
	if len(g.cfg.CallbackHosts) == 0 {
		return nil
	}
	for _, h := range g.cfg.CallbackHosts {
		if strings.EqualFold(h, u.Host) || strings.EqualFold(h, u.Hostname()) {
			return nil
		}
	}
	return fmt.Errorf("callback_url's host %s is not one of OWLETLY_VOICE_CALLBACK_HOSTS", u.Hostname())
}

func (g *Gateway) readyz(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"ari": "disconnected", "trunk": "unknown"}
	status := http.StatusServiceUnavailable
	if g.Ready() {
		out["ari"], status = "connected", http.StatusOK
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if e, err := g.eng.GetEndpoint(ctx, "PJSIP", g.cfg.Trunk); errors.Is(err, ari.ErrNotFound) {
			out["trunk"] = "not_configured"
		} else if err == nil {
			out["trunk"] = e.State
		}
	}
	g.mu.Lock()
	out["active_calls"] = len(g.active)
	g.mu.Unlock()
	writeJSON(w, status, out)
}
