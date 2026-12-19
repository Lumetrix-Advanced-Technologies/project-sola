// Owned by module pulse. Consumers must not edit; request changes from the owner.

package ads

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// Simulator returns deterministic spend: every ad account has three campaigns
// (one ad each); daily spend per ad is ৳500–৳4,999 derived from a hash of
// (account, ad, date), so the same query always returns the same numbers.
// The demo account DemoAccountID mirrors the "Dhaka Threads Ltd." seed data
// instead (demo.go): two campaigns (dt-winter-collection, dt-hijab-ctwa) with
// the ad ids sales and closer reference (dt-ad-01 … dt-ad-06) and small-merchant
// spend (≈৳220/day in total).
// Overrides: SetSpend(adAccountID, rows) replaces generated rows; FailWith.
type Simulator struct {
	name string
	clk  clock.Clock

	mu        sync.Mutex
	overrides map[string][]SpendRow
	queries   []string
	failures  map[string]error
	events    []SentEvent         // Conversions API events received (SendEvents)
	seen      map[string]struct{} // dataset|event_name|event_id: Meta deduplicates on these
}

// SentEvent is a Conversions API event the simulator received.
type SentEvent struct {
	DatasetID     string      `json:"dataset_id"`
	TestEventCode string      `json:"test_event_code,omitempty"`
	Event         ServerEvent `json:"event"`
	Duplicate     bool        `json:"duplicate"` // same (dataset, event_name, event_id) seen before: Meta counts it once
}

// NewSimulator builds a simulator.
func NewSimulator(cfg ikit.Config) *Simulator {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	name := cfg.Name
	if name == "" {
		name = ikit.SimulatorName
	}
	return &Simulator{name: name, clk: clk, overrides: map[string][]SpendRow{}, failures: map[string]error{}, seen: map[string]struct{}{}}
}

// Name implements Provider.
func (s *Simulator) Name() string { return s.name }

// FailWith makes op ("campaigns", "spend", "events") fail until cleared with nil.
func (s *Simulator) FailWith(op string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.failures, op)
		return
	}
	s.failures[op] = err
}

// SetSpend replaces generated spend for an account.
func (s *Simulator) SetSpend(adAccountID string, rows []SpendRow) {
	s.mu.Lock()
	s.overrides[adAccountID] = rows
	s.mu.Unlock()
}

// Queries returns "account:from:to" for each Spend call.
func (s *Simulator) Queries() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.queries...)
}

func campaigns(acct string) []Campaign {
	if acct == DemoAccountID {
		return demoCampaigns()
	}
	return []Campaign{
		{ID: acct + "-c1", Name: "Winter Collection — Messages", Status: "active", Objective: "MESSAGES"},
		{ID: acct + "-c2", Name: "Eid Boost — Engagement", Status: "active", Objective: "ENGAGEMENT"},
		{ID: acct + "-c3", Name: "Retargeting — Conversions", Status: "paused", Objective: "CONVERSIONS"},
	}
}

// Campaigns implements Provider.
func (s *Simulator) Campaigns(ctx context.Context, adAccountID string) ([]Campaign, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["campaigns"]; err != nil {
		return nil, err
	}
	if adAccountID == "" {
		return nil, apperr.Invalid("ad account required", apperr.Field("ad_account_id", "required", "ad account id is required"))
	}
	return campaigns(adAccountID), nil
}

// Spend implements Provider.
func (s *Simulator) Spend(ctx context.Context, adAccountID string, from, to time.Time) ([]SpendRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["spend"]; err != nil {
		return nil, err
	}
	if adAccountID == "" {
		return nil, apperr.Invalid("ad account required", apperr.Field("ad_account_id", "required", "ad account id is required"))
	}
	if !to.After(from) {
		return nil, apperr.Invalid("invalid range", apperr.Field("to", "invalid", "to must be after from"))
	}
	// days of the location from and to carry: the workspace's zone (BUG-1043)
	fromDay, toDay := clock.DateIn(from, from.Location()), clock.DateIn(to, to.Location())
	s.queries = append(s.queries, fmt.Sprintf("%s:%s:%s", adAccountID, fromDay, toDay))
	if rows, ok := s.overrides[adAccountID]; ok {
		var out []SpendRow
		for _, r := range rows {
			if r.Date >= fromDay && r.Date < toDay {
				out = append(out, r)
			}
		}
		return out, nil
	}
	var out []SpendRow
	day := clock.StartOfDayIn(from, from.Location())
	end := clock.StartOfDayIn(to, to.Location())
	if end.Before(to) {
		end = end.AddDate(0, 0, 1)
	}
	for i := 0; day.Before(end) && i < 366; i++ {
		date := day.Format("2006-01-02")
		if adAccountID == DemoAccountID {
			out = append(out, demoSpend(date)...)
			day = day.AddDate(0, 0, 1)
			continue
		}
		for n, c := range campaigns(adAccountID) {
			if c.Status != "active" {
				continue
			}
			h := fnv.New64a()
			fmt.Fprintf(h, "%s|%s|%s", adAccountID, c.ID, date)
			v := h.Sum64()
			spend := int64(50000 + v%450000) // ৳500.00 – ৳4,999.99
			out = append(out, SpendRow{Date: date, CampaignID: c.ID, CampaignName: c.Name,
				AdSetID: fmt.Sprintf("%s-s%d", c.ID, n+1), AdID: fmt.Sprintf("%s-a%d", c.ID, n+1),
				AdName: c.Name + " / Ad 1", PostID: fmt.Sprintf("%s_post%d", adAccountID, n+1),
				SpendMinor: spend, Currency: "BDT", Impressions: int64(spend / 10), Clicks: int64(spend / 1500), Messages: int64(spend / 6000)})
		}
		day = day.AddDate(0, 0, 1)
	}
	return out, nil
}

// SendEvents implements EventSender: validates like Meta (7-day window, documented action sources, hashed customer
// data only), records every event and reports duplicates the way Meta deduplicates them (event_name + event_id).
func (s *Simulator) SendEvents(_ context.Context, datasetID string, events []ServerEvent, testEventCode string) (EventsResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["events"]; err != nil {
		return EventsResult{}, err
	}
	if err := validateBatch(datasetID, events, s.clk.Now()); err != nil {
		return EventsResult{}, err
	}
	for _, e := range events {
		key := datasetID + "|" + e.EventName + "|" + e.EventID
		_, dup := s.seen[key]
		s.seen[key] = struct{}{}
		s.events = append(s.events, SentEvent{DatasetID: datasetID, TestEventCode: testEventCode, Event: e, Duplicate: dup})
	}
	return EventsResult{EventsReceived: len(events), FBTraceID: fmt.Sprintf("sim-trace-%d", len(s.events))}, nil
}

// Events returns every Conversions API event received, in order.
func (s *Simulator) Events() []SentEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SentEvent(nil), s.events...)
}

var _ EventSender = (*Simulator)(nil)

// AsSimulator returns p as *Simulator (tests).
func AsSimulator(p Provider) (*Simulator, error) {
	s, ok := p.(*Simulator)
	if !ok {
		return nil, errors.New("ads: provider is not a simulator")
	}
	return s, nil
}
