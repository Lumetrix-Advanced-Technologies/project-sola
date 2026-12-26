package gateway

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// SignatureHeader carries the result's signature (owletly-core ikit.SignatureHeader).
const SignatureHeader = "X-Owletly-Signature"

// Sign is the header value for body: sha256=hex(HMAC-SHA256(secret, body)).
func Sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func (g *Gateway) deliverAsync(id string) {
	g.bg.Add(1)
	go func() {
		defer g.bg.Done()
		g.deliver(id)
	}()
}

// deliver posts the final result to the call's callback URL, signed, retrying with backoff (owletly-core also polls
// GET /calls/{id}, so a result is never lost with the webhook). A 4xx other than 408/425/429 is final: the receiver
// refused this result and a retry would be refused the same way.
func (g *Gateway) deliver(id string) {
	for {
		rec, ok := g.store.get(id)
		if !ok || rec.Webhook.DeliveredAt != nil || rec.Webhook.GaveUp {
			return
		}
		attempt := rec.Webhook.Attempts
		if attempt > len(g.webhookBackoff) {
			_, _ = g.store.update(id, func(r *record) { r.Webhook.GaveUp = true })
			g.log.Warn("voice: result webhook not delivered, given up (core polls the result)", "call", id, "attempts", attempt)
			return
		}
		if attempt > 0 {
			select {
			case <-g.ctx.Done():
				return // the next start resumes it
			case <-time.After(g.webhookBackoff[attempt-1]):
			}
		}
		status, err := g.post(rec)
		now := g.now()
		_, _ = g.store.update(id, func(r *record) {
			r.Webhook.Attempts++
			switch {
			case err == nil && status/100 == 2:
				r.Webhook.DeliveredAt, r.Webhook.LastError = &now, ""
			case err != nil:
				r.Webhook.LastError = err.Error()
			default:
				r.Webhook.LastError = "HTTP " + strconv.Itoa(status)
				if status/100 == 4 && status != 408 && status != 425 && status != 429 {
					r.Webhook.GaveUp = true
				}
			}
		})
		if err == nil && status/100 == 2 {
			g.log.Info("voice: result webhook delivered", "call", id, "attempt", attempt+1)
			return
		}
		g.log.Warn("voice: result webhook failed", "call", id, "attempt", attempt+1, "status", status, "err", err)
	}
}

func (g *Gateway) post(rec record) (int, error) {
	body, err := json.Marshal(rec.Call)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(g.ctx, http.MethodPost, rec.Request.CallbackURL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "owletly-voice-gateway")
	req.Header.Set(SignatureHeader, Sign(g.cfg.WebhookSecret, body))
	req.Header.Set("X-Owletly-Delivery", fmt.Sprintf("%s.%d", rec.Call.ID, rec.Webhook.Attempts+1))
	resp, err := g.hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, nil
}
