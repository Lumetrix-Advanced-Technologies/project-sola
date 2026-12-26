package billing

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// --- balance ------------------------------------------------------------------------------------------------------------

// balanceTx computes the workspace's balance inside a token transaction.
func (s *service) balanceTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, op tokenOp) (contracts.TokenBalance, error) {
	left, held, err := s.st.totals(ctx, tx, tenantID, op.now)
	if err != nil {
		return contracts.TokenBalance{}, err
	}
	debts, err := s.st.debts(ctx, tx, tenantID)
	if err != nil {
		return contracts.TokenBalance{}, err
	}
	var debt int64
	for _, d := range debts {
		debt += d.Owed
	}
	allowance, err := s.st.allowance(ctx, tx, tenantID, op.now)
	if err != nil {
		return contracts.TokenBalance{}, err
	}
	b := contracts.TokenBalance{Mode: op.mode, Left: left, Held: held, Debt: debt, Allowance: allowance, Available: max(left-held-debt, 0)}
	b.LowAt = op.cfg.Tokens.lowAt(allowance)
	b.Empty = b.Available <= 0
	b.Low = b.Available < b.LowAt
	return b, nil
}

// balance is contracts.Tokens.Balance.
func (s *service) balance(ctx context.Context, tenantID uuid.UUID) (contracts.TokenBalance, error) {
	cfg, err := s.tokenSettings(ctx, tenantID)
	if err != nil {
		return contracts.TokenBalance{}, err
	}
	op := tokenOp{cfg: cfg, now: s.clock(ctx)}
	op.mode, _ = s.tokenMode(ctx, tenantID, cfg.Tokens)
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (contracts.TokenBalance, error) {
		return s.balanceTx(ctx, tx, tenantID, op)
	})
}

// --- reservations -------------------------------------------------------------------------------------------------------

const (
	defaultReserveTTL = 6 * time.Hour
	maxReserveTTL     = 48 * time.Hour
)

// reserve holds an action's tokens (contracts.Tokens.Reserve).
func (s *service) reserve(ctx context.Context, tenantID uuid.UUID, in contracts.TokenCharge) (res contracts.TokenResult, err error) {
	defer func() { s.countToken(res, err) }()
	res = contracts.TokenResult{Action: in.Action, ActionID: in.ActionID}
	if err := checkTokenInput(in.Action, in.ActionID, in.Units); err != nil {
		return res, err
	}
	holdID := orStr(in.HoldID, in.ActionID) // the reservation's own key (a conversation's turn holds under its own id)
	if err := checkTokenInput(in.Action, holdID, 0); err != nil {
		return res, err
	}
	op, err := s.prepare(ctx, tenantID, in.Action)
	if err != nil {
		// a hold that cannot be made is not queued: the action proceeds and its Settle charges it as started
		return s.failOpen(ctx, tenantID, res, retryPayload{}, 0, "", err)
	}
	res.Mode = op.mode
	if op.reason != "" {
		res.Reason = op.reason
		return res, nil
	}
	units := max(in.Units, 1)
	hold := op.action.holdPerUnit(op.country) * units
	res.Tokens = op.action.cost(op.country) * units
	ttl := in.TTL
	if ttl <= 0 {
		ttl = defaultReserveTTL
	}
	ttl = min(ttl, maxReserveTTL)
	refused := false
	var cross balanceCross
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		if inc, err := s.included(ctx, tx, tenantID, op); err != nil || inc {
			if inc {
				res.Reason = contracts.TokenReasonIncluded
			}
			return err
		}
		if r, err := s.st.reservation(ctx, tx, tenantID, in.Action, holdID, false); err == nil {
			res.Replayed, res.Metered, res.Held = true, true, r.Tokens
			if r.State != ResHeld {
				res.Held = 0
			}
			b, err := s.balanceTx(ctx, tx, tenantID, op)
			res.Available = b.Available
			return err
		} else if !apperr.IsNotFound(err) {
			return err
		}
		if lower, higher, ok := op.cfg.Pricing.pair(in.Action); ok {
			// a customer conversation is charged at the highest type used in it, never both: hold only what it has not paid
			paid, err := s.st.conversationPaid(ctx, tx, tenantID, lower.Code, higher.Code, in.ActionID)
			if err != nil {
				return err
			}
			res.Billed = paid.billed
			switch {
			case paid.billed == in.Action || paid.billed == higher.Code: // paid at this type or above: nothing to hold
				res.Replayed, res.Metered, res.Tokens = true, true, 0
				b, err := s.balanceTx(ctx, tx, tenantID, op)
				res.Available = b.Available
				return err
			case in.Action == higher.Code && paid.billed == lower.Code: // an upgrade holds the difference
				hold, res.Tokens = max(hold-paid.lowerTokens, 0), max(res.Tokens-paid.lowerTokens, 0)
			}
		}
		before, err := s.balanceTx(ctx, tx, tenantID, op)
		if err != nil {
			return err
		}
		held := min(hold, max(before.Available, 0))
		if held < hold {
			if op.mode == contracts.TokenModeEnforce {
				refused, res.Available = true, before.Available
				return nil
			}
			res.WouldRefuse = true
			if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: LedgerWouldRefuse,
				Action: in.Action, ActionID: holdID, Tokens: -(hold - held), Mode: op.mode, Actor: op.actor, Reason: reasonHold}); err != nil {
				return err
			}
		}
		r := Reservation{ID: ids.New(), TenantID: tenantID, Action: in.Action, ActionID: holdID, Units: units, Tokens: held, Mode: op.mode,
			State: ResHeld, ExpiresAt: op.now.Add(ttl), CreatedAt: op.now}
		if err := s.st.insertReservation(ctx, tx, r); err != nil {
			return err
		}
		if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: LedgerReserve, Action: in.Action,
			ActionID: holdID, Tokens: -held, Mode: op.mode, Actor: op.actor}); err != nil {
			return err
		}
		res.Metered, res.Held = true, held
		after, err := s.balanceTx(ctx, tx, tenantID, op)
		res.Available, cross = after.Available, balanceCross{before: before, after: after}
		return err
	})
	if err != nil {
		return s.failOpen(ctx, tenantID, res, retryPayload{}, hold, op.mode, err)
	}
	if refused {
		return res, contracts.ErrTokensExhausted(in.Action, hold, res.Available)
	}
	s.afterBalance(ctx, tenantID, op, cross)
	return res, nil
}

// settle consumes a reservation's actual size (contracts.Tokens.Settle).
func (s *service) settle(ctx context.Context, tenantID uuid.UUID, in contracts.TokenSettle) (res contracts.TokenResult, err error) {
	defer func() { s.countToken(res, err) }()
	res = contracts.TokenResult{Action: in.Action, ActionID: in.ActionID}
	if err := checkTokenInput(in.Action, in.ActionID, in.Units); err != nil {
		return res, err
	}
	if in.ExtraUnits < 0 || in.ExtraUnits > 1_000_000 {
		return res, apperr.Invalid("invalid token request", apperr.Field("extra_units", "invalid", "0..1000000"))
	}
	// the hold this settlement frees: (Action, ActionID) unless the caller held under another key (a conversation's turn)
	holdAction, holdID := orStr(in.HoldAction, in.Action), orStr(in.HoldID, in.ActionID)
	if err := checkTokenInput(holdAction, holdID, 0); err != nil {
		return res, err
	}
	ownKey := holdAction == in.Action && holdID == in.ActionID
	retry := retryPayload{Op: "settle", Action: in.Action, ActionID: in.ActionID, Units: in.Units, ExtraUnits: in.ExtraUnits}
	if !ownKey {
		retry.HoldAction, retry.HoldID = holdAction, holdID
	}
	op, err := s.prepare(ctx, tenantID, in.Action)
	if err != nil {
		return s.failOpen(ctx, tenantID, res, retry, 0, "", err)
	}
	res.Mode = op.mode
	if op.reason != "" {
		res.Reason = op.reason
		// nothing to charge: a hold made for it (or, for a conversation's turn, for the other action of its pair) is freed
		// now rather than when it expires
		if _, err := s.release(ctx, tenantID, holdAction, holdID); err != nil {
			s.d.Log.Warn("billing: free the hold of an unmetered settlement", "tenant_id", tenantID, "action", holdAction, "err", err)
		}
		return res, nil
	}
	var cross balanceCross
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		if inc, err := s.included(ctx, tx, tenantID, op); err != nil || inc {
			if inc {
				res.Reason = contracts.TokenReasonIncluded
			}
			return err
		}
		// a consume row counts too: an action charged in one step and settled later under the same id (an AI chat metered
		// before closer held its chats) is never charged twice
		rows, err := s.st.actionRows(ctx, tx, tenantID, in.Action, in.ActionID, LedgerSettle, LedgerConsume, LedgerDebt, LedgerWouldRefuse)
		if err != nil {
			return err
		}
		r, rerr := s.st.reservation(ctx, tx, tenantID, holdAction, holdID, true)
		if rerr != nil && !apperr.IsNotFound(rerr) {
			return rerr
		}
		var paid convPaid
		lower, higher, isPair := op.cfg.Pricing.pair(in.Action)
		if isPair {
			if paid, err = s.st.conversationPaid(ctx, tx, tenantID, lower.Code, higher.Code, in.ActionID); err != nil {
				return err
			}
			res.Billed = paid.billed
		}
		// already charged: a repeat (its hold settled, or none and rows exist), another turn's hold that finds the action
		// charged under its id, or an auto-reply of a conversation already charged as an AI chat (never both); a hold
		// still held is freed, nothing is charged again
		settledHold := rerr == nil && r.State == ResSettled
		charged := len(rows) > 0 && rerr != nil
		if !ownKey && !charged {
			charged = slices.ContainsFunc(rows, func(e LedgerEntry) bool { return e.Reason != reasonHold })
		}
		superseded := isPair && (paid.billed == higher.Code || paid.billed == in.Action)
		if settledHold || charged || superseded {
			res = replayed(res, rows)
			if rerr == nil && r.State == ResHeld {
				if err := s.freeHold(ctx, tx, op, r, ResReleased, "already charged"); err != nil {
					return err
				}
				if err := s.repayDebts(ctx, tx, tenantID, op); err != nil {
					return err
				}
			}
			b, err := s.balanceTx(ctx, tx, tenantID, op)
			res.Available = b.Available
			return err
		}
		upgradeFrom := int64(0)
		if isPair && in.Action == higher.Code && paid.billed == lower.Code {
			// an upgrade: the conversation paid the cheaper action already and pays only the difference
			upgradeFrom, op.rowReason = paid.lowerTokens, reasonUpgradePrefix+lower.Code
		}
		units := in.Units
		if units <= 0 {
			units = 1
			if rerr == nil {
				units = r.Units
			}
		}
		cost := op.action.cost(op.country) * units
		if in.ExtraUnits > 0 && op.action.Extra != nil {
			cost += op.action.Extra.Tokens * in.ExtraUnits
		}
		cost = max(cost-upgradeFrom, 0)
		res.Tokens = cost
		before, err := s.balanceTx(ctx, tx, tenantID, op)
		if err != nil {
			return err
		}
		own := int64(0) // this reservation's hold is freed by the settlement
		if rerr == nil && r.State == ResHeld && r.ExpiresAt.After(op.now) {
			own = r.Tokens
		}
		avail := max(before.Left-(before.Held-own)-before.Debt, 0)
		res.Metered = true
		got, err := s.spend(ctx, tx, tenantID, op, LedgerSettle, in.Action, in.ActionID, min(cost, avail))
		if err != nil {
			return err
		}
		res.Charged = got
		if short := cost - got; short > 0 {
			kind := LedgerWouldRefuse
			if op.mode == contracts.TokenModeEnforce {
				kind, res.Debt = LedgerDebt, short // the action already happened
			} else {
				res.WouldRefuse = true
			}
			if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: kind, Action: in.Action,
				ActionID: in.ActionID, Tokens: -short, Mode: op.mode, Actor: op.actor, Reason: op.rowReason}); err != nil {
				return err
			}
		}
		if isPair {
			res.Billed = in.Action
		}
		if rerr == nil {
			if r.State == ResHeld {
				if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: op.now, Kind: LedgerRelease,
					Action: r.Action, ActionID: r.ActionID, Tokens: r.Tokens, Mode: op.mode, Actor: op.actor, Reason: "settled"}); err != nil {
					return err
				}
			}
			r.State, r.SettledTokens = ResSettled, &cost
			if err := s.st.updateReservation(ctx, tx, r, op.now); err != nil {
				return err
			}
		}
		if err := s.repayDebts(ctx, tx, tenantID, op); err != nil {
			return err
		}
		after, err := s.balanceTx(ctx, tx, tenantID, op)
		res.Available, cross = after.Available, balanceCross{before: before, after: after}
		return err
	})
	if err != nil {
		return s.failOpen(ctx, tenantID, res, retry, res.Tokens, op.mode, err)
	}
	s.afterBalance(ctx, tenantID, op, cross)
	return res, nil
}

// release frees a reservation (contracts.Tokens.Release).
func (s *service) release(ctx context.Context, tenantID uuid.UUID, action, actionID string) (contracts.TokenResult, error) {
	res := contracts.TokenResult{Action: action, ActionID: actionID}
	if err := checkTokenInput(action, actionID, 0); err != nil {
		return res, err
	}
	cfg, err := s.tokenSettings(ctx, tenantID)
	if err != nil {
		return s.failOpen(ctx, tenantID, res, retryPayload{Op: "release", Action: action, ActionID: actionID}, 0, "", err)
	}
	op := tokenOp{cfg: cfg, actor: actorString(ctx), now: s.clock(ctx)}
	op.mode, _ = s.tokenMode(ctx, tenantID, cfg.Tokens)
	res.Mode = op.mode
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockTokens(ctx, tx, tenantID); err != nil {
			return err
		}
		r, err := s.st.reservation(ctx, tx, tenantID, action, actionID, true)
		if apperr.IsNotFound(err) {
			return nil // never reserved (or not metered): nothing to free
		}
		if err != nil {
			return err
		}
		res.Metered = true
		if r.State != ResHeld {
			res.Replayed = true
		} else {
			if err := s.freeHold(ctx, tx, op, r, ResReleased, "released"); err != nil {
				return err
			}
			if err := s.repayDebts(ctx, tx, tenantID, op); err != nil {
				return err
			}
		}
		b, err := s.balanceTx(ctx, tx, tenantID, op)
		res.Available = b.Available
		return err
	})
	if err != nil {
		return s.failOpen(ctx, tenantID, res, retryPayload{Op: "release", Action: action, ActionID: actionID}, 0, op.mode, err)
	}
	return res, nil
}

// freeHold ends a held reservation (released or expired) with its release row.
func (s *service) freeHold(ctx context.Context, tx pgx.Tx, op tokenOp, r Reservation, state, reason string) error {
	if _, err := s.st.insertLedger(ctx, tx, LedgerEntry{ID: ids.New(), TenantID: r.TenantID, At: op.now, Kind: LedgerRelease, Action: r.Action,
		ActionID: r.ActionID, Tokens: r.Tokens, Mode: modeOrNil(r.Mode), Actor: op.actor, Reason: reason}); err != nil {
		return err
	}
	r.State = state
	return s.st.updateReservation(ctx, tx, r, op.now)
}
