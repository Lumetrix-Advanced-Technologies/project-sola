// Package ads is the advertising integration kind (contract §8): Meta
// Marketing API spend per campaign / ad set / ad, used for attribution and
// net-realised-profit reporting.
//
// Owned by module pulse. Consumers must not edit; request changes from the owner.
package ads

import (
	"context"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
)

// Campaign is an ad campaign.
type Campaign struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"` // active | paused | archived
	Objective string `json:"objective"`
}

// SpendRow is spend for one ad on one day (Asia/Dhaka calendar date).
type SpendRow struct {
	Date         string `json:"date"` // YYYY-MM-DD
	CampaignID   string `json:"campaign_id"`
	CampaignName string `json:"campaign_name"`
	AdSetID      string `json:"adset_id"`
	AdSetName    string `json:"adset_name,omitempty"`
	AdID         string `json:"ad_id"`
	AdName       string `json:"ad_name"`
	PostID       string `json:"post_id,omitempty"` // boosted post, for chat attribution
	SpendMinor   int64  `json:"spend_minor"`
	Currency     string `json:"currency"`
	Impressions  int64  `json:"impressions"`
	Clicks       int64  `json:"clicks"`
	Messages     int64  `json:"messages"` // messaging conversations started
}

// Provider is implemented by every ads adapter.
type Provider interface {
	Name() string
	Campaigns(ctx context.Context, adAccountID string) ([]Campaign, error)
	// Spend returns per-ad daily spend for dates in [from, to): calendar days in the location from and to carry (the
	// workspace's zone, BUG-1043).
	Spend(ctx context.Context, adAccountID string, from, to time.Time) ([]SpendRow, error)
}

// Factory builds an adapter.
type Factory func(cfg ikit.Config) (Provider, error)

var registry ikit.Registry[Factory]

// Register adds a live adapter factory.
func Register(name string, f Factory) { registry.Register(name, f) }

// Lookup finds an adapter factory.
func Lookup(name string) (Factory, bool) { return registry.Lookup(name) }

// Names lists registered adapters.
func Names() []string { return registry.Names() }

func init() {
	Register(ikit.SimulatorName, func(cfg ikit.Config) (Provider, error) { return NewSimulator(cfg), nil })
}
