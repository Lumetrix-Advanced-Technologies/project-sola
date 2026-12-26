package crm

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
)

// ---------------------------------------------------------------------------
// merge and erasure
// ---------------------------------------------------------------------------

// MergeResult reports a merge.
type MergeResult struct {
	WinnerID  uuid.UUID        `json:"winner_id"`
	MergedIDs []uuid.UUID      `json:"merged_ids"`
	Repointed map[string]int64 `json:"repointed"`
	Contact   Contact          `json:"contact"`
}

type contactMergedData struct {
	WinnerID  uuid.UUID   `json:"winner_id"`
	MergedIDs []uuid.UUID `json:"merged_ids"`
}

// Merge folds duplicates into primary (API + ops action).
func (s *service) Merge(ctx context.Context, tenantID, primary uuid.UUID, dups []uuid.UUID, reason string) (MergeResult, error) {
	cfg := s.settings(ctx, tenantID)
	var res MergeResult
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		res, err = s.mergeTx(ctx, tx, tenantID, primary, dups, reason, cfg)
		if err != nil {
			return err
		}
		res.Contact, err = s.loadContact(ctx, tx, primary, false)
		return err
	})
	return res, err
}

// mergeTx merges dups into primary inside tx: children are re-pointed,
// fields are combined (primary wins; empty fields filled; tags and addresses
// unioned; strongest lifecycle; opt-in if any record opted in), duplicates
// become tombstones (merged_into_id), stats are recomputed from order facts.
// Merging an already-merged duplicate into the same winner is a no-op.
func (s *service) mergeTx(ctx context.Context, tx pgx.Tx, tenantID, primaryID uuid.UUID, dupIDs []uuid.UUID, reason string, cfg Settings) (MergeResult, error) {
	res := MergeResult{WinnerID: primaryID, MergedIDs: []uuid.UUID{}, Repointed: map[string]int64{}}
	var uniq []uuid.UUID
	for _, d := range dupIDs {
		if d != primaryID && d != uuid.Nil && !slices.Contains(uniq, d) {
			uniq = append(uniq, d)
		}
	}
	if len(uniq) == 0 {
		return res, apperr.Invalid("nothing to merge", apperr.Field("duplicate_ids", "required", "give at least one duplicate other than the primary"))
	}
	if len(uniq) > cfg.MaxMergeBatch {
		return res, apperr.Invalid("too many duplicates", apperr.Field("duplicate_ids", "too_many", fmt.Sprintf("at most %d per merge (max_merge_batch)", cfg.MaxMergeBatch)))
	}
	// lock in id order (deadlock-free with concurrent merges)
	all := append([]uuid.UUID{primaryID}, uniq...)
	slices.SortFunc(all, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	byID := map[uuid.UUID]Contact{}
	for _, id := range all {
		c, err := s.st.contactByID(ctx, tx, id, true)
		if err != nil {
			return res, err
		}
		byID[id] = c
	}
	winner := byID[primaryID]
	if winner.MergedIntoID != nil || winner.AnonymizedAt != nil {
		return res, errContactInactive.WithMessage("the primary contact is merged or erased")
	}
	before := winner
	now := s.now()
	var merge []Contact
	for _, id := range uniq {
		d := byID[id]
		if d.MergedIntoID != nil && *d.MergedIntoID == primaryID {
			continue // already merged (idempotent replay)
		}
		if d.MergedIntoID != nil || d.AnonymizedAt != nil {
			return res, errContactInactive.WithMessage("contact %s is merged or erased", id)
		}
		merge = append(merge, d)
	}
	if len(merge) == 0 {
		return res, nil
	}
	var mergedIDs []uuid.UUID
	var names []string
	var newestRisk *Risk = winner.Risk
	for _, d := range merge {
		mergedIDs = append(mergedIDs, d.ID)
		if d.Name != "" {
			names = append(names, d.Name)
		}
		if winner.Name == "" {
			winner.Name = d.Name
		}
		if winner.Phone == "" && d.Phone != "" {
			winner.Phone, winner.phoneHMAC, winner.pepperVersion = d.Phone, d.phoneHMAC, d.pepperVersion
		}
		if winner.Email == "" {
			winner.Email = d.Email
		}
		winner.Addresses = mergeAddresses(winner.Addresses, d.Addresses)
		winner.Tags = unionTags(winner.Tags, d.Tags)
		if len(winner.Tags) > maxTags {
			winner.Tags = winner.Tags[:maxTags]
		}
		winner.Lifecycle = strongerLifecycle(winner.Lifecycle, d.Lifecycle)
		if d.MarketingOptIn {
			if !winner.MarketingOptIn || (d.OptedInAt != nil && winner.OptedInAt != nil && d.OptedInAt.Before(*winner.OptedInAt)) {
				winner.OptedInAt = d.OptedInAt
			}
			winner.MarketingOptIn = true
		}
		if winner.OwnerUserID == nil {
			winner.OwnerUserID = d.OwnerUserID
		}
		if winner.Locale == "" {
			winner.Locale = d.Locale
		}
		if winner.AvatarURL == "" {
			winner.AvatarURL = d.AvatarURL
		}
		if winner.SourceChannel == "" {
			winner.SourceChannel = d.SourceChannel
		}
		if d.Notes != "" {
			sep := ""
			if winner.Notes != "" {
				sep = "\n\n"
			}
			label := d.Name
			if label == "" {
				label = d.ID.String()
			}
			n, _ := cleanTextKeepLines(winner.Notes+sep+"— merged from "+label+" —\n"+d.Notes, 10000)
			winner.Notes = n
		}
		if d.FirstSeenAt.Before(winner.FirstSeenAt) {
			winner.FirstSeenAt = d.FirstSeenAt
		}
		if d.Risk != nil && (newestRisk == nil || d.Risk.AssessedAt.After(newestRisk.AssessedAt)) {
			newestRisk = d.Risk
		}
	}
	winner.District = districtOf(winner.Addresses)
	if winner.MarketingOptIn && winner.OptedInAt == nil {
		winner.OptedInAt = &now
	}
	rep, err := s.st.repoint(ctx, tx, mergedIDs, primaryID, now)
	if err != nil {
		return res, err
	}
	for _, id := range mergedIDs {
		if err := s.st.tombstone(ctx, tx, id, primaryID, now); err != nil { // frees the duplicates' phones
			return res, err
		}
	}
	if winner.ArchivedAt != nil {
		winner.ArchivedAt = nil
	}
	if _, err := s.st.updateContact(ctx, tx, winner, now, true); err != nil {
		return res, err
	}
	if err := s.st.setFirstSeen(ctx, tx, winner.ID, winner.FirstSeenAt); err != nil {
		return res, err
	}
	if newestRisk != nil && (winner.Risk == nil || newestRisk.AssessedAt.After(winner.Risk.AssessedAt)) {
		if err := s.st.setRisk(ctx, tx, winner.ID, newestRisk.Score, newestRisk.Decision, newestRisk.AssessedAt, winner.Tags, now); err != nil {
			return res, err
		}
	}
	if _, _, err := s.st.recomputeStats(ctx, tx, []uuid.UUID{primaryID}, now); err != nil {
		return res, err
	}
	evt, err := s.publish(ctx, tx, tenantID, EventContactMerged, primaryID.String(), contactMergedData{WinnerID: primaryID, MergedIDs: mergedIDs})
	if err != nil {
		return res, err
	}
	if changed := diffContact(before, winner); len(changed) > 0 {
		if _, err := s.publish(ctx, tx, tenantID, EventContactUpdated, primaryID.String(), contactUpdatedData{ContactID: primaryID, ChangedFields: changed}); err != nil {
			return res, err
		}
	}
	summary := fmt.Sprintf("Merged %d duplicate contact(s)", len(mergedIDs))
	if len(names) > 0 {
		summary += ": " + strings.Join(names, ", ")
	}
	if err := s.timeline(ctx, tx, tenantID, primaryID, "contact.merged", summary,
		map[string]any{"merged_ids": mergedIDs, "reason": reason}, now, evt.ID.String()+":contact.merged"); err != nil {
		return res, err
	}
	if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "crm.contact.merged", Resource: "crm.contact", ResourceID: primaryID.String(),
		Before: map[string]any{"duplicate_ids": mergedIDs}, After: map[string]any{"winner_id": primaryID, "reason": reason, "repointed": rep}}); err != nil {
		return res, err
	}
	s.merged.WithLabelValues().Add(float64(len(mergedIDs)))
	res.MergedIDs, res.Repointed = mergedIDs, rep
	return res, nil
}

// Anonymize erases a contact's personal data (data-subject request): name,
// phone, email, addresses, notes, tags and channel identities are removed;
// activity/deal/timeline text is blanked; phone_hmac and aggregate stats are
// kept. Tombstones merged into the contact are erased too. Emits
// crm.contact.archived (reason erasure) per erased id. Idempotent.
func (s *service) Anonymize(ctx context.Context, tenantID, id uuid.UUID) (map[string]any, error) {
	var out map[string]any
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.contactByID(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if c.MergedIntoID != nil {
			return errContactInactive.WithMessage("contact %s was merged into %s; erase the surviving contact", id, *c.MergedIntoID)
		}
		targets := []uuid.UUID{c.ID}
		for i := 0; i < len(targets) && i < 1000; i++ {
			kids, err := s.st.mergedInto(ctx, tx, targets[i])
			if err != nil {
				return err
			}
			targets = append(targets, kids...)
		}
		already := c.AnonymizedAt != nil
		now := s.now()
		if err := s.st.anonymize(ctx, tx, targets, now); err != nil {
			return err
		}
		for _, t := range targets {
			if _, err := s.publish(ctx, tx, tenantID, EventContactArchived, t.String(), contactArchivedData{ContactID: t, Reason: "erasure"}); err != nil {
				return err
			}
		}
		out = map[string]any{"contact_id": c.ID, "erased_ids": targets, "already_erased": already, "phone_hmac_kept": c.phoneHMAC != ""}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "crm.contact.anonymized", Resource: "crm.contact", ResourceID: c.ID.String(),
			After: map[string]any{"erased_ids": targets}}) // no PII in the audit row
	})
	return out, err
}
