package live

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// The claim engine. A comment travels: persisted (pending, fast path) → parsed → resolved against the session's
// featured codes and the catalog → (claim) one tenant transaction that reserves stock (stock joins the
// transaction through db.WithTx), issues the checkout link (checkout joins too), stores the claim, classifies
// the comment, publishes live.lock.created and enqueues the reply and expiry jobs. Network calls to Meta never
// happen inside that transaction (the reply job does them after commit), so hot stock rows are locked for
// milliseconds only.

// IncomingComment is a comment to store (webhook item or simulation).
type IncomingComment struct {
	SessionID         uuid.UUID
	Platform          string
	ExternalCommentID string
	AuthorExternalID  string
	AuthorName        string
	Text              string
	Source            string
	CommentedAt       time.Time
	Defer             bool // store only (module killed): processed later by live.replay_comments
}

// ingest persists a comment (deduped by provider id) and enqueues its processing in the same transaction.
func (s *service) ingest(ctx context.Context, tenantID uuid.UUID, in IncomingComment) (Comment, bool, error) {
	now := s.now()
	if in.CommentedAt.IsZero() || in.CommentedAt.After(now.Add(time.Hour)) {
		in.CommentedAt = now
	}
	c := Comment{ID: ids.New(), SessionID: in.SessionID, Platform: in.Platform, ExternalCommentID: cleanText(in.ExternalCommentID, 160),
		AuthorExternalID: cleanText(in.AuthorExternalID, 128), AuthorName: cleanText(in.AuthorName, 200),
		Text: cleanText(in.Text, 2000), Source: in.Source, Parsed: Parsed{Intent: IntentNone}, Action: ActionPending,
		ReplyStatus: ReplyNone, PublicReplyStatus: ReplyNone, CommentedAt: in.CommentedAt.UTC(), CreatedAt: now, UpdatedAt: now}
	if c.ExternalCommentID == "" || c.AuthorExternalID == "" {
		return Comment{}, false, apperr.Invalid("invalid comment", apperr.Field("comment_id", "required", "comment id and author id are required"))
	}
	var out Comment
	inserted := false
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		existing, ok, err := s.st.insertComment(ctx, tx, tenantID, c)
		if err != nil {
			return err
		}
		out, inserted = existing, ok
		if !ok || in.Defer {
			return nil
		}
		_, err = s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobProcessComment, UniqueKey: "live.process:" + c.ID.String(),
			Payload: jobs.MustJSON(map[string]any{"comment_id": c.ID})})
		return err
	})
	if err == nil && inserted {
		s.bus.notify(tenantID, in.SessionID)
	}
	return out, inserted, err
}

// ProcessResult is what happened to one comment.
type ProcessResult struct {
	Comment Comment `json:"comment"`
	Claim   *Claim  `json:"claim,omitempty"`
}

// manualClaim is a staff override of the parser (POST /comments/{id}/claim).
type manualClaim struct {
	ProductID *uuid.UUID
	Code      string
	Qty       int
	Size      string
	Color     string
}

type processOpts struct {
	replay bool         // re-parse a processed comment (live.replay_comments)
	manual *manualClaim // staff claim: bypasses the auto-claim flag
}

// outcome is the classification of one comment.
type outcome struct {
	Action    string
	Reason    string
	ProductID *uuid.UUID
	ClaimID   *uuid.UUID
	ContactID *uuid.UUID
	ReplyKind string
	ReplyCtx  replyContext
}

// resolved is a comment resolved to a sellable product.
type resolved struct {
	Product   contracts.Product // what is reserved (variant or standalone)
	Template  *contracts.Product
	Code      string
	Mapping   *Featured
	Variant   string
	Requested int
	Qty       int
	Capped    bool
	Price     money.Amount
}

// processComment runs the pipeline for one stored comment. It is idempotent: a comment that is no longer pending
// is returned as is (unless replaying or claiming manually).
func (s *service) processComment(ctx context.Context, tenantID, commentID uuid.UUID, o processOpts) (ProcessResult, error) {
	var c Comment
	var sess Session
	var featured []Featured
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if c, err = s.st.getComment(ctx, tx, commentID, false); err != nil {
			return err
		}
		if sess, err = s.st.getSession(ctx, tx, c.SessionID, ""); err != nil {
			return err
		}
		featured, err = s.st.listMappings(ctx, tx, c.SessionID)
		return err
	})
	if err != nil {
		return ProcessResult{}, err
	}
	if c.Action != ActionPending && !o.replay && o.manual == nil {
		return s.result(ctx, tenantID, c.ID)
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ProcessResult{}, err
	}

	// a webhook comment on the scheduled session's video starts it (merchants forget to press Start)
	if sess.Status == SessionScheduled && c.Source == SourceWebhook && cfg.AutoStartOnComment && !o.replay {
		if _, err := s.StartSession(ctx, tenantID, sess.ID); err != nil && !apperr.HasCode(err, "session_ended") {
			return ProcessResult{}, err
		}
		sess.Status = SessionLive
	}
	popts, _ := cfg.parseOptions(sess)
	p := Parse(c.Text, popts)
	if o.manual != nil {
		p = manualParsed(p, *o.manual)
	}
	live := sess.Status == SessionLive

	finish := func(oc outcome) (ProcessResult, error) {
		if !live {
			oc.ReplyKind = "" // re-classifying a session that is not live never messages viewers
		}
		if err := s.finishComment(ctx, tenantID, c.ID, p, oc, cfg, o); err != nil {
			return ProcessResult{}, err
		}
		inc(s.m.comments, oc.Action)
		s.bus.notify(tenantID, sess.ID)
		return s.result(ctx, tenantID, c.ID)
	}

	if !live && !o.replay && o.manual == nil {
		return finish(outcome{Action: ActionIgnored, Reason: "session_not_live"})
	}
	switch p.Intent {
	case IntentNone:
		return finish(outcome{Action: ActionNone, Reason: "not_a_claim"})
	case IntentPrice:
		return s.answerPrice(ctx, tenantID, sess, featured, p, cfg, finish)
	}
	// claim
	if !live {
		return finish(outcome{Action: ActionIgnored, Reason: "session_not_live"})
	}
	if o.manual == nil && !s.d.Flags.Enabled(ctx, tenantID, FlagAutoClaim) {
		return finish(outcome{Action: ActionIgnored, Reason: "auto_claim_off"})
	}
	r, oc, err := s.resolveClaim(ctx, tenantID, sess, featured, p, cfg, o.manual)
	if err != nil {
		return ProcessResult{}, err
	}
	if oc != nil {
		return finish(*oc)
	}
	// the viewer becomes (or is found as) a crm contact; best effort, outside the stock transaction
	contactID, blocked := s.upsertViewer(ctx, tenantID, sess.Platform, c)
	if blocked {
		return finish(outcome{Action: ActionIgnored, Reason: "contact_blocked", ContactID: contactID})
	}
	res, err := s.lock(ctx, tenantID, sess, c, p, r, contactID, cfg, o)
	if err != nil {
		return ProcessResult{}, err
	}
	inc(s.m.comments, res.Comment.Action)
	if res.Claim != nil && res.Comment.Action == ActionClaimed {
		inc(s.m.claims, ClaimLocked)
		if s.m.lockLatency != nil {
			s.m.lockLatency.WithLabelValues().Observe(s.now().Sub(c.CreatedAt).Seconds())
		}
	}
	s.bus.notify(tenantID, sess.ID)
	return res, nil
}

func manualParsed(p Parsed, m manualClaim) Parsed {
	p.Intent, p.Negated, p.Question = IntentClaim, false, false
	if code := NormalizeCode(m.Code); code != "" {
		p.Code, p.Codes = code, []string{code}
	}
	if m.Qty > 0 {
		p.Qty, p.QtyExplicit = m.Qty, true
	}
	if m.Size != "" {
		p.Size = strings.ToUpper(strings.TrimSpace(m.Size))
	}
	if m.Color != "" {
		p.Color = CanonicalColor(m.Color)
		if p.Color == "" {
			p.Color = strings.ToLower(strings.TrimSpace(m.Color))
		}
	}
	return p
}

func (s *service) result(ctx context.Context, tenantID, commentID uuid.UUID) (ProcessResult, error) {
	var res ProcessResult
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.getComment(ctx, tx, commentID, false)
		if err != nil {
			return err
		}
		res.Comment = c
		if c.ClaimID != nil {
			cl, err := s.st.getClaim(ctx, tx, *c.ClaimID, false)
			if err != nil {
				return err
			}
			res.Claim = &cl
		}
		return nil
	})
	return res, err
}

// finishComment stores the classification of a comment that produced no new claim.
func (s *service) finishComment(ctx context.Context, tenantID, commentID uuid.UUID, p Parsed, oc outcome, cfg Settings, o processOpts) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.getComment(ctx, tx, commentID, true)
		if err != nil {
			return err
		}
		if c.Action != ActionPending && !o.replay && o.manual == nil {
			return nil // processed concurrently
		}
		if c.Action == ActionClaimed && c.ClaimID != nil {
			return nil // never downgrade a comment that holds a claim
		}
		return s.applyOutcome(ctx, tx, &c, p, oc, cfg)
	})
}

// applyOutcome writes the outcome on the comment and enqueues the private reply when the outcome asks for one
// (Meta allows one private reply per comment: a comment that already got one is not answered again).
func (s *service) applyOutcome(ctx context.Context, tx pgx.Tx, c *Comment, p Parsed, oc outcome, cfg Settings) error {
	now := s.now()
	c.Parsed, c.Action, c.ActionReason = p, oc.Action, oc.Reason
	c.ProductID, c.ClaimID = oc.ProductID, oc.ClaimID
	if oc.ContactID != nil {
		c.ContactID = oc.ContactID
	}
	c.ProcessedAt, c.UpdatedAt = &now, now
	if oc.ReplyKind != "" && cfg.repliesTo(oc.ReplyKind) && c.ReplyStatus != ReplyPending {
		firstReply := c.RepliedAt == nil
		if firstReply || oc.ReplyKind == ReplyClaimed {
			c.ReplyKind, c.replyCtx, c.ReplyStatus, c.ReplyError = oc.ReplyKind, oc.ReplyCtx, ReplyPending, ""
			if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobReply,
				UniqueKey: fmt.Sprintf("live.reply:%s:%d", c.ID, c.Rev),
				Payload:   jobs.MustJSON(map[string]any{"comment_id": c.ID})}); err != nil {
				return err
			}
		}
	}
	return s.st.updateComment(ctx, tx, *c)
}

// answerPrice handles a price / availability question: never locks, answers with the price.
func (s *service) answerPrice(ctx context.Context, tenantID uuid.UUID, sess Session, featured []Featured, p Parsed, cfg Settings,
	finish func(outcome) (ProcessResult, error)) (ProcessResult, error) {
	codes := p.Codes
	if len(codes) == 0 && sess.CurrentCode != "" {
		codes = []string{sess.CurrentCode}
	}
	if len(codes) == 0 {
		return finish(outcome{Action: ActionNone, Reason: "price_question_no_product"})
	}
	prod, code, mapping, err := s.resolveProduct(ctx, tenantID, featured, codes)
	if err != nil {
		return ProcessResult{}, err
	}
	if prod == nil {
		return finish(outcome{Action: ActionNone, Reason: "price_question_unknown_code",
			ReplyKind: ReplyUnknownCode, ReplyCtx: replyContext{Code: p.Code}})
	}
	cat, err := s.catalog()
	if err != nil {
		return ProcessResult{}, err
	}
	q, err := cat.QuotePrice(ctx, tenantID, prod.ID, s.now())
	if err != nil {
		return ProcessResult{}, err
	}
	rc := replyContext{Product: prod.Name, ProductBN: prod.NameBN, Code: code, PriceMinor: q.Price.Minor, Currency: q.Price.Currency}
	if mapping != nil && mapping.LivePriceMinor != nil && *mapping.LivePriceMinor == q.Price.Minor {
		rc.PriceMinor = *mapping.LivePriceMinor
	}
	pid := prod.ID
	return finish(outcome{Action: ActionNone, Reason: "price_question", ProductID: &pid, ReplyKind: ReplyPrice, ReplyCtx: rc})
}

// resolveProduct maps code candidates to a product: the session's featured codes first, then the catalog.
func (s *service) resolveProduct(ctx context.Context, tenantID uuid.UUID, featured []Featured, codes []string) (*contracts.Product, string, *Featured, error) {
	cat, err := s.catalog()
	if err != nil {
		return nil, "", nil, err
	}
	for _, code := range codes {
		for i := range featured {
			if featured[i].Code != code {
				continue
			}
			p, err := cat.GetProduct(ctx, tenantID, featured[i].ProductID)
			if err == nil {
				return &p, code, &featured[i], nil
			}
			if !apperr.IsNotFound(err) {
				return nil, "", nil, err
			}
		}
		p, err := s.productByCode(ctx, cat, tenantID, code)
		if err == nil {
			return &p, code, nil, nil
		}
		if !apperr.IsNotFound(err) {
			return nil, "", nil, err
		}
	}
	return nil, "", nil, nil
}

// resolveClaim turns a claim intent into a concrete product, variant, quantity and price, or an outcome that
// ends processing (unknown code, needs a variant, not sellable).
func (s *service) resolveClaim(ctx context.Context, tenantID uuid.UUID, sess Session, featured []Featured, p Parsed, cfg Settings,
	m *manualClaim) (resolved, *outcome, error) {
	var r resolved
	cat, err := s.catalog()
	if err != nil {
		return r, nil, err
	}
	var prod *contracts.Product
	var code string
	if m != nil && m.ProductID != nil {
		pr, err := cat.GetProduct(ctx, tenantID, *m.ProductID)
		if err != nil {
			return r, nil, err
		}
		prod, code = &pr, NormalizeCode(pr.Code)
		for i := range featured {
			if featured[i].ProductID == pr.ID {
				r.Mapping, code = &featured[i], featured[i].Code
			}
		}
	} else {
		codes := p.Codes
		if len(codes) == 0 && sess.CurrentCode != "" {
			codes = []string{sess.CurrentCode}
		}
		if len(codes) == 0 {
			return r, &outcome{Action: ActionNone, Reason: "no_current_product"}, nil
		}
		prod, code, r.Mapping, err = s.resolveProduct(ctx, tenantID, featured, codes)
		if err != nil {
			return r, nil, err
		}
		if prod == nil {
			return r, &outcome{Action: ActionUnknownCode, Reason: "code_not_found", ReplyKind: ReplyUnknownCode,
				ReplyCtx: replyContext{Code: codes[0]}}, nil
		}
	}
	r.Code = code
	pid := prod.ID
	rc := replyContext{Product: prod.Name, ProductBN: prod.NameBN, Code: code}
	if !prod.Active {
		return r, &outcome{Action: ActionOutOfStock, Reason: "inactive", ProductID: &pid, ReplyKind: ReplyOutOfStock, ReplyCtx: rc}, nil
	}
	sizeFromNumber := 0
	if prod.VariantCount > 0 {
		variants, err := cat.ListVariants(ctx, tenantID, prod.ID)
		if err != nil {
			return r, nil, err
		}
		vc := PickVariant(p, variants)
		sizeFromNumber = vc.SizeFromNumber
		chosen := vc.Chosen
		if chosen == nil && len(vc.Candidates) > 1 {
			// several variants match: when exactly one of them is in stock, that is the one
			inv, err := s.inventory()
			if err != nil {
				return r, nil, err
			}
			var inStock []contracts.Product
			for _, v := range vc.Candidates {
				a, err := inv.Available(ctx, tenantID, v.ID, nil)
				if err != nil {
					return r, nil, err
				}
				if a > 0 {
					inStock = append(inStock, v)
				}
			}
			if len(inStock) == 1 {
				chosen = &inStock[0]
			}
			if len(inStock) > 1 {
				vc.Options = variantOptions(inStock) // only offer what can be sold
			}
			if len(inStock) == 0 {
				rc.Options = vc.Options
				return r, &outcome{Action: ActionOutOfStock, Reason: "all_variants_sold_out", ProductID: &pid,
					ReplyKind: ReplyOutOfStock, ReplyCtx: rc}, nil
			}
		}
		if chosen == nil {
			rc.Options = vc.Options
			reason := "variant_ambiguous"
			if len(vc.Candidates) == 0 {
				reason = "variant_not_found"
			}
			return r, &outcome{Action: ActionNeedsVariant, Reason: reason, ProductID: &pid, ReplyKind: ReplyNeedsVariant, ReplyCtx: rc}, nil
		}
		t := *prod
		r.Template, prod = &t, chosen
		r.Variant = VariantLabel(*chosen)
	}
	r.Product = *prod
	q, err := cat.QuotePrice(ctx, tenantID, prod.ID, s.now())
	if err != nil {
		return r, nil, err
	}
	vid := prod.ID
	rc.Variant = r.Variant
	if !q.Available || q.PreOrder {
		reason := "not_sellable"
		if q.PreOrder {
			reason = "pre_order"
		}
		return r, &outcome{Action: ActionOutOfStock, Reason: reason, ProductID: &vid, ReplyKind: ReplyOutOfStock, ReplyCtx: rc}, nil
	}
	r.Price = q.Price
	if r.Price.Currency == "" {
		r.Price.Currency = "BDT"
	}
	maxQty := cfg.MaxQtyPerComment
	if r.Mapping != nil && r.Mapping.MaxPerCustomer != nil && *r.Mapping.MaxPerCustomer < maxQty {
		maxQty = *r.Mapping.MaxPerCustomer
	}
	r.Requested, r.Qty, r.Capped = ResolveQty(p, sizeFromNumber, maxQty)
	return r, nil, nil
}

// upsertViewer finds or creates the commenter in crm (best effort: live keeps selling when crm is down).
func (s *service) upsertViewer(ctx context.Context, tenantID uuid.UUID, platform string, c Comment) (*uuid.UUID, bool) {
	if c.ContactID != nil {
		return c.ContactID, false
	}
	crm, ok := s.contacts()
	if !ok {
		return nil, false
	}
	ct, err := crm.UpsertByChannelIdentity(ctx, tenantID, PlatformChannel(platform), c.AuthorExternalID,
		contracts.Profile{Name: c.AuthorName})
	if err != nil {
		s.d.Log.Warn("live: contact upsert failed", "tenant_id", tenantID, "comment_id", c.ID, "code", apperr.From(err).Code)
		return nil, false
	}
	if c.Source == SourceSimulated {
		// rehearsal viewers are real crm contacts (claims need one for the checkout link) but carry the
		// "sandbox" tag, the same marker closer's "Try the agent" contacts get, so crm lists can tell them apart
		if _, terr := crm.TagContact(ctx, tenantID, ct.ID, []string{SandboxContactTag}, nil); terr != nil {
			s.d.Log.Warn("live: sandbox tag failed", "tenant_id", tenantID, "contact_id", ct.ID, "code", apperr.From(terr).Code)
		}
	}
	id := ct.ID
	return &id, ct.Blocked
}

// lock is the claim transaction: dedupe → reserve → link → claim → classify → event → jobs.
func (s *service) lock(ctx context.Context, tenantID uuid.UUID, sess Session, cm Comment, p Parsed, r resolved, contactID *uuid.UUID,
	cfg Settings, o processOpts) (ProcessResult, error) {
	inv, err := s.inventory()
	if err != nil {
		return ProcessResult{}, err
	}
	now := s.now()
	ttl := cfg.lockTTL(sess)
	expires := now.Add(ttl).Truncate(time.Second)
	ref := ReservationRef(cm.ID)
	pid := r.Product.ID
	rc := replyContext{Product: r.Product.Name, ProductBN: r.Product.NameBN, Variant: r.Variant, Code: r.Code,
		PriceMinor: r.Price.Minor, Currency: r.Price.Currency, Minutes: int(ttl / time.Minute)}
	if r.Template != nil {
		rc.Product, rc.ProductBN = r.Template.Name, r.Template.NameBN
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		cur, err := s.st.getSession(ctx, tx, sess.ID, "share")
		if err != nil {
			return err
		}
		c, err := s.st.getComment(ctx, tx, cm.ID, true)
		if err != nil {
			return err
		}
		if c.Action != ActionPending && !o.replay && o.manual == nil {
			return errStop // processed concurrently
		}
		if c.Action == ActionClaimed && c.ClaimID != nil {
			return apperr.Conflict("comment_claimed", "this comment already holds a claim")
		}
		if cur.Status != SessionLive {
			return s.applyOutcome(ctx, tx, &c, p, outcome{Action: ActionIgnored, Reason: "session_not_live"}, cfg)
		}
		// one viewer, one open claim per product and session, and the per-code cap: serialised per viewer + code
		// (every size/colour of a featured code shares the lock; the partial unique index is the last line)
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			fmt.Sprintf("live|%s|%s|%s|%s", tenantID, sess.ID, cm.AuthorExternalID, r.Code)); err != nil {
			return err
		}
		if dup, ok, err := s.st.openClaimFor(ctx, tx, sess.ID, cm.AuthorExternalID, pid); err != nil {
			return err
		} else if ok {
			dupID := dup.ID
			rc.Qty = int(dup.Qty.Whole())
			return s.applyOutcome(ctx, tx, &c, p, outcome{Action: ActionDuplicate, Reason: "already_" + dup.Status, ProductID: &pid,
				ClaimID: &dupID, ContactID: contactID, ReplyKind: ReplyDuplicate, ReplyCtx: rc}, cfg)
		}
		// reserve (all-or-nothing; partial when allowed and some units are left)
		grant := r.Qty
		reason := ""
		if r.Capped {
			reason = "qty_capped"
		}
		// max_per_customer counts every size/colour of the featured code the viewer holds or ordered
		if r.Mapping != nil && r.Mapping.MaxPerCustomer != nil {
			held, err := s.st.viewerQtyForCode(ctx, tx, sess.ID, cm.AuthorExternalID, r.Code)
			if err != nil {
				return err
			}
			left := *r.Mapping.MaxPerCustomer - int(held.Whole())
			if left <= 0 {
				return s.applyOutcome(ctx, tx, &c, p, outcome{Action: ActionIgnored, Reason: "max_per_customer", ProductID: &pid,
					ContactID: contactID}, cfg)
			}
			if grant > left {
				grant, reason = left, "qty_capped"
			}
		}
		var res contracts.Reservation
		reserve := func(n int) error {
			return savepoint(tctx, tx, func() error {
				var err error
				res, err = inv.Reserve(tctx, tenantID, contracts.ReserveRequest{Ref: ref,
					Lines: []contracts.ReserveLine{{ProductID: pid, Qty: qty.Int(int64(n))}}, TTL: ttl + cfg.grace()})
				return err
			})
		}
		err = reserve(grant)
		if isInsufficient(err) && cfg.AllowPartialClaims && grant > 1 {
			avail, aerr := inv.Available(tctx, tenantID, pid, nil)
			if aerr != nil {
				return aerr
			}
			if n := int(avail.Whole()); n >= 1 && n < grant {
				grant, reason = n, "partial"
				err = reserve(grant)
			}
		}
		if isInsufficient(err) || apperr.HasCode(err, "variant_required") || apperr.HasCode(err, "product_archived") {
			return s.applyOutcome(ctx, tx, &c, p, outcome{Action: ActionOutOfStock, Reason: apperr.From(err).Code, ProductID: &pid,
				ContactID: contactID, ReplyKind: ReplyOutOfStock, ReplyCtx: rc}, cfg)
		}
		if err != nil {
			return err
		}
		cl := Claim{ID: ids.New(), SessionID: sess.ID, CommentID: cm.ID, AuthorExternalID: cm.AuthorExternalID, AuthorName: cm.AuthorName,
			ContactID: contactID, ProductID: pid, Code: r.Code, SKU: r.Product.SKU, ProductName: rc.Product, VariantLabel: r.Variant,
			Qty: qty.Int(int64(grant)), RequestedQty: qty.Int(int64(r.Requested)), UnitPriceMinor: r.Price.Minor, Currency: r.Price.Currency,
			ReservationRef: ref, Status: ClaimLocked, ExpiresAt: expires, ReleaseReason: reason, CreatedAt: now, UpdatedAt: now}
		if res.ID != uuid.Nil {
			rid := res.ID
			cl.ReservationID = &rid
		}
		// checkout link (expires with the lock); failure keeps the lock and the merchant follows up
		if links, ok := s.links(); ok {
			variant := r.Variant
			var url, token string
			lerr := savepoint(tctx, tx, func() error {
				var err error
				url, token, err = links.IssueOrderLink(tctx, tenantID, contracts.LinkInput{Purpose: contracts.LinkLiveCheckout,
					ContactID: contactID, Channel: contracts.ChannelLiveStream, LiveSessionID: &cl.SessionID, ReservationRef: ref,
					Cart: []contracts.CartLine{{ProductID: pid, Qty: cl.Qty, Variant: variant}}, TTL: ttl})
				return err
			})
			if lerr != nil {
				s.d.Log.Warn("live: checkout link not issued", "tenant_id", tenantID, "claim_id", cl.ID, "code", apperr.From(lerr).Code)
			} else {
				cl.CheckoutURL = url
				_ = savepoint(tctx, tx, func() error {
					info, err := links.ResolveLink(tctx, token)
					if err == nil && info.ID != uuid.Nil {
						lid := info.ID
						cl.LinkID = &lid
					}
					return err
				})
			}
		}
		cl.value()
		if err := s.st.insertClaim(ctx, tx, tenantID, cl); err != nil {
			if apperr.HasCode(err, "already_exists") {
				return apperr.Conflict("retry", "concurrent claim, retry")
			}
			return err
		}
		claimID := cl.ID
		rc.Qty = grant
		kind := ReplyClaimed
		if cl.CheckoutURL == "" {
			kind = ReplyClaimedNoURL
		}
		if err := s.applyOutcome(ctx, tx, &c, p, outcome{Action: ActionClaimed, Reason: reason, ProductID: &pid, ClaimID: &claimID,
			ContactID: contactID, ReplyKind: kind, ReplyCtx: rc}, cfg); err != nil {
			return err
		}
		var variantID *uuid.UUID
		if r.Template != nil {
			variantID = &pid
		}
		productID := pid
		if r.Template != nil {
			productID = r.Template.ID
		}
		if err := s.publish(ctx, tx, tenantID, EvLockCreated, cl.ID, lockCreatedEvent{LockID: cl.ID, SessionID: sess.ID,
			CommentID: cm.ID, ProductID: productID, VariantID: variantID, Qty: cl.Qty, ReservationRef: ref, ExpiresAt: expires,
			ContactID: contactID, UnitPriceMinor: cl.UnitPriceMinor, Currency: cl.Currency, LinkIssued: cl.CheckoutURL != "",
			LinkID: cl.LinkID, Platform: sess.Platform}); err != nil {
			return err
		}
		if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobExpireClaim, RunAt: expires.Add(cfg.grace()),
			UniqueKey: "live.expire:" + cl.ID.String(), Payload: jobs.MustJSON(map[string]any{"claim_id": cl.ID})}); err != nil {
			return err
		}
		if o.manual != nil {
			if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "live.claim.created_manually", Resource: "live.claim",
				ResourceID: cl.ID.String(), After: map[string]any{"comment_id": cm.ID, "product_id": pid, "qty": cl.Qty.String()}}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStop) {
		return ProcessResult{}, err
	}
	return s.result(ctx, tenantID, cm.ID)
}

func isInsufficient(err error) bool {
	return err != nil && (errors.Is(err, contracts.ErrInsufficientStock) || apperr.HasCode(err, "insufficient_stock"))
}

// ---- release / expire / convert ---------------------------------------------------------------

// ReleaseClaim releases a locked claim on staff request (or when a session ends with release_on_end).
func (s *service) ReleaseClaim(ctx context.Context, tenantID, id uuid.UUID, reason string) (Claim, error) {
	inv, err := s.inventory()
	if err != nil {
		return Claim{}, err
	}
	by := actorString(ctx)
	reason = cleanText(reason, 200)
	if reason == "" {
		reason = "released_by_staff"
	}
	var out Claim
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		c, err := s.st.getClaim(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if c.Status != ClaimLocked {
			return apperr.Conflict("claim_not_locked", "only a locked claim can be released (status "+c.Status+")")
		}
		rerr := savepoint(tctx, tx, func() error { return inv.Release(tctx, tenantID, c.ReservationRef) })
		if rerr != nil && !apperr.IsNotFound(rerr) {
			if apperr.HasCode(rerr, "reservation_not_active") {
				return apperr.Conflict("claim_converted", "the stock was already handed to an order")
			}
			return rerr
		}
		if links, ok := s.links(); ok {
			_ = savepoint(tctx, tx, func() error {
				_, err := links.RevokeLinksFor(tctx, tenantID, contracts.LinkRef{ReservationRef: c.ReservationRef,
					Purpose: contracts.LinkLiveCheckout}, "live_lock_released")
				return err
			})
		}
		now := s.now()
		c.Status, c.ReleasedAt, c.ReleasedBy, c.ReleaseReason, c.CheckoutURL, c.UpdatedAt = ClaimReleased, &now, by, reason, "", now
		if err := s.st.updateClaim(ctx, tx, c); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvLockReleased, c.ID, lockEndedEvent{LockID: c.ID, ReservationRef: c.ReservationRef,
			By: by, SessionID: c.SessionID, Reason: reason}); err != nil {
			return err
		}
		out = c
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "live.claim.released", Resource: "live.claim", ResourceID: id.String(),
			Before: map[string]any{"status": ClaimLocked}, After: map[string]any{"status": ClaimReleased, "reason": reason}})
	})
	if err != nil {
		return Claim{}, err
	}
	inc(s.m.claims, ClaimReleased)
	s.bus.notify(tenantID, out.SessionID)
	return out, nil
}

// expireClaim ends a locked claim whose link expired (+grace). Before releasing it checks, through the Orders
// port, whether the viewer's order already adopted the reservation (the conversion event may still be in flight)
// and converts instead: stock is never released under an order.
func (s *service) expireClaim(ctx context.Context, tenantID, id uuid.UUID) (bool, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return false, err
	}
	inv, err := s.inventory()
	if err != nil {
		return false, err
	}
	var sessionID uuid.UUID
	expired := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		c, err := s.st.getClaim(ctx, tx, id, true)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil
			}
			return err
		}
		sessionID = c.SessionID
		if c.Status != ClaimLocked {
			return nil
		}
		now := s.now()
		due := c.ExpiresAt.Add(cfg.grace())
		if now.Before(due) {
			_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobExpireClaim, RunAt: due,
				UniqueKey: fmt.Sprintf("live.expire:%s:%d", c.ID, due.Unix()), Payload: jobs.MustJSON(map[string]any{"claim_id": c.ID})})
			return err
		}
		if o, ok := s.adoptingOrder(tctx, tenantID, c); ok {
			return s.convertTx(tctx, tx, tenantID, &c, o.ID, o.Number, o.Totals.Total, o.ConfirmedAt, "expiry_check")
		}
		// the lock's time is up: its reservation ends as expired, exactly as stock's own TTL job (due at the same
		// moment) would end it, whichever runs first (BUG-0561: Release recorded "released" when live won the race)
		rerr := savepoint(tctx, tx, func() error {
			if x, ok := inv.(contracts.ReservationExpirer); ok {
				return x.ExpireReservation(tctx, tenantID, c.ReservationRef)
			}
			return inv.Release(tctx, tenantID, c.ReservationRef)
		})
		if rerr != nil && !apperr.IsNotFound(rerr) {
			if apperr.HasCode(rerr, "reservation_not_active") { // committed by a dispatched order we never heard of
				s.d.Log.Warn("live: expiring claim found its reservation committed", "tenant_id", tenantID, "claim_id", c.ID)
				c.Status, c.CheckoutURL, c.UpdatedAt = ClaimOrdered, "", now
				c.OrderedAt = &now
				return s.st.updateClaim(ctx, tx, c)
			}
			return rerr
		}
		c.Status, c.ExpiredAt, c.CheckoutURL, c.UpdatedAt = ClaimExpired, &now, "", now
		if err := s.st.updateClaim(ctx, tx, c); err != nil {
			return err
		}
		expired = true
		return s.publish(ctx, tx, tenantID, EvLockExpired, c.ID, lockEndedEvent{LockID: c.ID, ReservationRef: c.ReservationRef,
			SessionID: c.SessionID, Reason: "ttl_elapsed"})
	})
	if err != nil {
		return false, err
	}
	if expired {
		inc(s.m.claims, ClaimExpired)
	}
	if sessionID != uuid.Nil {
		s.bus.notify(tenantID, sessionID)
	}
	return expired, nil
}

// adoptingOrder looks for a live (not cancelled) order of the claim's contact that adopted its reservation.
func (s *service) adoptingOrder(ctx context.Context, tenantID uuid.UUID, c Claim) (contracts.OrderSnapshot, bool) {
	orders, ok := s.orders()
	if !ok || c.ContactID == nil {
		return contracts.OrderSnapshot{}, false
	}
	list, err := orders.ListOrdersByContact(ctx, tenantID, *c.ContactID, 20)
	if err != nil {
		return contracts.OrderSnapshot{}, false
	}
	for _, o := range list {
		if o.ReservationRef == c.ReservationRef && o.Status != contracts.StatusCancelled && o.Status != contracts.StatusDraft {
			return o, true
		}
	}
	return contracts.OrderSnapshot{}, false
}

// convertTx marks a claim ordered. When the claim still held its lock, the adopted reservation is pinned (its TTL
// removed) so stock is never released early under the order.
func (s *service) convertTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c *Claim, orderID uuid.UUID, number string,
	total money.Amount, confirmedAt *time.Time, via string) error {
	if c.Status == ClaimOrdered && c.OrderID != nil && *c.OrderID == orderID {
		return nil
	}
	if !CanTransitionClaim(c.Status, ClaimOrdered) {
		return nil
	}
	if c.Status == ClaimLocked {
		c.Pinned = s.pin(ctx, tx, tenantID, c.ReservationRef)
	}
	now := s.now()
	at := now
	if confirmedAt != nil && !confirmedAt.IsZero() {
		at = *confirmedAt
	}
	oid := orderID
	tot := total.Minor
	c.Status, c.OrderID, c.OrderNumber, c.OrderTotalMinor, c.OrderCurrency = ClaimOrdered, &oid, number, &tot, total.Currency
	c.OrderedAt, c.CheckoutURL, c.UpdatedAt = &at, "", now
	if c.OrderCurrency == "" {
		c.OrderCurrency = c.Currency
	}
	if err := s.st.updateClaim(ctx, tx, *c); err != nil {
		return err
	}
	inc(s.m.claims, ClaimOrdered)
	return s.publish(ctx, tx, tenantID, EvLockConverted, c.ID, lockConvertedEvent{LockID: c.ID, OrderID: orderID, SessionID: c.SessionID,
		ReservationRef: c.ReservationRef, OrderTotalMinor: tot, Currency: c.OrderCurrency, Pinned: c.Pinned})
}

// pin removes the TTL of an adopted live reservation inside the caller's transaction: Release + Reserve(TTL 0)
// on the same ref, with the same lines and warehouses, under the quant row locks the release took — no other
// transaction can take the stock in between. It never fails the conversion: on any problem the savepoint rolls
// back, the reservation keeps its TTL and sales re-reserves at dispatch if it lapses (D-087 commitReservation).
func (s *service) pin(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, ref string) bool {
	inv, err := s.inventory()
	if err != nil {
		return false
	}
	r, err := inv.GetReservation(ctx, tenantID, ref)
	if err != nil || r.Status != contracts.ReservationActive {
		return false
	}
	if r.ExpiresAt == nil {
		return true
	}
	lines := make([]contracts.ReserveLine, 0, len(r.Lines))
	for _, l := range r.Lines {
		wh := l.WarehouseID
		lines = append(lines, contracts.ReserveLine{ProductID: l.ProductID, WarehouseID: &wh, Qty: l.Qty})
	}
	if len(lines) == 0 {
		return false
	}
	err = savepoint(ctx, tx, func() error {
		if err := inv.Release(ctx, tenantID, ref); err != nil {
			return err
		}
		after, err := inv.GetReservation(ctx, tenantID, ref)
		if err != nil {
			return err
		}
		if after.Status != contracts.ReservationReleased {
			return errStop
		}
		_, err = inv.Reserve(ctx, tenantID, contracts.ReserveRequest{Ref: ref, Lines: lines, TTL: 0})
		return err
	})
	if err != nil {
		s.d.Log.Warn("live: could not pin the adopted reservation", "tenant_id", tenantID, "ref", ref, "err", err)
		return false
	}
	return true
}

// SweepResult reports live.release_expired_claims.
type SweepResult struct {
	Checked int         `json:"checked"`
	Expired int         `json:"expired"`
	IDs     []uuid.UUID `json:"expired_claim_ids"`
}

// sweepExpired expires every locked claim past its expiry + grace (repair action; the per-claim job is the
// normal path).
func (s *service) sweepExpired(ctx context.Context, tenantID uuid.UUID, sessionID *uuid.UUID) (SweepResult, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return SweepResult{}, err
	}
	res := SweepResult{IDs: []uuid.UUID{}}
	var due []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		due, err = s.st.dueClaims(ctx, tx, s.now().Add(-cfg.grace()), sessionID, 5000)
		return err
	}); err != nil {
		return res, err
	}
	for _, id := range due {
		res.Checked++
		ok, err := s.expireClaim(ctx, tenantID, id)
		if err != nil {
			return res, err
		}
		if ok {
			res.Expired++
			res.IDs = append(res.IDs, id)
		}
	}
	return res, nil
}

// ReplayResult reports live.replay_comments.
type ReplayResult struct {
	SessionID uuid.UUID      `json:"session_id"`
	Processed int            `json:"processed"`
	ByAction  map[string]int `json:"by_action"`
	Claimed   int            `json:"claimed"`
	Truncated bool           `json:"truncated"`
}

// replay re-parses the session's comments that never produced a claim (after a code pattern or featured list
// fix), oldest first. On a live session they are processed again (claims, replies to comments never answered);
// on a scheduled or ended session they are only re-classified.
func (s *service) replay(ctx context.Context, tenantID, sessionID uuid.UUID, limit int) (ReplayResult, error) {
	if limit <= 0 || limit > 5000 {
		limit = 2000
	}
	res := ReplayResult{SessionID: sessionID, ByAction: map[string]int{}}
	var list []Comment
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := s.st.getSession(ctx, tx, sessionID, ""); err != nil {
			return err
		}
		var err error
		list, err = s.st.commentsForReplay(ctx, tx, sessionID, limit+1)
		return err
	}); err != nil {
		return res, err
	}
	if len(list) > limit {
		list, res.Truncated = list[:limit], true
	}
	for _, c := range list {
		if c.Action == ActionDuplicate {
			continue
		}
		pr, err := s.processComment(ctx, tenantID, c.ID, processOpts{replay: true})
		if err != nil {
			return res, err
		}
		res.Processed++
		res.ByAction[pr.Comment.Action]++
		if pr.Comment.Action == ActionClaimed {
			res.Claimed++
		}
	}
	return res, nil
}

// ManualClaimInput is POST /comments/{id}/claim.
type ManualClaimInput struct {
	ProductID *uuid.UUID `json:"product_id"`
	Code      string     `json:"code"`
	Qty       int        `json:"qty"`
	Size      string     `json:"size"`
	Color     string     `json:"color"`
}

// ClaimComment claims a comment on staff request (wrong code, auto-claim off, a variant to pick).
func (s *service) ClaimComment(ctx context.Context, tenantID, commentID uuid.UUID, in ManualClaimInput) (ProcessResult, error) {
	if in.Qty < 0 || in.Qty > 100 {
		return ProcessResult{}, fieldErr("qty", "out_of_range", "1..100")
	}
	cur, err := s.result(ctx, tenantID, commentID)
	if err != nil {
		return ProcessResult{}, err
	}
	if cur.Comment.Action == ActionClaimed {
		return ProcessResult{}, apperr.Conflict("comment_claimed", "this comment already holds a claim")
	}
	res, err := s.processComment(ctx, tenantID, commentID, processOpts{manual: &manualClaim{ProductID: in.ProductID, Code: in.Code,
		Qty: in.Qty, Size: in.Size, Color: in.Color}})
	if err != nil {
		return res, err
	}
	if res.Comment.Action != ActionClaimed {
		return res, apperr.Unprocessable("claim_not_possible", "could not lock stock: "+res.Comment.Action+" ("+res.Comment.ActionReason+")").
			WithMeta("comment", res.Comment)
	}
	return res, nil
}

// SimulateInput is POST /sessions/{id}/simulate-comment.
type SimulateInput struct {
	Text       string `json:"text"`
	AuthorID   string `json:"author_id"`
	AuthorName string `json:"author_name"`
	CommentID  string `json:"comment_id"`
}

// Simulate stores a comment as if Meta had sent it and processes it right away (console demo, tests).
func (s *service) Simulate(ctx context.Context, tenantID, sessionID uuid.UUID, in SimulateInput) (ProcessResult, error) {
	in.Text = cleanText(in.Text, 2000)
	if in.Text == "" {
		return ProcessResult{}, fieldErr("text", "required", "text is required")
	}
	var sess Session
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		sess, err = s.st.getSession(ctx, tx, sessionID, "")
		return err
	}); err != nil {
		return ProcessResult{}, err
	}
	if sess.Status == SessionEnded {
		return ProcessResult{}, apperr.Conflict("session_ended", "the session has ended")
	}
	if strings.TrimSpace(in.AuthorID) == "" {
		in.AuthorID = "sim_viewer"
	}
	if strings.TrimSpace(in.AuthorName) == "" {
		in.AuthorName = "Test Viewer"
	}
	if strings.TrimSpace(in.CommentID) == "" {
		in.CommentID = "sim_" + ids.New().String()
	}
	c, _, err := s.ingest(ctx, tenantID, IncomingComment{SessionID: sessionID, Platform: sess.Platform, ExternalCommentID: in.CommentID,
		AuthorExternalID: in.AuthorID, AuthorName: in.AuthorName, Text: in.Text, Source: SourceSimulated, CommentedAt: s.now()})
	if err != nil {
		return ProcessResult{}, err
	}
	return s.processComment(ctx, tenantID, c.ID, processOpts{})
}
