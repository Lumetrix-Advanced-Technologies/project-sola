// Owned by module closer (the training-data programme, beta D5; D-746, D-1685, D-1693). TrainingPolicy is closer's;
// each TrainingSource is provided by the module that keeps the records (closer, sales, connect) for ops' export.
// Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// TrainingPolicy is provided by closer: whether a workspace has opted in to let its first-party content improve
// Owletly's own models (the flag closer.training_opt_in, off by default, and the owner's consent row in
// closer.training_consents, off by default; terms of service §9.6). sales and connect ask it when they write a record.
type TrainingPolicy interface {
	// TrainingOptIn reports whether tenantID is opted in now. A lookup error is false (no consent is ever assumed).
	TrainingOptIn(ctx context.Context, tenantID uuid.UUID) bool
}

// Training record kinds (TrainingRecord.Kind).
const (
	TrainingKindMessage      = "message"       // closer: a sandbox chat message
	TrainingKindOrder        = "order"         // sales: an order taken on a non-Meta Owletly surface
	TrainingKindListingDraft = "listing_draft" // connect: an AI listing draft of a product kept in Owletly
)

// TrainingQuery pages one workspace's records: created in [Since, Until), after the cursor (AfterAt, AfterID), oldest
// first, at most Limit (1-1000).
type TrainingQuery struct {
	Since   time.Time
	Until   time.Time
	AfterAt time.Time
	AfterID uuid.UUID
	Limit   int
}

// TrainingRecord is one record offered to the training export. Its text is already free of the shopper's identifiers
// (platform/deid.Text with the record's own names, phones and addresses); ops replaces ID and GroupID with keyed
// pseudonyms and never writes them out.
type TrainingRecord struct {
	Kind       string         `json:"kind"`
	ID         uuid.UUID      `json:"-"`
	GroupID    uuid.UUID      `json:"-"` // a message's conversation; uuid.Nil otherwise
	CreatedAt  time.Time      `json:"-"`
	Provenance string         `json:"provenance"`
	Consent    string         `json:"consent"`
	Fields     map[string]any `json:"fields"`
}

// TrainingSource returns a workspace's consented first-party records. Only records whose provenance is
// ProvenanceOwletly and whose consent is TrainingGranted are ever returned (TrainingEligible), and none at all while
// the workspace is not opted in; ops checks both again before anything is written.
type TrainingSource interface {
	TrainingRecords(ctx context.Context, tenantID uuid.UUID, q TrainingQuery) ([]TrainingRecord, error)
}

// ConversationTrainingSource is closer's TrainingSource (sandbox chat messages).
type ConversationTrainingSource interface{ TrainingSource }

// OrderTrainingSource is sales' TrainingSource (orders).
type OrderTrainingSource interface{ TrainingSource }

// ListingTrainingSource is connect's TrainingSource (AI listing drafts).
type ListingTrainingSource interface{ TrainingSource }
