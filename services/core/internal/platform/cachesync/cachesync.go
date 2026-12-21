// Package cachesync tells every owletly-core process when one of them changed module settings, feature flags or what
// the tenancy guard reads (kill switches, module enablement, a workspace's status), so each drops its cached copy at
// once instead of serving the old value until the cache's TTL runs out.
//
// In production the API and the worker are separate processes (deploy/prod: core-api, core-worker); before 2026-12-07
// an owner's settings change or an operator's kill switch reached the worker only after 5-10 s, so orders placed
// meanwhile were assessed with the old policy and a killed module kept consuming events (found by the E2E suite on a
// copy of the production stack). Announcements go over NATS core publish/subscribe (no JetStream, nothing stored):
// a lost one costs at most the TTL, as before. A writer may announce before its transaction commits (the *Tx write
// paths), so a receiver forgets again shortly after, and a read that raced the commit is not kept for a whole TTL.
package cachesync

import (
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"

	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/settings"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// Subject carries the announcements.
const Subject = "owletly.platform.cache.changed"

// Refetch is when a receiver forgets again after an announcement (commit lag of the announcing transaction).
var Refetch = []time.Duration{300 * time.Millisecond, 1500 * time.Millisecond}

// Stores are the caches kept in sync (nil ones are skipped).
type Stores struct {
	Settings *settings.Store
	Flags    *flags.Store
	Tenancy  *tenancy.Store
}

type message struct {
	Origin string `json:"o"`
	Store  string `json:"s"`           // settings | flags | tenancy
	Module string `json:"m,omitempty"` // settings
	Scope  string `json:"t,omitempty"` // settings, flags: the tenant ("" = global); "*" = every scope (flags)
}

// Wire announces this process's writes to the others and applies theirs. stop unsubscribes.
func Wire(nc *nats.Conn, s Stores, log *slog.Logger) (stop func(), err error) {
	if log == nil {
		log = slog.Default()
	}
	origin := uuid.NewString()
	publish := func(m message) {
		m.Origin = origin
		b, _ := json.Marshal(m)
		if err := nc.Publish(Subject, b); err != nil {
			log.Warn("cachesync: announcement not sent; other processes converge within the cache TTL", "store", m.Store, "err", err)
		}
	}
	scope := func(id uuid.UUID) string {
		if id == uuid.Nil {
			return ""
		}
		return id.String()
	}
	if s.Settings != nil {
		s.Settings.OnWrite(func(moduleID string, tenant uuid.UUID) {
			publish(message{Store: "settings", Module: moduleID, Scope: scope(tenant)})
		})
	}
	if s.Flags != nil {
		s.Flags.OnWrite(func(tenant uuid.UUID, all bool) {
			m := message{Store: "flags", Scope: scope(tenant)}
			if all {
				m.Scope = "*"
			}
			publish(m)
		})
	}
	if s.Tenancy != nil {
		s.Tenancy.OnWrite(func() { publish(message{Store: "tenancy"}) })
	}
	sub, err := nc.Subscribe(Subject, func(msg *nats.Msg) {
		var m message
		if json.Unmarshal(msg.Data, &m) != nil || m.Origin == origin {
			return
		}
		apply := forget(s, m)
		if apply == nil {
			return
		}
		apply()
		for _, d := range Refetch {
			time.AfterFunc(d, apply)
		}
	})
	if err != nil {
		return func() {}, err
	}
	return func() { _ = sub.Unsubscribe() }, nil
}

// forget is what an announcement makes this process drop (nil = nothing it caches).
func forget(s Stores, m message) func() {
	tenant := uuid.Nil
	if m.Scope != "" && m.Scope != "*" {
		id, err := uuid.Parse(m.Scope)
		if err != nil {
			return nil
		}
		tenant = id
	}
	switch {
	case m.Store == "settings" && s.Settings != nil && m.Module != "":
		return func() { s.Settings.ForgetCached(m.Module, tenant) }
	case m.Store == "flags" && s.Flags != nil && m.Scope == "*":
		return s.Flags.ForgetAll
	case m.Store == "flags" && s.Flags != nil:
		return func() { s.Flags.ForgetCached(tenant) }
	case m.Store == "tenancy" && s.Tenancy != nil:
		return s.Tenancy.ForgetCached
	}
	return nil
}
