// Owned by module pulse. Consumers must not edit; request changes from the owner.

package ads

import (
	"fmt"
	"hash/fnv"
	"time"

	"github.com/patihash/owletly/core/internal/platform/clock"
)

// DemoAccountID is the simulated ad account of the demo tenant "Dhaka Threads Ltd.". Its structure matches
// what the other demo seeds reference (sales orders carry ad ids dt-ad-01…dt-ad-05 and campaign
// dt-winter-collection; closer conversations carry dt-ad-02 / dt-ad-05 and campaigns dt-winter-collection /
// dt-hijab-ctwa), so attribution joins up without any live account.
const DemoAccountID = "act_dt_demo"

type demoAd struct {
	campaign, adset, ad string
	name                string
	base                int64 // typical daily spend, paisa
	postID              string
}

var demoCampaignDefs = []Campaign{
	{ID: "dt-winter-collection", Name: "Winter Collection 2026 — Messages", Status: "active", Objective: "MESSAGES"},
	{ID: "dt-hijab-ctwa", Name: "Hijab Collection — Click to WhatsApp", Status: "active", Objective: "OUTCOME_ENGAGEMENT"},
}

var demoAds = []demoAd{
	{"dt-winter-collection", "dt-adset-01", "dt-ad-01", "Fleece Hoodie — Carousel", 4500, "dt_page_post1"},
	{"dt-winter-collection", "dt-adset-01", "dt-ad-02", "Fleece Hoodie — Reel", 4000, "dt_page_post2"},
	{"dt-winter-collection", "dt-adset-02", "dt-ad-03", "Winter Shawl — Single image", 3800, "dt_page_post3"},
	{"dt-winter-collection", "dt-adset-02", "dt-ad-04", "Winter Shawl — Offer", 3200, "dt_page_post4"},
	{"dt-hijab-ctwa", "dt-adset-03", "dt-ad-05", "Jersey Hijab — CTWA video", 4200, "dt_page_post5"},
	{"dt-hijab-ctwa", "dt-adset-03", "dt-ad-06", "Jersey Hijab — CTWA image", 3000, "dt_page_post6"},
}

func demoCampaigns() []Campaign { return append([]Campaign(nil), demoCampaignDefs...) }

func campaignName(id string) string {
	for _, c := range demoCampaignDefs {
		if c.ID == id {
			return c.Name
		}
	}
	return id
}

// demoSpend returns the deterministic per-ad spend of one Dhaka day: the ad's typical spend ±30 %,
// a little higher on Fridays/Saturdays (Bangladesh weekend), derived from a hash of (ad, date).
func demoSpend(date string) []SpendRow {
	var wd time.Weekday
	if t, err := clock.ParseDhakaDate(date); err == nil {
		wd = t.Weekday()
	}
	out := make([]SpendRow, 0, len(demoAds))
	for _, a := range demoAds {
		h := fnv.New64a()
		fmt.Fprintf(h, "%s|%s|%s", DemoAccountID, a.ad, date)
		v := h.Sum64()
		spend := a.base * int64(70+v%61) / 100 // 70%..130%
		if wd == time.Friday || wd == time.Saturday {
			spend = spend * 115 / 100
		}
		clicks := spend / 160                       // ≈ ৳1.60 per click
		impressions := clicks * int64(30+(v>>8)%25) // CTR 2–3 %
		out = append(out, SpendRow{Date: date, CampaignID: a.campaign, CampaignName: campaignName(a.campaign), AdSetID: a.adset, AdSetName: "Ad set " + a.adset[len(a.adset)-2:],
			AdID: a.ad, AdName: a.name, PostID: a.postID, SpendMinor: spend, Currency: "BDT",
			Impressions: impressions, Clicks: clicks, Messages: spend / 2800})
	}
	return out
}
