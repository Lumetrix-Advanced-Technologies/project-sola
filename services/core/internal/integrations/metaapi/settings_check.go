package metaapi

import (
	"time"

	"github.com/patihash/owletly/core/internal/platform/settings"
)

// Settings checks ("x-check" in a module's settings schema; settings.Check): a Meta version setting refuses a version
// owletly does not know, and one whose expiry Meta announced has passed for the families the setting serves. They run
// on writes that set or change the value (a stored value that expires later is reported by closer's health and the
// daily check instead of blocking unrelated edits).
const (
	CheckGraph     = "meta_api_version:graph"           // closer graph_api_version (messaging, onboarding)
	CheckMarketing = "meta_api_version:marketing"       // closer marketing_api_version (CAPI), pulse meta_graph_api_version (insights)
	CheckBoth      = "meta_api_version:graph+marketing" // one version used by both (e.g. the Meta catalog: login + items_batch)
)

func settingsCheck(fams ...Family) settings.Check {
	return func(value any, now time.Time) string {
		v, ok := value.(string)
		if !ok {
			return "a Meta API version such as " + Pinned
		}
		if err := Check(v, fams, now); err != nil {
			return err.Error()
		}
		return ""
	}
}

func init() {
	settings.RegisterCheck(CheckGraph, settingsCheck(Graph))
	settings.RegisterCheck(CheckMarketing, settingsCheck(Marketing))
	settings.RegisterCheck(CheckBoth, settingsCheck(Graph, Marketing))
}
