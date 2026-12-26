package billing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// Per-module billing on the card rail (Stripe Billing on the team's account; P2a, P2c, BUG-0571).
//
//   - Buying modules: a subscription checkout priced at the selection's total, carrying the modules in its metadata
//     (owletly_modules); the verified subscription becomes current (mirror) and its modules become the items.
//   - Changing modules on a running card subscription: the subscription is UPDATED in place, never replaced by a second
//     checkout. With any module added the change is immediate and Stripe charges (or credits) the prorated difference at
//     once — the update is refused when that charge fails, so nothing changes unpaid. Only removals: the new price
//     applies from the next period and the removed modules stay until the period ends.
//   - A second subscription completed for a workspace that already has a live one, without declaring that it replaces it
//     (two tabs, two clicks), is a DUPLICATE: it is cancelled at once and its payment refunded to the card (BUG-0571,
//     P2-09); the first one stays.
//   - The Bangladesh card contingency (contingency.go) sells modules too since 2026-12-11: the purchase is cardModules
//     (a Bangladeshi workspace on its own rail); once the workspace is on the card rail its changes run here like any
//     card subscription's, only while the contingency is offered, taxed as the contingency's export.

// Subscription metadata keys of per-module subscriptions.
const (
	metaModules   = "owletly_modules"    // comma-separated module codes the price covers
	metaSwitchOff = "owletly_switch_off" // free modules switched off
	metaChange    = "owletly_change"     // immediate | period_end: how the last update treats removed modules
)

const (
	changeAtOnce    = "immediate"
	changePeriodEnd = "period_end"
)

func splitCodes(s string) []string {
	var out []string
	for _, c := range strings.Split(s, ",") {
		if c = strings.TrimSpace(c); c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// stripeModules is the configurator on the card rail.
func (s *service) stripeModules(ctx context.Context, cfg Settings, sub Subscription, in ModulesInput) (ModulesResult, error) {
	return s.stripeSelection(ctx, cfg, sub, in, nil)
}

// metaCodes lists a quote's billed codes for the card subscription's metadata: an add-on bought in a number carries it
// ("tier_extra_seat*3").
func metaCodes(q Quote) string {
	var out []string
	for _, l := range q.Lines {
		if l.Kind == ModuleFree {
			continue
		}
		if l.Quantity > 1 {
			out = append(out, fmt.Sprintf("%s*%d", l.Code, l.Quantity))
		} else {
			out = append(out, l.Code)
		}
	}
	return strings.Join(out, ",")
}

// splitQuantities splits metadata codes into codes and quantities ("tier_extra_seat*3" → tier_extra_seat, 3).
func splitQuantities(s string) ([]string, map[string]int) {
	qty := map[string]int{}
	var codes []string
	for _, c := range splitCodes(s) {
		n := 1
		if i := strings.LastIndexByte(c, '*'); i > 0 {
			if v, err := strconv.Atoi(c[i+1:]); err == nil && v > 0 && v <= 1000 {
				n = v
			}
			c = c[:i]
		}
		if !slices.Contains(codes, c) {
			codes = append(codes, c)
		}
		qty[c] = n
	}
	return codes, qty
}

// stripeSelection is the configurator on the card rail for a module selection or, with pre, a priced tier selection
// (tiers_sale.go).
func (s *service) stripeSelection(ctx context.Context, cfg Settings, sub Subscription, in ModulesInput, pre *Quote) (ModulesResult, error) {
	if isWalletRail(sub.Rail) { // a Bangladeshi workspace reaches the card through cardModules (contingency.go)
		return ModulesResult{}, apperr.Unprocessable("provider_not_on_rail", "choose your modules with bKash or Nagad, or by card while it is offered")
	}
	// a Bangladeshi workspace on the card rail (the contingency): module changes only while the contingency is offered
	// (switch on, counsel gate passed), as plan changes; its running card subscription is not touched otherwise
	if sub.Contingency != "" {
		prof, err := s.profile(ctx, sub.TenantID)
		if err != nil {
			return ModulesResult{}, err
		}
		if st := s.cardState(ctx, cfg, sub.TenantID, prof.Pack); !st.Offered {
			reason := cardReasonOff
			if st.Switch && st.Gate.Blocked {
				reason = cardReasonCounsel
			}
			return ModulesResult{}, errCardOff(reason)
		}
	}
	p, err := s.provider(ctx, cfg, sub.Rail)
	if err != nil {
		return ModulesResult{}, err
	}
	if !p.Capabilities().Recurring {
		return ModulesResult{}, apperr.Unprocessable("recurring_not_supported", "the billing provider cannot run subscriptions")
	}
	now := s.now()
	live := sub.ProviderSubscriptionID != "" && sub.Status != StatusCancelled
	interval := orStr(in.Interval, IntervalMonth)
	if live {
		if in.Interval != "" && in.Interval != sub.Interval {
			return ModulesResult{}, apperr.Unprocessable("interval_change_at_renewal",
				"a paid selection keeps its billing interval until it renews; change the interval after the period ends")
		}
		interval = sub.Interval
	}
	var q Quote
	if pre != nil {
		q = *pre
	} else if q, err = cfg.Catalog.quote(QuoteInput{Modules: in.Modules, SwitchOff: in.SwitchOff, Currency: sub.Currency, Interval: interval,
		Pilot: sub.pilotAt(now)}); err != nil {
		return ModulesResult{}, err
	}
	if q.PriceMinor == 0 {
		return ModulesResult{}, apperr.Unprocessable("nothing_to_charge", "this selection costs nothing on the card rail: ask Owletly support")
	}
	optedOut := strings.Join(q.SwitchedOff, ",")
	chg := ModuleChange{Kind: ChangeNone, Added: []string{}, Removed: []string{}, Restored: []string{},
		SwitchedOff: minus(q.SwitchedOff, sub.optedOut()), SwitchedOn: minus(sub.optedOut(), q.SwitchedOff), RenewalMinor: q.PriceMinor}
	dec, err := s.checkoutDecision(ctx, cfg, sub.TenantID, sub.Rail, sub.Currency, sub.Contingency != "")
	if err != nil {
		return ModulesResult{}, err
	}
	if err := strictCheckout(&dec, q.PriceMinor, sub.Currency); err != nil {
		return ModulesResult{}, err
	}
	if sub, err = s.ensureCustomer(ctx, cfg, sub, p, nil); err != nil {
		return ModulesResult{}, err
	}
	var taxRates []string
	if id, err := s.providerTaxRate(ctx, p, sub.TenantID, dec); err != nil {
		return ModulesResult{}, err
	} else if id != "" {
		taxRates = []string{id}
	}
	label := "Owletly modules: "
	if anyTierItem(q.Codes()) {
		label = "Owletly plans: "
	}
	price := payment.Price{Code: PlanModules, Name: label + strings.Join(q.Codes(), ", "),
		Amount: (PlanPrice{AmountMinor: q.PriceMinor}).amount(sub.Currency), Interval: interval, IntervalCount: 1}
	meta := map[string]string{"owletly_plan": PlanModules, metaModules: metaCodes(q), metaSwitchOff: optedOut}
	if sub.Contingency != "" { // keep the contingency marker on the card subscription (cardSwitchPending, tax)
		meta[metaContingency], meta[metaCountry] = sub.Contingency, countrypack.CodeBD
	}
	if !live {
		trial := 0
		if sub.Status == StatusTrialing && sub.TrialEnd != nil {
			trial = remainingDays(now, *sub.TrialEnd) // keep the rest of the Owletly trial
		}
		if err := s.saveOptedOut(ctx, cfg, sub, optedOut); err != nil {
			return ModulesResult{}, err
		}
		key := "modules:" + truncate(strings.ReplaceAll(metaCodes(q), ",", "+"), 200)
		url, err := s.openSubscriptionCheckout(ctx, cfg, sub, p, price, key, trial, meta, taxRates)
		if err != nil {
			return ModulesResult{}, err
		}
		chg.Kind, chg.Added = ChangePurchase, q.Codes()
		return s.modulesResult(ctx, cfg, sub.TenantID, q, chg, nil, NextAction{Type: NextRedirect, URL: url})
	}
	upd, ok := payment.AsSubscriptionUpdater(p)
	if !ok {
		return ModulesResult{}, apperr.Unprocessable("subscription_update_not_supported", "the billing provider cannot change a running subscription")
	}
	items, err := db.TenantRead(ctx, s.d.DB, sub.TenantID, func(tx pgx.Tx) ([]Item, error) {
		return s.st.items(ctx, tx, sub.TenantID)
	})
	if err != nil {
		return ModulesResult{}, err
	}
	want, wantQty := q.Codes(), lineQuantities(q)
	if sub.modular() {
		billed := codesOf(items, ItemActive, ItemRemoving)
		chg.Added = minus(want, billed)
		have := quantities(items)
		for _, c := range want {
			if slices.Contains(billed, c) && have[c] != wantQty[c] {
				chg.Added = append(chg.Added, c) // more or fewer extra seats: at once, prorated by Stripe
			}
		}
		chg.Removed = minus(codesOf(items, ItemActive), want)
		chg.Restored = minus(codesOf(items, ItemRemoving), minus(codesOf(items, ItemRemoving), want))
	} else {
		chg.Added = want // a ladder plan moving to modules: at once, prorated by Stripe
	}
	proration, how := payment.ProrationNone, changePeriodEnd
	if len(chg.Added) > 0 || !sub.modular() {
		proration, how = payment.ProrationAlwaysInvoice, changeAtOnce
	}
	if len(chg.Added)+len(chg.Removed)+len(chg.Restored) == 0 && sub.modular() {
		if err := s.saveOptedOut(ctx, cfg, sub, optedOut); err != nil {
			return ModulesResult{}, err
		}
		if len(chg.SwitchedOff)+len(chg.SwitchedOn) > 0 {
			chg.Kind = ChangeImmediate
		}
		return s.modulesResult(ctx, cfg, sub.TenantID, q, chg, nil, NextAction{Type: NextNone})
	}
	meta[metaChange] = how
	// the key names THIS request (its parameters) at this row version: a network retry of the same change reuses it,
	// another selection gets its own (Stripe refuses a key reused with other parameters), and a refused change bumps
	// the version below (Stripe replays a stored decline for 24 h under its key, so a retry after fixing the card must
	// not reuse it)
	idem, err := payment.IdempotencyKey(sub.TenantID, payment.PurposeSubscription, sub.ProviderSubscriptionID, max(sub.Version, 1),
		"modules-"+updateFingerprint(price, proration, meta, taxRates))
	if err != nil {
		return ModulesResult{}, err
	}
	before := sub.AmountMinor
	ps, err := upd.UpdateSubscription(ctx, payment.SubscriptionUpdateRequest{ID: sub.ProviderSubscriptionID, Price: price, Proration: proration,
		Metadata: meta, TaxRateIDs: taxRates, IdempotencyKey: idem})
	if err != nil {
		if !payment.IsRetryable(err) {
			s.refusedModulesUpdate(ctx, cfg, sub, err)
		}
		return ModulesResult{}, err
	}
	if _, err := s.mirror(ctx, cfg, sub.TenantID, ps, "modules_changed"); err != nil {
		return ModulesResult{}, err
	}
	if err := s.saveOptedOut(ctx, cfg, sub, optedOut); err != nil {
		return ModulesResult{}, err
	}
	chg.Kind = ChangeImmediate
	if how == changeAtOnce && q.PriceMinor > before {
		chg.Kind = ChangeUpgrade
		chg.ProratedMinor = prorate(q.PriceMinor-before, sub.CurrentPeriodEnd.Sub(now), sub.CurrentPeriodEnd.Sub(sub.CurrentPeriodStart))
	}
	if how == changePeriodEnd && len(chg.Removed) > 0 {
		end := sub.CurrentPeriodEnd
		chg.RemoveAt = &end
	}
	return s.modulesResult(ctx, cfg, sub.TenantID, q, chg, nil, NextAction{Type: NextNone})
}

// updateFingerprint identifies a subscription update's parameters (16 hex characters of their SHA-256).
func updateFingerprint(price payment.Price, proration string, meta map[string]string, taxRates []string) string {
	keys := make([]string, 0, len(meta))
	for k := range meta {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d|%s|%s|%d|%s|%s", price.Amount.Minor, strings.ToUpper(price.Amount.Currency), price.Interval,
		price.IntervalCount, proration, strings.Join(taxRates, ","))
	for _, k := range keys {
		_, _ = fmt.Fprintf(h, "|%s=%s", k, meta[k])
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// refusedModulesUpdate records a module change the provider refused (a declined card): the subscription row's version
// moves on, so the owner's next attempt — after fixing the card — sends a fresh idempotency key instead of getting the
// stored refusal back. Best effort (logged).
func (s *service) refusedModulesUpdate(ctx context.Context, cfg Settings, sub Subscription, cause error) {
	err := s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		saved, err := t.save(prev, prev)
		if err != nil {
			return err
		}
		return t.audit("billing.subscription.modules_refused", "billing.subscription", saved.ID.String(), nil,
			map[string]any{"code": apperr.From(cause).Code, "provider_subscription_id": saved.ProviderSubscriptionID})
	})
	if err != nil {
		s.d.Log.Warn("billing: refused module change not recorded", "tenant_id", sub.TenantID, "err", err)
	}
}

// saveOptedOut stores the free modules switched off (and applies them).
func (s *service) saveOptedOut(ctx context.Context, cfg Settings, sub Subscription, optedOut string) error {
	if sub.OptedOut == optedOut {
		return nil
	}
	return s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		next := prev
		next.OptedOut = optedOut
		saved, err := t.save(prev, next)
		if err != nil {
			return err
		}
		if err := t.applyModules(saved); err != nil {
			return err
		}
		return t.audit("billing.subscription.free_modules", "billing.subscription", saved.ID.String(),
			map[string]any{"switched_off": prev.OptedOut}, map[string]any{"switched_off": saved.OptedOut})
	})
}

// syncProviderItems makes the items follow a per-module provider subscription inside mirror's transition: its modules
// are active; a module removed BY this update ends now after an immediate change (Stripe credited it), else with the
// period; a module already ending with the period (removed earlier, not credited) keeps its access until then even when
// a later immediate change adds modules; removing items whose period has rolled over are dropped. adopted: the subscription just became current (its modules replace
// the items). Reports whether anything changed.
func (t *txn) syncProviderItems(prev Subscription, ps payment.Subscription, adopted bool) (bool, error) {
	want, wantQty := splitQuantities(ps.Metadata[metaModules])
	if len(want) == 0 {
		return false, nil
	}
	items, err := t.s.st.items(t.ctx, t.tx, t.tid)
	if err != nil {
		return false, err
	}
	changed := false
	start, end := prev.CurrentPeriodStart, prev.CurrentPeriodEnd
	if ps.CurrentPeriodStart != nil {
		start = *ps.CurrentPeriodStart
	}
	if ps.CurrentPeriodEnd != nil {
		end = *ps.CurrentPeriodEnd
	}
	have := map[string]Item{}
	for _, it := range items {
		have[it.Code] = it
	}
	for _, it := range items {
		switch {
		case slices.Contains(want, it.Code):
			// adopted in another currency (a Bangladeshi workspace's BDT modules moving to the card contingency's USD):
			// the item is priced in the subscription's currency from now on, like a module added by the card
			reprice := adopted && !strings.EqualFold(it.Currency, prev.Currency)
			if reprice {
				it.UnitAmountMinor, it.Currency, it.Source = t.cfg.itemListMinor(it.Code, prev.Currency, prev.Interval, wantQty[it.Code]), prev.Currency, SourceProvider
			}
			requantity := max(it.Quantity, 1) != wantQty[it.Code]
			if requantity {
				it.Quantity, it.UnitAmountMinor = wantQty[it.Code], t.cfg.itemListMinor(it.Code, prev.Currency, prev.Interval, wantQty[it.Code])
			}
			if it.Status != ItemActive || reprice || requantity {
				it.Status, it.RemoveAt = ItemActive, nil
				if err := t.s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, it, t.now); err != nil {
					return false, err
				}
				changed = true
			}
		case adopted || (it.Status == ItemRemoving && it.RemoveAt != nil && !it.RemoveAt.After(start)):
			if err := t.s.st.deleteItems(t.ctx, t.tx, t.tid, []string{it.Code}); err != nil {
				return false, err
			}
			changed = true
		case it.Status == ItemRemoving:
			// removed by an earlier period-end change: paid through the period and never credited by Stripe (that
			// update was not prorated, and a later immediate change prorates from the price that already left it
			// out), so it stays until its RemoveAt whatever this update says
		case ps.Metadata[metaChange] == changeAtOnce:
			// removed by this immediate change: Stripe credited the rest of its period
			if err := t.s.st.deleteItems(t.ctx, t.tx, t.tid, []string{it.Code}); err != nil {
				return false, err
			}
			changed = true
		default:
			e := end
			it.Status, it.RemoveAt = ItemRemoving, &e
			if err := t.s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, it, t.now); err != nil {
				return false, err
			}
			changed = true
		}
	}
	for _, code := range want {
		if _, ok := have[code]; ok {
			continue
		}
		if err := t.s.st.putItem(t.ctx, t.tx, t.tid, prev.ID, Item{Code: code, Status: ItemActive, UnitAmountMinor: t.cfg.itemListMinor(code,
			prev.Currency, prev.Interval, wantQty[code]), Currency: prev.Currency, Source: SourceProvider, AddedAt: t.now, Quantity: wantQty[code]}, t.now); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

// duplicateSubscription handles a second live subscription of the workspace's customer that does not replace the
// current one (inside mirror's transition): it is cancelled at once after commit and what it charged is refunded to the
// card (a placeholder waits for the payment when its invoice has not been seen yet; nothing to refund in a trial).
func (t *txn) duplicateSubscription(cfg Settings, prev Subscription, ps payment.Subscription) error {
	tid, rail := t.tid, prev.Rail
	t.later(func(ctx context.Context) { t.s.cancelDuplicate(ctx, cfg, tid, rail, ps.ID) })
	if _, err := t.dunning(prev, nil, DunPaymentFailed, 0, map[string]any{"duplicate_subscription": ps.ID},
		"duplicate_subscription:"+ps.ID); err != nil {
		return err
	}
	provider := orStr(rail, payment.NameStripe)
	r := PaymentRefund{Reason: RefundDuplicateSubscription, Provider: provider, ProviderSubscriptionID: ps.ID, Currency: prev.Currency}
	if ps.Price != nil {
		r.AmountMinor, r.Currency = ps.Price.Amount.Minor, strings.ToUpper(ps.Price.Amount.Currency)
	}
	paid := false
	if ps.LatestInvoiceID != "" {
		inv, err := t.s.st.invoiceByProviderID(t.ctx, t.tx, t.tid, provider, ps.LatestInvoiceID)
		switch {
		case err == nil && inv.Status == InvoicePaid && inv.PaymentRef != "":
			id := inv.ID
			r.InvoiceID, r.PaymentRef, r.AmountMinor, r.Currency = &id, inv.PaymentRef, inv.AmountMinor, inv.Currency
			paid = true
		case err != nil && !isNotFound(err):
			return err
		}
	}
	if !paid {
		if ps.Status == payment.SubscriptionTrialing {
			r = PaymentRefund{} // a trial charged nothing
		} else {
			r.PaymentRef = placeholderRef(ps.ID)
		}
	}
	if r.Reason != "" && r.AmountMinor > 0 {
		if err := t.owe(r); err != nil {
			return err
		}
	}
	return t.audit("billing.subscription.duplicate_cancelled", "billing.subscription", prev.ID.String(),
		map[string]any{"provider_subscription_id": prev.ProviderSubscriptionID},
		map[string]any{"duplicate_subscription_id": ps.ID, "kept": prev.ProviderSubscriptionID, "refund_minor": r.AmountMinor,
			"note": "a second subscription opened by a second checkout; the first is kept and the second cancelled and refunded (BUG-0571)"})
}

// cancelDuplicate cancels a duplicate provider subscription now (best effort: logged; a redelivered event retries).
func (s *service) cancelDuplicate(ctx context.Context, cfg Settings, tenantID uuid.UUID, rail, id string) {
	p, err := s.provider(ctx, cfg, rail)
	if err != nil {
		s.d.Log.Error("billing: cancel duplicate subscription: provider", "tenant_id", tenantID, "err", err)
		return
	}
	key, err := payment.IdempotencyKey(tenantID, payment.PurposeSubscription, id, 1, "duplicate")
	if err != nil {
		s.d.Log.Error("billing: cancel duplicate subscription: key", "tenant_id", tenantID, "err", err)
		return
	}
	if _, err := p.CancelSubscription(ctx, payment.CancelSubscriptionRequest{ID: id, IdempotencyKey: key}); err != nil {
		s.d.Log.Error("billing: cancel duplicate subscription", "tenant_id", tenantID, "subscription", id, "err", err)
	}
}

// liveProviderSub reports whether the workspace's current provider subscription is running.
func liveProviderSub(sub Subscription) bool {
	return sub.providerManaged() && sub.ProviderSubscriptionID != "" && sub.Status != StatusCancelled
}
