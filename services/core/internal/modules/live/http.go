package live

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// HTTP API (/v1/live). The tenant always comes from the credential. Checkout links are bearer secrets: they
// are shown only to principals holding live.session.manage (the people who act on claims); read-only roles see
// checkout_url "" (link_issued tells them a link exists).

func (m *Module) routes(r chi.Router) {
	read := httpx.Require(PermRead)
	manage := httpx.Require(PermSessionManage)

	r.With(read).Get("/sessions", httpx.H(m.listSessions))
	r.With(manage).Post("/sessions", httpx.H(m.createSession))
	r.With(read).Get("/sessions/{id}", httpx.H(m.getSession))
	r.With(manage).Patch("/sessions/{id}", httpx.H(m.updateSession))
	r.With(manage).Delete("/sessions/{id}", httpx.H(m.deleteSession))
	r.With(manage).Post("/sessions/{id}/start", httpx.H(m.startSession))
	r.With(manage).Post("/sessions/{id}/end", httpx.H(m.endSession))
	r.With(read).Get("/sessions/{id}/featured", httpx.H(m.getFeatured))
	r.With(manage).Put("/sessions/{id}/featured", httpx.H(m.setFeatured))
	r.With(manage).Post("/sessions/{id}/featured", httpx.H(m.addFeatured))
	r.With(manage).Delete("/sessions/{id}/featured/{code}", httpx.H(m.removeFeatured))
	r.With(read).Get("/sessions/{id}/comments", httpx.H(m.listSessionComments))
	r.With(manage).Post("/sessions/{id}/simulate-comment", httpx.H(m.simulateComment))
	r.With(manage).Post("/sessions/{id}/replay", httpx.H(m.replayComments))
	r.With(read).Get("/sessions/{id}/claims", httpx.H(m.listSessionClaims))
	r.With(read).Get("/sessions/{id}/stats", httpx.H(m.sessionStats))
	r.With(read).Get("/sessions/{id}/stream", httpx.H(m.stream))
	r.With(read).Get("/sessions/{id}/feed", httpx.H(m.feed))

	r.With(read).Get("/comments/{id}", httpx.H(m.getComment))
	r.With(manage).Post("/comments/{id}/claim", httpx.H(m.claimComment))

	r.With(read).Get("/claims", httpx.H(m.listClaims))
	r.With(read).Get("/claims/{id}", httpx.H(m.getClaim))
	r.With(manage).Post("/claims/{id}/release", httpx.H(m.releaseClaim))

	r.With(read).Get("/stats", httpx.H(m.overview))
	r.With(read).Get("/settings", httpx.H(m.getSettings))
	r.With(read).Post("/parse", httpx.H(m.parsePreview))
}

// getSettings returns the tenant's effective live settings (reply templates, keywords, lock TTL, stream
// tuning) for the console's read-only reference; secrets are reported as set / not set. Changes go through
// ops (manifest settings).
func (m *Module) getSettings(w http.ResponseWriter, r *http.Request) error {
	return httpx.Call(w, r, func(ctx context.Context, tid uuid.UUID) (SettingsView, error) {
		cfg, err := m.svc.settings(ctx, tid)
		return settingsViewOf(cfg), err
	})
}

// ---- helpers ----------------------------------------------------------------------------------

func canSeeLinks(r *http.Request) bool { return httpx.Check(r.Context(), PermSessionManage) == nil }

func redactClaim(c *Claim, reveal bool) {
	if c != nil && !reveal {
		c.CheckoutURL = ""
	}
}

func redactClaims(cs []Claim, reveal bool) {
	for i := range cs {
		redactClaim(&cs[i], reveal)
	}
}

func idParam(r *http.Request) (uuid.UUID, error) { return httpx.URLParamUUID(r, "id") }

func cursorOf(at time.Time, id uuid.UUID) pageCursor { return pageCursor{At: at, ID: id} }

func oneOf(field, v string, allowed []string) error {
	if v != "" && !slices.Contains(allowed, v) {
		return fieldErr(field, "invalid", field+" must be one of "+strings.Join(allowed, ", "))
	}
	return nil
}

// ---- sessions ---------------------------------------------------------------------------------

func (m *Module) listSessions(w http.ResponseWriter, r *http.Request) error {
	return httpx.ListPage(w, r, func(ctx context.Context, tid uuid.UUID, after *pageCursor, n int) ([]Session, error) {
		q := r.URL.Query()
		f := sessionFilter{Status: strings.TrimSpace(q.Get("status")), Platform: strings.TrimSpace(q.Get("platform")),
			Q: cleanText(q.Get("q"), 100)}
		if err := oneOf("status", f.Status, []string{SessionScheduled, SessionLive, SessionEnded}); err != nil {
			return nil, err
		}
		if err := oneOf("platform", f.Platform, []string{PlatformFacebook, PlatformInstagram}); err != nil {
			return nil, err
		}
		return m.svc.ListSessions(ctx, tid, f, after, n)
	}, func(s Session) pageCursor { return cursorOf(s.CreatedAt, s.ID) })
}

func (m *Module) createSession(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateSession)
}

func (m *Module) getSession(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetSession)
}

func (m *Module) updateSession(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateSession)
}

func (m *Module) deleteSession(w http.ResponseWriter, r *http.Request) error {
	return httpx.DoID(w, r, m.svc.DeleteSession)
}

func (m *Module) startSession(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.StartSession)
}

func (m *Module) endSession(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in struct {
		ReleaseLocked *bool `json:"release_locked"`
	}
	if err := httpx.DecodeOptional(r, &in); err != nil {
		return err
	}
	res, err := m.svc.EndSession(r.Context(), tid, id, in.ReleaseLocked)
	return httpx.Reply(w, res, err)
}

func (m *Module) getFeatured(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	s, err := m.svc.GetSession(r.Context(), tid, id)
	return httpx.Reply(w, map[string]any{"data": s.Featured, "current_code": s.CurrentCode}, err)
}

func (m *Module) setFeatured(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in struct {
		Featured []FeaturedInput `json:"featured"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	s, err := m.svc.SetFeatured(r.Context(), tid, id, in.Featured)
	return httpx.Reply(w, s, err)
}

func (m *Module) addFeatured(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.AddFeatured)
}

func (m *Module) removeFeatured(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, func(ctx context.Context, tid, id uuid.UUID) (Session, error) {
		return m.svc.RemoveFeatured(ctx, tid, id, chi.URLParam(r, "code"))
	})
}

// ---- comments ---------------------------------------------------------------------------------

func (m *Module) listSessionComments(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	limit, after, err := httpx.PageAfter[pageCursor](r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := commentFilter{SessionID: id, Action: strings.TrimSpace(q.Get("action")), Author: cleanText(q.Get("author_id"), 128)}
	if err := oneOf("action", f.Action, CommentActions); err != nil {
		return err
	}
	order := strings.TrimSpace(q.Get("order"))
	if err := oneOf("order", order, []string{"asc", "desc"}); err != nil {
		return err
	}
	list, err := m.svc.ListComments(r.Context(), tid, f, after, limit+1, order != "asc")
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(list, limit, func(c Comment) any { return cursorOf(c.CreatedAt, c.ID) }))
}

func (m *Module) getComment(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, func(ctx context.Context, tid, id uuid.UUID) (ProcessResult, error) {
		res, err := m.svc.result(ctx, tid, id)
		redactClaim(res.Claim, canSeeLinks(r))
		return res, err
	})
}

func (m *Module) simulateComment(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusCreated, m.svc.Simulate)
}

func (m *Module) claimComment(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusCreated, m.svc.ClaimComment)
}

func (m *Module) replayComments(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in struct {
		Limit int `json:"limit"`
	}
	if err := httpx.DecodeOptional(r, &in); err != nil {
		return err
	}
	res, err := m.svc.replay(r.Context(), tid, id, in.Limit)
	return httpx.Reply(w, res, err)
}

// ---- claims -----------------------------------------------------------------------------------

// claimsPage lists claims under f (a session's, or every session's), the checkout links redacted for read-only roles.
func (m *Module) claimsPage(w http.ResponseWriter, r *http.Request, f claimFilter) error {
	return httpx.ListPage(w, r, func(ctx context.Context, tid uuid.UUID, after *pageCursor, n int) ([]Claim, error) {
		f.Status = strings.TrimSpace(r.URL.Query().Get("status"))
		if err := oneOf("status", f.Status, ClaimStatuses); err != nil {
			return nil, err
		}
		var err error
		if f.ContactID, err = httpx.QueryUUID(r, "contact_id"); err != nil {
			return nil, err
		}
		if f.ProductID, err = httpx.QueryUUID(r, "product_id"); err != nil {
			return nil, err
		}
		list, err := m.svc.ListClaims(ctx, tid, f, after, n)
		redactClaims(list, canSeeLinks(r))
		return list, err
	}, func(c Claim) pageCursor { return cursorOf(c.CreatedAt, c.ID) })
}

func (m *Module) listSessionClaims(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	return m.claimsPage(w, r, claimFilter{SessionID: &id})
}

func (m *Module) listClaims(w http.ResponseWriter, r *http.Request) error {
	sid, err := httpx.QueryUUID(r, "session_id")
	if err != nil {
		return err
	}
	return m.claimsPage(w, r, claimFilter{SessionID: sid})
}

func (m *Module) getClaim(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, func(ctx context.Context, tid, id uuid.UUID) (Claim, error) {
		c, err := m.svc.GetClaim(ctx, tid, id)
		redactClaim(&c, canSeeLinks(r))
		return c, err
	})
}

func (m *Module) releaseClaim(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := httpx.DecodeOptional(r, &in); err != nil {
		return err
	}
	c, err := m.svc.ReleaseClaim(r.Context(), tid, id, in.Reason)
	return httpx.Reply(w, c, err)
}

// ---- stats, stream, parser --------------------------------------------------------------------

func (m *Module) sessionStats(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.Stats)
}

func (m *Module) overview(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	q := r.URL.Query()
	to := m.svc.now()
	from := to.Add(-30 * 24 * time.Hour)
	// a business date is a day of the workspace's zone (D-024, BUG-1043; Asia/Dhaka while it cannot be read, and the
	// answer's timezone says which was used)
	zone, loc, zerr := contracts.WorkspaceZone(r.Context(), m.deps.Ports, tid)
	if zerr != nil && ports.Has[contracts.Workspace](m.deps.Ports) {
		m.deps.Log.Warn("live: workspace time zone unavailable; dates read as Dhaka days", "tenant_id", tid, "err", zerr)
	}
	parse := func(name string, dst *time.Time) error {
		v := strings.TrimSpace(q.Get(name))
		if v == "" {
			return nil
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			*dst = t
			return nil
		}
		if d, err := clock.ParseDateIn(v, loc); err == nil {
			if name == "to" {
				d = d.AddDate(0, 0, 1) // inclusive business date
			}
			*dst = d
			return nil
		}
		return fieldErr(name, "invalid", name+" must be RFC 3339 or YYYY-MM-DD")
	}
	if err := parse("from", &from); err != nil {
		return err
	}
	if err := parse("to", &to); err != nil {
		return err
	}
	if !from.Before(to) || to.Sub(from) > 366*24*time.Hour {
		return fieldErr("from", "invalid_range", "from must be before to and the range at most 366 days")
	}
	o, err := m.svc.Overview(r.Context(), tid, from, to)
	if err != nil {
		return err
	}
	o.Timezone = zone
	return httpx.OK(w, o)
}

func (m *Module) stream(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	since := r.Header.Get("Last-Event-ID")
	if since == "" {
		since = r.URL.Query().Get("since")
	}
	once, err := httpx.QueryBool(r, "snapshot_only", false)
	if err != nil {
		return err
	}
	return m.svc.Stream(r.Context(), w, tid, id, streamOpts{Since: since, SnapshotOnly: once, RevealLinks: canSeeLinks(r)})
}

func (m *Module) feed(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, func(ctx context.Context, tid, id uuid.UUID) (Feed, error) {
		f, err := m.svc.Feed(ctx, tid, id, r.URL.Query().Get("cursor"))
		redactFeed(&f, canSeeLinks(r))
		return f, err
	})
}

// parsePreview runs the comment parser on a text (console: "test your code pattern").
func (m *Module) parsePreview(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in struct {
		Text        string     `json:"text"`
		CodePattern string     `json:"code_pattern"`
		SessionID   *uuid.UUID `json:"session_id"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	in.Text = cleanText(in.Text, 2000)
	cfg, err := m.svc.settings(r.Context(), tid)
	if err != nil {
		return err
	}
	sess := Session{CodePattern: in.CodePattern}
	if in.SessionID != nil && strings.TrimSpace(in.CodePattern) == "" {
		s, err := m.svc.GetSession(r.Context(), tid, *in.SessionID)
		if err != nil {
			return err
		}
		sess = s
	}
	if strings.TrimSpace(in.CodePattern) != "" {
		if _, err := CompileCodePattern(in.CodePattern); err != nil {
			return fieldErr("code_pattern", "invalid", "not a usable regular expression (RE2, max 200, must not match empty text)")
		}
	}
	opts, perr := cfg.parseOptions(sess)
	out := map[string]any{"parsed": Parse(in.Text, opts)}
	if perr != nil {
		out["pattern_error"] = perr.Error()
	}
	return httpx.OK(w, out)
}
