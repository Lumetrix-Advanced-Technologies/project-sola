package closer

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/metaapi"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Meta API version guard (2026-12-05; meta.md §2). One pinned version (metaapi.Pinned, D-793) serves the Graph API
// (about two years) and the Marketing API (Conversions API, the catalog's items_batch, pulse's ads insights: about
// 12 months). The settings refuse an unknown or retired version when it is written (metaapi checks, "x-check"); this
// file watches what is in use:
//
//   - the daily job closer.meta_api_versions grades every version in use — the pin, closer's graph_api_version and
//     marketing_api_version and pulse's meta_graph_api_version (platform-wide and per workspace), and the api_version
//     of owletly's Meta app in connect (contracts.MetaApp) — per family, and announces each threshold it reaches
//     (90, 30 and 7 days before the expiry, and the expiry itself) once: event closer.meta_api_version.expiry_warned
//     (platform-wide) and a warning in the log;
//   - closer's health carries the same grading (details.meta_api_versions) and is degraded from 30 days before an
//     expiry (and for an expired or unknown version in use).
//
// closer runs it because it owns Meta messaging (ADR-0013) and the Conversions API; reading pulse's settings and the
// Meta app here keeps one place that knows every Meta version owletly calls.

const (
	JobMetaAPIVersions       = "closer.meta_api_versions"
	EvMetaAPIVersionWarned   = "closer.meta_api_version.expiry_warned"
	metaVersionOverridesScan = 1000 // workspace overrides read per module and check
)

// metaVersionUse is one place a Meta version is configured.
type metaVersionUse struct {
	version  string
	families []metaapi.Family
	source   string
}

// MetaVersionEntry is one (version, family) in use, graded, with where it is configured.
type MetaVersionEntry struct {
	metaapi.Status
	Sentence string   `json:"sentence"`
	Sources  []string `json:"sources"`
}

// MetaVersionReport is the grading of every Meta API version in use (health detail meta_api_versions).
type MetaVersionReport struct {
	Pinned    string             `json:"pinned"`
	Newest    string             `json:"newest"`
	CheckedAt time.Time          `json:"checked_at"`
	Worst     metaapi.Level      `json:"worst"`
	Versions  []MetaVersionEntry `json:"versions"`
	Warnings  []string           `json:"warnings,omitempty"`
}

// MetaVersionWarnedEvent is the payload of closer.meta_api_version.expiry_warned (platform-wide; no tenant data).
type MetaVersionWarnedEvent struct {
	Version   string   `json:"version"`
	Family    string   `json:"family"`
	ExpiresOn string   `json:"expires_on"`
	Announced bool     `json:"announced"`
	DaysLeft  int      `json:"days_left"`
	Threshold int      `json:"threshold"`
	Level     string   `json:"level"`
	Sentence  string   `json:"sentence"`
	Newest    string   `json:"newest"`
	Sources   []string `json:"sources"`
}

func asString(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// metaVersionUses lists every Meta version configured: the pin, closer's and pulse's settings (platform-wide and the
// workspaces that override them; counted, never named) and the Meta app's api_version in connect.
func (s *service) metaVersionUses(ctx context.Context) []metaVersionUse {
	uses := []metaVersionUse{
		{metaapi.GraphPin, []metaapi.Family{metaapi.Graph}, "owletly pin (Graph API)"},
		{metaapi.MarketingPin, []metaapi.Family{metaapi.Marketing}, "owletly pin (Marketing API)"},
	}
	type key struct {
		module, path string
	}
	settingsOf := []struct {
		module, path string
		fams         []metaapi.Family
	}{
		{ModuleID, "graph_api_version", []metaapi.Family{metaapi.Graph}},
		{ModuleID, "marketing_api_version", []metaapi.Family{metaapi.Marketing}},
		{"pulse", "meta_graph_api_version", []metaapi.Family{metaapi.Marketing}}, // ads insights and campaigns
	}
	if s.d.Settings != nil {
		modules := map[string]bool{}
		for _, so := range settingsOf {
			modules[so.module] = true
		}
		for mod := range modules {
			if _, ok := s.d.Settings.Spec(mod); !ok {
				continue // module not installed
			}
			if g, err := s.d.Settings.Effective(ctx, uuid.Nil, mod); err == nil {
				for _, so := range settingsOf {
					if so.module == mod {
						if v := asString(g[so.path]); v != "" {
							uses = append(uses, metaVersionUse{v, so.fams, fmt.Sprintf("%s %s (platform-wide)", mod, so.path)})
						}
					}
				}
			}
			tids, err := s.d.Settings.Overrides(ctx, mod)
			if err != nil {
				continue
			}
			counts := map[key]map[string]int{} // (module, path) → version → workspaces
			for i, tid := range tids {
				if i == metaVersionOverridesScan {
					break
				}
				tid := tid
				layer, err := s.d.Settings.Get(ctx, &tid, mod)
				if err != nil {
					continue
				}
				for _, so := range settingsOf {
					if v := asString(layer[so.path]); so.module == mod && v != "" {
						k := key{mod, so.path}
						if counts[k] == nil {
							counts[k] = map[string]int{}
						}
						counts[k][v]++
					}
				}
			}
			for _, so := range settingsOf {
				for v, n := range counts[key{so.module, so.path}] {
					uses = append(uses, metaVersionUse{v, so.fams, fmt.Sprintf("%s %s (%d %s)", so.module, so.path, n, plural(n, "workspace", "workspaces"))})
				}
			}
		}
	}
	if p, err := ports.Get[contracts.MetaApp](s.d.Ports); err == nil {
		if app, ok, err := p.MetaAppConfig(ctx); err == nil && ok && strings.TrimSpace(app.GraphVersion) != "" {
			// the catalog's login (Graph) and items_batch (Marketing) share the app's api_version
			uses = append(uses, metaVersionUse{strings.TrimSpace(app.GraphVersion), metaapi.Families, "connect Meta app api_version (catalog)"})
		}
	}
	return uses
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// metaVersionReport grades the versions in use at now.
func (s *service) metaVersionReport(ctx context.Context, now time.Time) MetaVersionReport {
	type key struct {
		v string
		f metaapi.Family
	}
	sources := map[key]map[string]bool{}
	for _, u := range s.metaVersionUses(ctx) {
		for _, f := range u.families {
			k := key{u.version, f}
			if sources[k] == nil {
				sources[k] = map[string]bool{}
			}
			sources[k][u.source] = true
		}
	}
	rep := MetaVersionReport{Pinned: metaapi.Pinned, Newest: metaapi.Newest(), CheckedAt: now, Worst: metaapi.LevelOK, Versions: []MetaVersionEntry{}}
	statuses := make([]metaapi.Status, 0, len(sources))
	for k := range sources {
		statuses = append(statuses, metaapi.Assess(k.v, k.f, now))
	}
	metaapi.SortStatuses(statuses)
	for _, st := range statuses {
		src := make([]string, 0, len(sources[key{st.Version, st.Family}]))
		for x := range sources[key{st.Version, st.Family}] {
			src = append(src, x)
		}
		sort.Strings(src)
		e := MetaVersionEntry{Status: st, Sentence: st.Sentence(), Sources: src}
		rep.Versions = append(rep.Versions, e)
		if st.Level.Rank() > rep.Worst.Rank() {
			rep.Worst = st.Level
		}
		if st.Level != metaapi.LevelOK {
			rep.Warnings = append(rep.Warnings, e.Sentence+" (used by "+strings.Join(src, ", ")+")")
		}
	}
	return rep
}

// metaVersionHealth adds the grading to closer's health; degraded from 30 days before an expiry of a version in use.
func (s *service) metaVersionHealth(ctx context.Context, details map[string]any) (degraded bool) {
	rep := s.metaVersionReport(ctx, s.now())
	details["meta_api_versions"] = rep
	return rep.Worst.Rank() >= metaapi.LevelWarning.Rank()
}

// runMetaAPIVersions is the daily check: each threshold a version in use reaches is announced once (event + log).
func (s *service) runMetaAPIVersions(ctx context.Context, _ jobs.Job) error {
	now := s.now()
	rep := s.metaVersionReport(ctx, now)
	for _, e := range rep.Versions {
		if e.Threshold < 0 {
			continue
		}
		var announced bool
		err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `INSERT INTO closer.meta_api_version_warnings (version, family, threshold, expires_on, announced, days_left,
				sources, warned_at) VALUES ($1,$2,$3,$4::date,$5,$6,$7,$8) ON CONFLICT DO NOTHING`,
				e.Version, string(e.Family), e.Threshold, e.ExpiresOn, e.Announced, e.DaysLeft, e.Sources, now)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			announced = true
			return s.publish(ctx, tx, uuid.Nil, EvMetaAPIVersionWarned, e.Version+"/"+string(e.Family), MetaVersionWarnedEvent{
				Version: e.Version, Family: string(e.Family), ExpiresOn: e.ExpiresOn, Announced: e.Announced, DaysLeft: e.DaysLeft,
				Threshold: e.Threshold, Level: string(e.Level), Sentence: e.Sentence, Newest: rep.Newest, Sources: e.Sources})
		})
		if err != nil {
			return err
		}
		if announced {
			s.d.Log.Warn("closer: Meta API version expiring", "version", e.Version, "family", string(e.Family), "expires_on", e.ExpiresOn,
				"announced", e.Announced, "days_left", e.DaysLeft, "threshold", e.Threshold, "sources", strings.Join(e.Sources, "; "))
		}
	}
	return nil
}
