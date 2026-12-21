package httpx

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// Idempotency-Key handling (contract §10).
const (
	HeaderIdempotencyKey = "Idempotency-Key"
	HeaderReplayed       = "Idempotent-Replayed"
	IdempotencyTTL       = 24 * time.Hour
	maxIdempotencyKeyLen = 255
	maxStoredResponse    = 1 << 20
)

// replayHeaders are the response headers stored and replayed. Besides the representation headers they include
// the caching / privacy headers handlers set on public responses (checkout, play, try pages answer with
// Cache-Control: no-store, Referrer-Policy: no-referrer, …): a replay is served by this middleware without
// running the module's router, so a header not stored here would silently disappear from the replayed answer
// (found by the E2E suite: a replayed checkout submit — which carries the order's public status token — was
// cacheable). Per-request headers (X-Request-ID, rate-limit counters) are deliberately not replayed.
var replayHeaders = []string{"Content-Type", "Location", "Cache-Control", "Pragma", "Expires",
	"Referrer-Policy", "X-Content-Type-Options", "Content-Language"}

// noReplayMarker, stored among a response's replay headers (never a valid header name, so never replayed as one),
// marks a response that carried a one-time secret: its body was not stored (NoReplay).
const noReplayMarker = "!no-replay"

type noReplayKey struct{}

// noReplayFlag is set by NoReplay on the request being served by Idempotency.
type noReplayFlag struct{ set bool }

// NoReplay marks the response being written as one that carries a secret shown once (a new API key, a webhook
// signing secret, a session token, a temporary password): it is sent with Cache-Control: no-store, and the
// Idempotency layer stores neither its body nor anything that could reproduce it. A repeat of the request with the
// same Idempotency-Key is still not executed twice: it answers 409 idempotent_secret_not_replayable instead of
// the secret (2026-12-05 review: such bodies sat in plaintext in platform.idempotency_keys for 24 h and replayed).
// Call it before writing the response.
func NoReplay(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if f, ok := r.Context().Value(noReplayKey{}).(*noReplayFlag); ok {
		f.set = true
	}
}

// captureWriter tees the response so it can be stored.
type captureWriter struct {
	*statusWriter
	buf      bytes.Buffer
	overflow bool
}

func (w *captureWriter) Write(b []byte) (int, error) {
	if !w.overflow {
		if w.buf.Len()+len(b) > maxStoredResponse {
			w.overflow = true
			w.buf.Reset()
		} else {
			w.buf.Write(b)
		}
	}
	return w.statusWriter.Write(b)
}

type storedResponse struct {
	hash    string
	status  int
	body    []byte
	headers map[string]string
}

// Idempotency makes POST requests carrying an Idempotency-Key header
// replay-safe for 24h (platform.idempotency_keys):
//
//   - first request: the key is claimed, the handler runs and its response
//     (status < 500, except 429) is stored;
//   - repeat with the same key and identical method+path+body: the stored
//     response is replayed with "Idempotent-Replayed: true";
//   - same key, different request: 422 idempotency_key_reused;
//   - same key while the first is still running: 409 idempotency_in_progress;
//   - 5xx/429 responses release the key so the client can retry;
//   - a response marked NoReplay (it carries a one-time secret) is not stored: a repeat answers
//     409 idempotent_secret_not_replayable.
//
// Keys are scoped per tenant+principal (or per client IP on public routes).
// Requests without the header, and non-POST requests, pass through.
func Idempotency(database *db.DB, clk clock.Clock) Middleware {
	if clk == nil {
		clk = clock.Real{}
	}
	return func(next http.Handler) http.Handler {
		if database == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := strings.TrimSpace(r.Header.Get(HeaderIdempotencyKey))
			if r.Method != http.MethodPost || key == "" {
				next.ServeHTTP(w, r)
				return
			}
			if len(key) > maxIdempotencyKeyLen {
				Problem(w, r, apperr.BadRequest("invalid_idempotency_key", "Idempotency-Key must be at most 255 characters"))
				return
			}
			var body []byte
			if r.Body != nil {
				b, err := io.ReadAll(io.LimitReader(r.Body, MaxBodyBytes+1))
				if err != nil {
					Problem(w, r, apperr.BadRequest("invalid_body", "could not read request body"))
					return
				}
				if len(b) > MaxBodyBytes {
					Problem(w, r, apperr.BadRequest("body_too_large", "request body exceeds 1 MiB"))
					return
				}
				body = b
				r.Body = io.NopCloser(bytes.NewReader(b))
			}
			sum := sha256.Sum256([]byte(r.Method + " " + r.URL.Path + "?" + r.URL.RawQuery + "\n" + string(body)))
			hash := hex.EncodeToString(sum[:])
			scope := idempotencyScope(r.Context())
			ctx := r.Context()

			claimed, prev, err := claimIdempotencyKey(ctx, database, clk, scope, key, r, hash)
			if err != nil {
				Problem(w, r, err)
				return
			}
			if !claimed {
				switch {
				case prev.hash != hash:
					Problem(w, r, apperr.Unprocessable("idempotency_key_reused",
						"this Idempotency-Key was already used with a different request"))
				case prev.status == 0:
					Problem(w, r, apperr.Conflict("idempotency_in_progress",
						"a request with this Idempotency-Key is still being processed").WithMeta("retry_after", 1))
				case prev.headers[noReplayMarker] != "":
					Problem(w, r, apperr.Conflict("idempotent_secret_not_replayable",
						"this request already succeeded; its answer carried a secret that is shown only once and is not kept for "+
							"replay (the resource exists: revoke or rotate it to get a new secret)").WithMeta("status", prev.status))
				default:
					for k, v := range prev.headers {
						w.Header().Set(k, v)
					}
					w.Header().Set(HeaderReplayed, "true")
					w.WriteHeader(prev.status)
					_, _ = w.Write(prev.body)
				}
				return
			}

			flag := &noReplayFlag{}
			r = r.WithContext(context.WithValue(r.Context(), noReplayKey{}, flag))
			cw := &captureWriter{statusWriter: &statusWriter{ResponseWriter: w}}
			release := func() {
				_ = database.InPlatformTx(context.WithoutCancel(ctx), func(tx pgx.Tx) error {
					_, err := tx.Exec(ctx, `DELETE FROM platform.idempotency_keys WHERE scope=$1 AND key=$2`, scope, key)
					return err
				})
			}
			defer func() {
				if p := recover(); p != nil {
					release()
					panic(p)
				}
			}()
			next.ServeHTTP(cw, r)

			status := cw.status
			if status == 0 {
				status = http.StatusOK
			}
			if status >= 500 || status == http.StatusTooManyRequests || cw.overflow {
				release()
				return
			}
			hdrs := map[string]string{}
			for _, h := range replayHeaders {
				if v := cw.Header().Get(h); v != "" {
					hdrs[h] = v
				}
			}
			stored := cw.buf.Bytes()
			if flag.set && status < 400 { // a one-time secret: keep only that the request ran (never the body)
				hdrs = map[string]string{noReplayMarker: "secret"}
				stored = nil
			}
			hb, _ := json.Marshal(hdrs)
			err = database.InPlatformTx(context.WithoutCancel(ctx), func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `UPDATE platform.idempotency_keys SET status_code=$3, response_body=$4, response_headers=$5
					WHERE scope=$1 AND key=$2`, scope, key, status, stored, hb)
				return err
			})
			if err != nil {
				Log(ctx).Error("idempotency: store response", "err", err)
				release()
			}
		})
	}
}

func idempotencyScope(ctx context.Context) string {
	if p, ok := PrincipalFrom(ctx); ok {
		t := p.TenantID
		if t == uuid.Nil {
			return "platform:" + p.Subject()
		}
		return t.String() + ":" + p.Subject()
	}
	return "public:" + ClientIP(ctx)
}

// claimIdempotencyKey inserts the in-progress marker; when the key exists it
// returns the stored row instead. Expired keys are replaced.
func claimIdempotencyKey(ctx context.Context, database *db.DB, clk clock.Clock, scope, key string, r *http.Request, hash string) (bool, storedResponse, error) {
	now := clk.Now()
	var prev storedResponse
	claimed := false
	err := database.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM platform.idempotency_keys WHERE scope=$1 AND key=$2 AND expires_at <= $3`,
			scope, key, now); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO platform.idempotency_keys
			(scope, key, method, path, request_hash, status_code, created_at, expires_at)
			VALUES ($1,$2,$3,$4,$5,0,$6,$7) ON CONFLICT (scope, key) DO NOTHING`,
			scope, key, r.Method, RedactPath(r.URL.Path), hash, now, now.Add(IdempotencyTTL))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			claimed = true
			return nil
		}
		var hb []byte
		err = tx.QueryRow(ctx, `SELECT request_hash, status_code, coalesce(response_body, ''::bytea), response_headers
			FROM platform.idempotency_keys WHERE scope=$1 AND key=$2`, scope, key).Scan(&prev.hash, &prev.status, &prev.body, &hb)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.Conflict("idempotency_in_progress", "retry the request")
		}
		if err != nil {
			return err
		}
		_ = json.Unmarshal(hb, &prev.headers)
		return nil
	})
	return claimed, prev, err
}

// PruneIdempotencyKeys deletes expired keys (run periodically by the worker).
func PruneIdempotencyKeys(ctx context.Context, database *db.DB, now time.Time) (int64, error) {
	var n int64
	err := database.InPlatformTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM platform.idempotency_keys WHERE expires_at <= $1`, now)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}
