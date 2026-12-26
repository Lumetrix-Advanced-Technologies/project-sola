package live_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/modules/live"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestWebhook(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	env := h.env
	h.stock.add("A3", "DT-JKT-001", "Puffer Jacket", 3200, 4)
	const secret = "test-app-secret"
	h.setMetaApp(t, secret, "vt-123")
	rec := h.do(t, "POST", "/sessions", map[string]any{"title": "Jacket live", "external_video_id": "1029384756_5550001",
		"featured": []map[string]any{{"code": "A3"}}})
	testkit.Status(t, rec, 201)
	sess := testkit.JSON[live.Session](t, rec)
	// another tenant cannot take the same video
	other := testkit.NewTenant(t, env.DB)
	if rec := env.Do(t, "POST", "/v1/live/sessions", env.TokenFor(t, other, ids.New(), "owner"),
		map[string]any{"title": "thief", "external_video_id": "1029384756_5550001"}); rec.Code != 409 {
		t.Fatalf("video taken twice: %d", rec.Code)
	}

	// handshake
	if rec := env.Do(t, "GET", "/hooks/live/meta?hub.mode=subscribe&hub.verify_token=vt-123&hub.challenge=42", "", nil); rec.Code != 200 || rec.Body.String() != "42" {
		t.Fatalf("handshake: %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.Do(t, "GET", "/hooks/live/meta?hub.mode=subscribe&hub.verify_token=nope&hub.challenge=42", "", nil); rec.Code != 403 {
		t.Fatalf("bad token: %d", rec.Code)
	}

	sim := channel.NewSimulator(ikit.Config{Name: channel.Messenger, Clock: env.Clock})
	post := func(in channel.Inbound, secret string) *httptest.ResponseRecorder {
		body, hdr := sim.InboundWebhook(in, secret)
		req := httptest.NewRequest("POST", "/hooks/live/meta", strings.NewReader(string(body)))
		for k, v := range hdr {
			req.Header[k] = v
		}
		w := httptest.NewRecorder()
		env.Handler.ServeHTTP(w, req)
		return w
	}
	in := channel.Inbound{Kind: channel.KindComment, Channel: channel.Messenger, AccountID: "1029384756", SenderID: "psid-777",
		SenderName: "Tania Akter", CommentID: "5550001_9001", PostID: "1029384756_5550001", Text: "A3 2ta", Timestamp: env.Clock.Now()}
	if rec := post(in, "wrong-secret"); rec.Code != 401 {
		t.Fatalf("bad signature: %d", rec.Code)
	}
	rec = post(in, secret)
	testkit.Status(t, rec, 200)
	hr := testkit.JSON[live.HookResult](t, rec)
	if hr.Stored != 1 {
		t.Fatalf("hook %+v", hr)
	}
	if hr := testkit.JSON[live.HookResult](t, post(in, secret)); hr.Duplicates != 1 {
		t.Fatalf("redelivery %+v", hr)
	}
	unknown := in
	unknown.PostID, unknown.CommentID = "999_888", "888_1"
	if hr := testkit.JSON[live.HookResult](t, post(unknown, secret)); hr.Status != "ignored" {
		t.Fatalf("unrouted %+v", hr)
	}
	// the comment arrived on a scheduled session: auto_start_on_comment starts it, the worker claims
	env.RunJobs(t)
	s := testkit.JSON[live.Session](t, h.do(t, "GET", "/sessions/"+sess.ID.String(), nil))
	if s.Status != live.SessionLive {
		t.Fatalf("not auto-started: %s", s.Status)
	}
	page := testkit.JSON[httpx.Page[live.Comment]](t, h.do(t, "GET", "/sessions/"+sess.ID.String()+"/comments", nil))
	if len(page.Data) != 1 || page.Data[0].Action != live.ActionClaimed || page.Data[0].Source != live.SourceWebhook {
		t.Fatalf("comments %+v", page.Data)
	}
	env.RunJobs(t)
	rs := h.msg.replies()
	if len(rs) != 1 || rs[0].CommentID != "5550001_9001" {
		t.Fatalf("private reply %+v", rs)
	}
	if started := outbox(t, env, live.EvSessionStarted); len(started) != 1 || started[0].Data["video_id"] != "1029384756_5550001" {
		t.Fatalf("session.started %+v", started)
	}
}

func TestStreamFeedAndPublicReplies(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	env := h.env
	ports.Replace[contracts.Messenger](env.Deps.Ports, publicMessenger{h.msg})
	h.stock.add("A4", "DT-SHWL-001", "Kashmiri Shawl", 2800, 9)
	if _, err := env.Deps.Settings.Set(context.Background(), &env.Tenant, live.ModuleID, map[string]any{"reply_publicly": true}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := env.Deps.Flags.Set(context.Background(), &env.Tenant, live.FlagPublicReplies, true, "test"); err != nil {
		t.Fatal(err)
	}
	sess := h.createLive(t, map[string]any{"title": "Shawl live", "featured": []map[string]any{{"code": "A4"}}})
	h.comment(t, sess.ID, "s1", "A4")
	env.RunJobs(t)
	var public int
	for _, r := range h.msg.replies() {
		if r.Kind == "public" {
			public++
		}
	}
	if public != 1 {
		t.Fatalf("public replies %d", public)
	}

	// SSE snapshot
	req := httptest.NewRequest("GET", "/v1/live/sessions/"+sess.ID.String()+"/stream?snapshot_only=true", nil)
	req.Header.Set("Authorization", "Bearer "+env.Token(t, "viewer"))
	w := httptest.NewRecorder()
	env.Handler.ServeHTTP(w, req)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "event: snapshot") || !strings.Contains(body, `"stats"`) || strings.Contains(body, "pay.test") {
		t.Fatalf("snapshot body %s", body)
	}

	// live stream: a change made while connected arrives as events
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	req = httptest.NewRequest("GET", "/v1/live/sessions/"+sess.ID.String()+"/stream", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+h.owner)
	sw := &syncRecorder{ResponseRecorder: httptest.NewRecorder()}
	done := make(chan struct{})
	go func() { env.Handler.ServeHTTP(sw, req); close(done) }()
	time.Sleep(300 * time.Millisecond)
	h.comment(t, sess.ID, "s2", "A4 2ta")
	<-done
	streamed := sw.String()
	if strings.Count(streamed, "event: comment") < 2 || !strings.Contains(streamed, "event: claim") || !strings.Contains(streamed, "s2") {
		t.Fatalf("stream did not push the new claim:\n%s", streamed)
	}

	// JSON feed with a cursor returns only newer changes
	f := testkit.JSON[live.Feed](t, h.do(t, "GET", "/sessions/"+sess.ID.String()+"/feed", nil))
	if len(f.Comments) != 2 || f.Cursor == "" || f.Stats == nil {
		t.Fatalf("feed %+v", f)
	}
	time.Sleep(3100 * time.Millisecond) // the old rows fall out of the cursor's overlap window
	h.comment(t, sess.ID, "s3", "A4")
	f2 := testkit.JSON[live.Feed](t, h.do(t, "GET", "/sessions/"+sess.ID.String()+"/feed?cursor="+f.Cursor, nil))
	// rows inside the cursor's overlap window may repeat (same id + rev: clients dedupe); everything new is there
	seen := map[string]bool{}
	for _, c := range f.Comments {
		seen[fmt.Sprintf("%s/%d", c.ID, c.Rev)] = true
	}
	for _, c := range f.Claims {
		seen[fmt.Sprintf("%s/%d", c.ID, c.Rev)] = true
	}
	newComments, newClaims := 0, 0
	for _, c := range f2.Comments {
		if !seen[fmt.Sprintf("%s/%d", c.ID, c.Rev)] {
			newComments++
			if c.AuthorExternalID != "s3" {
				t.Fatalf("unexpected new comment %+v", c)
			}
		}
	}
	for _, c := range f2.Claims {
		if !seen[fmt.Sprintf("%s/%d", c.ID, c.Rev)] {
			newClaims++
		}
	}
	if newComments != 1 || newClaims != 1 || f2.Cursor <= f.Cursor {
		t.Fatalf("feed after cursor: %d new comments, %d new claims, cursor %s → %s", newComments, newClaims, f.Cursor, f2.Cursor)
	}
	if rec := h.do(t, "GET", "/sessions/"+sess.ID.String()+"/feed?cursor=bogus", nil); rec.Code != 400 {
		t.Fatalf("bad cursor: %d", rec.Code)
	}
}

// Regression (UI review 2026-12-01): the server's WriteTimeout cut every stream after a minute; each SSE
// write now extends the connection's write deadline.
func TestStreamOutlivesServerWriteTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	h.stock.add("A4", "DT-SHWL-001", "Kashmiri Shawl", 2800, 9)
	sess := h.createLive(t, map[string]any{"title": "Long live", "featured": []map[string]any{{"code": "A4"}}})
	srv := httptest.NewUnstartedServer(h.env.Handler)
	srv.Config.WriteTimeout = 700 * time.Millisecond
	srv.Start()
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/v1/live/sessions/"+sess.ID.String()+"/stream", nil)
	req.Header.Set("Authorization", "Bearer "+h.owner)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got := make(chan string, 1)
	go func() {
		var sb strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := res.Body.Read(buf)
			sb.Write(buf[:n])
			if strings.Contains(sb.String(), `"author_external_id":"late"`) || err != nil {
				got <- sb.String()
				return
			}
		}
	}()
	time.Sleep(1500 * time.Millisecond) // past the server's WriteTimeout
	h.comment(t, sess.ID, "late", "A4")
	select {
	case body := <-got:
		if !strings.Contains(body, `"author_external_id":"late"`) {
			t.Fatalf("stream cut before the late comment:\n%s", body)
		}
	case <-ctx.Done():
		t.Fatal("no late comment on the stream")
	}
}
