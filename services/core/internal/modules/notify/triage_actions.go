package notify

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// The triage board's actions (ops → Feedback → Board; POST /ops/v1/modules/notify/actions/{key}, platform
// administrators with ops.action.run; ops audits each run with the operator, the input, the reason and a redacted
// result). Read-type actions run when the board opens or on Refresh only (D-1034). Results are short: report texts are
// excerpts, never the user agent or a screenshot (those stay in the audited feedback desk).
const (
	ActionFeedbackClusters      = "notify.feedback_clusters"
	ActionFeedbackCluster       = "notify.feedback_cluster"
	ActionFeedbackClusterUpdate = "notify.feedback_cluster_update"
	ActionFeedbackClusterMerge  = "notify.feedback_cluster_merge"
	ActionFeedbackMove          = "notify.feedback_move"
	ActionFeedbackRetriage      = "notify.feedback_retriage"
)

// boardStatuses is the board's default: everything not closed yet (fixed waits for its release).
var boardStatuses = []string{"new", "triaged", "in_progress", "fixed"}

func triageActionSpecs(statusEnum []any) []module.ActionSpec {
	uuidProp := map[string]any{"type": "string", "format": "uuid"}
	kinds, sevs := make([]any, len(FeedbackKinds)), make([]any, len(FeedbackSeverities))
	for i, k := range FeedbackKinds {
		kinds[i] = k
	}
	for i, v := range FeedbackSeverities {
		sevs[i] = v
	}
	return []module.ActionSpec{
		{Key: ActionFeedbackClusters, Title: "Feedback triage board", Scope: module.ScopeGlobal,
			Description: "Clusters of similar reports, sorted automatically (area, kind, severity, team), the most severe and biggest first, with counts per team. Default: everything not closed yet.",
			InputSchema: obj(nil, map[string]any{
				"status":   map[string]any{"type": "array", "uniqueItems": true, "items": map[string]any{"type": "string", "enum": statusEnum}},
				"team":     map[string]any{"type": "string", "enum": teamEnum()},
				"area":     map[string]any{"type": "string", "enum": areaEnum()},
				"severity": map[string]any{"type": "string", "enum": sevs},
				"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 200}})},
		{Key: ActionFeedbackCluster, Title: "Feedback cluster", Scope: module.ScopeGlobal,
			Description: "One cluster and its reports (texts shortened; similarity, duplicates, recent errors counted).",
			InputSchema: obj([]any{"cluster_id"}, map[string]any{"cluster_id": uuidProp})},
		{Key: ActionFeedbackClusterUpdate, Title: "Triage a feedback cluster", Scope: module.ScopeGlobal,
			Description: "A person's override: area, kind, severity, team or title (pinned: automatic triage never changes them again), and the status flow triaged → in_progress → fixed → released (with the version) for every report in it. Testers see each change in the app and get an email when it is fixed and released; notify_testers also emails them for resolved, wont_fix and duplicate.",
			InputSchema: obj([]any{"cluster_id"}, map[string]any{
				"cluster_id":     uuidProp,
				"title":          map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
				"area":           map[string]any{"type": "string", "enum": areaEnum()},
				"kind":           map[string]any{"type": "string", "enum": kinds},
				"severity":       map[string]any{"type": "string", "enum": sevs},
				"team":           map[string]any{"type": "string", "enum": teamEnum()},
				"status":         map[string]any{"type": "string", "enum": statusEnum},
				"assignee":       map[string]any{"type": "string", "maxLength": 200},
				"bug_ref":        map[string]any{"type": "string", "pattern": `^(BUG-[0-9]{4,5})?$`},
				"note":           map[string]any{"type": "string", "maxLength": 2000},
				"released_in":    map[string]any{"type": "string", "pattern": `^[A-Za-z0-9._+-]{0,64}$`},
				"notify_testers": map[string]any{"type": "boolean", "default": false}})},
		{Key: ActionFeedbackClusterMerge, Title: "Merge two feedback clusters", Scope: module.ScopeGlobal,
			Description: "The same issue found twice: every report of from_cluster_id moves into into_cluster_id, which keeps its title, status and override.",
			InputSchema: obj([]any{"into_cluster_id", "from_cluster_id"}, map[string]any{"into_cluster_id": uuidProp, "from_cluster_id": uuidProp})},
		{Key: ActionFeedbackMove, Title: "Move a report to another cluster", Scope: module.ScopeGlobal,
			Description: "Takes a report out of its cluster: into cluster_id, or (without it) into a new cluster of its own.",
			InputSchema: obj([]any{"feedback_id"}, map[string]any{"feedback_id": uuidProp, "cluster_id": uuidProp})},
		{Key: ActionFeedbackRetriage, Title: "Triage waiting reports now", Scope: module.ScopeGlobal,
			Description: "Queues the automatic triage of reports it has not reached (sent before it was switched on, or while it was off) instead of waiting for the 10-minute sweep.",
			InputSchema: obj(nil, map[string]any{"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000, "default": 200},
				"dry_run": map[string]any{"type": "boolean", "default": false}})},
	}
}

// runTriageAction runs the triage board's actions (ok=false: not one of them). RunAction set the operator as the
// actor already.
func (s *service) runTriageAction(ctx context.Context, call module.ActionCall) (any, bool, error) {
	bad := func(err error) (any, bool, error) { return nil, true, apperr.BadRequest("invalid_input", err.Error()) }
	switch call.Key {
	case ActionFeedbackClusters:
		var in clusterQuery
		if err := call.DecodeInput(&in); err != nil {
			return bad(err)
		}
		if len(in.Status) == 0 {
			in.Status = boardStatuses
		}
		out, err := s.listClusters(ctx, in)
		return out, true, err
	case ActionFeedbackCluster:
		var in struct {
			ClusterID uuid.UUID `json:"cluster_id"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return bad(err)
		}
		out, err := s.clusterDetail(ctx, in.ClusterID)
		return out, true, err
	case ActionFeedbackClusterUpdate:
		var in ClusterUpdate
		if err := call.DecodeInput(&in); err != nil {
			return bad(err)
		}
		c, err := s.updateCluster(ctx, in)
		return c, true, err
	case ActionFeedbackClusterMerge:
		var in struct {
			Into uuid.UUID `json:"into_cluster_id"`
			From uuid.UUID `json:"from_cluster_id"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return bad(err)
		}
		c, err := s.mergeClusters(ctx, in.Into, in.From)
		return c, true, err
	case ActionFeedbackMove:
		var in struct {
			FeedbackID uuid.UUID  `json:"feedback_id"`
			ClusterID  *uuid.UUID `json:"cluster_id"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return bad(err)
		}
		c, err := s.moveReport(ctx, in.FeedbackID, in.ClusterID)
		return c, true, err
	case ActionFeedbackRetriage:
		var in struct {
			Limit  int  `json:"limit"`
			DryRun bool `json:"dry_run"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return bad(err)
		}
		if in.Limit <= 0 {
			in.Limit = 200
		}
		n, err := s.queuePendingTriage(ctx, in.Limit, in.DryRun)
		key := "queued"
		if in.DryRun {
			key = "would_queue"
		}
		return map[string]any{key: n, "dry_run": in.DryRun}, true, err
	}
	return nil, false, nil
}
