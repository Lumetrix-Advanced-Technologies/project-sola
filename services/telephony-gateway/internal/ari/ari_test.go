package ari_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/patihash/owletly/telephony-gateway/internal/ari"
	"github.com/patihash/owletly/telephony-gateway/internal/ws/wstest"
)

// The requests are ARI's: basic auth, the query parameters ARI documents, the variables body, and 404 read as
// ErrNotFound (or as success where "already gone" is the goal: hangup, stop playback).
func TestClientSpeaksARI(t *testing.T) {
	type seen struct {
		method, path string
		query        map[string][]string
		body         map[string]any
	}
	got := make(chan seen, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "owletly" || p != "pw" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/ari/events" {
			c, err := wstest.Upgrade(w, r)
			if err != nil {
				return
			}
			defer c.Close()
			_ = c.WriteText([]byte(`not json`))
			_ = c.WriteText([]byte(`{"type":"ChannelDtmfReceived","digit":"1","channel":{"id":"ovc-1","state":"Up"}}`))
			_ = c.WriteText([]byte(`{"type":"PlaybackFinished","playback":{"id":"ovc-1-p0","state":"done","target_uri":"channel:ovc-1"}}`))
			time.Sleep(100 * time.Millisecond)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got <- seen{r.Method, r.URL.Path, r.URL.Query(), body}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/ari/channels":
			_, _ = w.Write([]byte(`{"id":"ovc-1","name":"PJSIP/trunk-0001","state":"Down"}`))
		case r.URL.Path == "/ari/channels/gone", r.URL.Path == "/ari/playbacks/gone", r.URL.Path == "/ari/endpoints/PJSIP/trunk":
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Path == "/ari/channels/bad/play":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"Channel not in Stasis application"}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	c, err := ari.New(srv.URL+"/", "owletly", "pw", "owletly-voice", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ch, err := c.Originate(ctx, ari.Originate{ChannelID: "ovc-1", Endpoint: "PJSIP/+8801711000111@trunk", CallerID: "09610000000",
		Timeout: 30, AppArgs: "ovc-1", Variables: map[string]string{"TIMEOUT(absolute)": "220"}})
	if err != nil || ch.ID != "ovc-1" {
		t.Fatalf("originate %+v %v", ch, err)
	}
	s := <-got
	if s.method != "POST" || s.query["endpoint"][0] != "PJSIP/+8801711000111@trunk" || s.query["app"][0] != "owletly-voice" ||
		s.query["channelId"][0] != "ovc-1" || s.query["timeout"][0] != "30" || s.query["callerId"][0] != "09610000000" ||
		s.body["variables"].(map[string]any)["TIMEOUT(absolute)"] != "220" {
		t.Fatalf("originate request %+v", s)
	}
	if err := c.Play(ctx, "ovc-1", "ovc-1-p0", "sound:http://gw:8070/media/abc.wav"); err != nil {
		t.Fatal(err)
	}
	if s := <-got; s.path != "/ari/channels/ovc-1/play" || s.query["media"][0] != "sound:http://gw:8070/media/abc.wav" || s.query["playbackId"][0] != "ovc-1-p0" {
		t.Fatalf("play %+v", s)
	}
	if err := c.Play(ctx, "bad", "p", "sound:x"); err == nil {
		t.Fatal("a 400 must be an error")
	}
	<-got
	if err := c.Silence(ctx, "ovc-1"); err != nil {
		t.Fatal(err)
	}
	if s := <-got; s.method != "POST" || s.path != "/ari/channels/ovc-1/silence" {
		t.Fatalf("silence %+v", s)
	}
	if err := c.Hangup(ctx, "gone"); err != nil {
		t.Fatalf("hangup of a gone channel: %v", err)
	}
	if s := <-got; s.method != "DELETE" || s.query["reason"][0] != "normal" {
		t.Fatalf("hangup %+v", s)
	}
	if err := c.StopPlayback(ctx, "gone"); err != nil {
		t.Fatal(err)
	}
	<-got
	if _, err := c.GetChannel(ctx, "gone"); !errors.Is(err, ari.ErrNotFound) {
		t.Fatalf("get gone channel: %v", err)
	}
	<-got
	if _, err := c.GetEndpoint(ctx, "PJSIP", "trunk"); !errors.Is(err, ari.ErrNotFound) {
		t.Fatalf("endpoint: %v", err)
	}
	<-got

	es, err := c.Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer es.Close()
	ev, err := es.Next()
	if err != nil || ev.Type != ari.EvChannelDtmf || ev.Digit != "1" || ev.ChannelID() != "ovc-1" {
		t.Fatalf("dtmf event %+v %v", ev, err)
	}
	ev, err = es.Next()
	if err != nil || ev.Type != ari.EvPlaybackFinished || ev.ChannelID() != "ovc-1" || ev.Playback.ID != "ovc-1-p0" {
		t.Fatalf("playback event %+v %v", ev, err)
	}

	bad, _ := ari.New(srv.URL, "owletly", "wrong", "owletly-voice", nil)
	if _, err := bad.Events(ctx); err == nil {
		t.Fatal("events with a wrong password")
	}
	if _, err := ari.New("ftp://x", "u", "p", "a", nil); err == nil {
		t.Fatal("ftp base URL accepted")
	}
}
