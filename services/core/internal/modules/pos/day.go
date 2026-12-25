package pos

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// The POS day (public beta B5, pos.md §3.1): the sessions opened on a calendar date of the workspace's time zone, per
// branch, and whether the day reconciles — the till's cash plus the wallet and card receipts the cashiers recorded
// equal the sales less the refunds — with the non-cash receipts the merchant's own statement has confirmed (books'
// statement import, contracts.PaymentStatements) counted apart from those still awaiting it. Counter payments are
// record-only (D-587, D-1679): the day reads what was recorded and what books matched, and moves nothing.
//
// A session belongs to the day it opened: a shift past midnight stays whole, and a sale synced after its session
// closed (late, B4) counts in its own session's day, so a day's figures are the sum of its sessions' reports.

// daySession is a session of the day with its sales, returns and the cash its till should hold.
type daySession struct {
	ID, BranchID              uuid.UUID
	Open                      bool
	SalesCount, SalesMinor    int64
	Oversold, Late            int64
	ReturnsCount, RefundMinor int64
	ExpectedCash              int64 // closed: as counted at the close (restated by late sales); open: so far
	CountedCash, Variance     int64 // closed sessions only
}

// dayPayment is one row of pos.payments of the day: money taken (payment) or paid back (refund).
type dayPayment struct {
	SessionID      uuid.UUID
	Method, Kind   string
	AmountMinor    int64
	BooksPaymentID *uuid.UUID
}

// aggregateDay adds the sessions and payments of a day up per branch and over all of them (pure). confirmed holds the
// books payments a statement line was matched to. Branches are ordered by name, then id.
func aggregateDay(sessions []daySession, pays []dayPayment, confirmed map[uuid.UUID]bool, names map[uuid.UUID]string) (contracts.POSDayFigures, []contracts.POSDayFigures) {
	total := contracts.POSDayFigures{Methods: []contracts.POSDayMethod{}}
	byBranch := map[uuid.UUID]*contracts.POSDayFigures{}
	branchOf := map[uuid.UUID]uuid.UUID{}
	figures := func(b uuid.UUID) *contracts.POSDayFigures {
		f, ok := byBranch[b]
		if !ok {
			id := b
			f = &contracts.POSDayFigures{BranchID: &id, BranchName: names[b], Methods: []contracts.POSDayMethod{}}
			byBranch[b] = f
		}
		return f
	}
	for _, ss := range sessions {
		branchOf[ss.ID] = ss.BranchID
		for _, f := range []*contracts.POSDayFigures{&total, figures(ss.BranchID)} {
			f.Sessions++
			if ss.Open {
				f.OpenSessions++
			} else {
				f.CountedCashMinor += ss.CountedCash
				f.VarianceMinor += ss.Variance
			}
			f.SalesCount += ss.SalesCount
			f.SalesMinor += ss.SalesMinor
			f.ReturnsCount += ss.ReturnsCount
			f.RefundsMinor += ss.RefundMinor
			f.OversoldSales += ss.Oversold
			f.LateSales += ss.Late
			f.ExpectedCashMinor += ss.ExpectedCash
		}
	}
	for _, p := range pays {
		b, ok := branchOf[p.SessionID]
		if !ok {
			continue // not a session of the day (never: the caller reads the payments of these sessions)
		}
		for _, f := range []*contracts.POSDayFigures{&total, figures(b)} {
			m := methodRow(f, p.Method)
			if p.Kind == KindRefund {
				m.RefundsMinor += p.AmountMinor
				continue
			}
			m.Count++
			m.PaymentsMinor += p.AmountMinor
			if p.Method == MethodCash {
				continue
			}
			if p.BooksPaymentID != nil && confirmed[*p.BooksPaymentID] {
				m.ConfirmedCount++
				m.ConfirmedMinor += p.AmountMinor
			} else {
				m.AwaitingCount++
				m.AwaitingMinor += p.AmountMinor
			}
		}
	}
	finish := func(f *contracts.POSDayFigures) {
		f.NetMinor = f.SalesMinor - f.RefundsMinor
		for i := range f.Methods {
			m := &f.Methods[i]
			m.NetMinor = m.PaymentsMinor - m.RefundsMinor
			if m.Method == MethodCash {
				f.TillCashMinor += m.NetMinor
			} else {
				f.RecordedReceiptsMinor += m.NetMinor
				f.ConfirmedMinor += m.ConfirmedMinor
				f.ConfirmedCount += m.ConfirmedCount
				f.AwaitingMinor += m.AwaitingMinor
				f.AwaitingCount += m.AwaitingCount
			}
		}
		sort.Slice(f.Methods, func(i, j int) bool { return methodOrder(f.Methods[i].Method) < methodOrder(f.Methods[j].Method) })
		f.DifferenceMinor = f.NetMinor - f.TillCashMinor - f.RecordedReceiptsMinor
		f.Reconciled = f.DifferenceMinor == 0
	}
	finish(&total)
	branches := make([]contracts.POSDayFigures, 0, len(byBranch))
	for _, f := range byBranch {
		finish(f)
		branches = append(branches, *f)
	}
	sort.Slice(branches, func(i, j int) bool {
		if a, b := strings.ToLower(branches[i].BranchName), strings.ToLower(branches[j].BranchName); a != b {
			return a < b
		}
		return branches[i].BranchID.String() < branches[j].BranchID.String()
	})
	return total, branches
}

func methodRow(f *contracts.POSDayFigures, method string) *contracts.POSDayMethod {
	for i := range f.Methods {
		if f.Methods[i].Method == method {
			return &f.Methods[i]
		}
	}
	f.Methods = append(f.Methods, contracts.POSDayMethod{Method: method})
	return &f.Methods[len(f.Methods)-1]
}

// methodOrder lists cash first, then the methods as Methods names them (an unknown one last).
func methodOrder(m string) int {
	for i, x := range Methods {
		if x == m {
			return i
		}
	}
	return len(Methods)
}

// dayBounds is the instant a calendar date of loc starts and the instant the next one does ("" = today).
func (s *service) dayBounds(date string, loc *time.Location) (string, time.Time, time.Time, error) {
	var start time.Time
	if strings.TrimSpace(date) == "" {
		start = clock.StartOfDayIn(s.now(), loc)
	} else {
		d, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(date), loc)
		if err != nil {
			return "", time.Time{}, time.Time{}, fieldErr("date", "invalid", "a calendar date, YYYY-MM-DD")
		}
		start = d
	}
	end := time.Date(start.Year(), start.Month(), start.Day()+1, 0, 0, 0, 0, loc)
	return start.Format("2006-01-02"), start, end, nil
}

// day is GET /v1/pos/day and contracts.POSDays: the branches of the caller's scope (all of them for ops and other
// unscoped callers), or the one asked for.
func (s *service) day(ctx context.Context, tenantID uuid.UUID, date string, branchID *uuid.UUID) (contracts.POSDay, error) {
	scope, err := httpx.BranchScopeFrom(ctx).Narrow(branchID)
	if err != nil {
		return contracts.POSDay{}, err
	}
	zone, loc, zerr := contracts.WorkspaceZone(ctx, s.d.Ports, tenantID)
	if zerr != nil && ports.Has[contracts.Workspace](s.d.Ports) {
		s.d.Log.Warn("pos: workspace time zone unavailable; Dhaka days", "tenant_id", tenantID, "err", zerr)
	}
	day, start, end, err := s.dayBounds(date, loc)
	if err != nil {
		return contracts.POSDay{}, err
	}
	out := contracts.POSDay{Date: day, Timezone: zone, Currency: s.currency(ctx, tenantID), Branches: []contracts.POSDayFigures{}}
	var sessions []daySession
	var pays []dayPayment
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if sessions, err = s.st.daySessions(ctx, tx, start, end, scope); err != nil || len(sessions) == 0 {
			return err
		}
		ids := make([]uuid.UUID, len(sessions))
		for i := range sessions {
			ids[i] = sessions[i].ID
		}
		pays, err = s.st.dayPayments(ctx, tx, ids)
		return err
	})
	if err != nil {
		return out, err
	}
	// which non-cash receipts the merchant's statement confirmed (books; absent: every one awaits its statement)
	confirmed := map[uuid.UUID]bool{}
	ps, perr := ports.Get[contracts.PaymentStatements](s.d.Ports)
	out.StatementsAvailable = perr == nil
	if perr == nil {
		var books []uuid.UUID
		for _, p := range pays {
			if p.Kind == KindPayment && p.Method != MethodCash && p.BooksPaymentID != nil {
				books = append(books, *p.BooksPaymentID)
			}
		}
		if confirmed, err = statementMatched(ctx, ps, tenantID, books); err != nil {
			return out, err
		}
	}
	names := map[uuid.UUID]string{}
	if bs, err := s.branches(); err == nil && len(sessions) > 0 {
		if list, err := bs.ListBranches(ctx, tenantID); err == nil {
			for _, b := range list {
				names[b.ID] = b.Name
			}
		}
	}
	out.Total, out.Branches = aggregateDay(sessions, pays, confirmed, names)
	return out, nil
}

// statementBatch is how many payment ids one PaymentStatements call carries: books takes at most 5000 per call, and a
// workspace's day across its branches can hold more non-cash receipts than that (BUG-1354). A variable for the test.
var statementBatch = 5000

// statementMatched asks books which of the payments a statement confirmed, statementBatch ids at a time.
func statementMatched(ctx context.Context, ps contracts.PaymentStatements, tenantID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	for len(ids) > 0 {
		n := min(len(ids), statementBatch)
		m, err := ps.StatementMatches(ctx, tenantID, ids[:n])
		if err != nil {
			return nil, err
		}
		for id := range m {
			out[id] = true
		}
		ids = ids[n:]
	}
	return out, nil
}

// posDays implements contracts.POSDays (ops' tenant page).
type posDays struct{ s *service }

var _ contracts.POSDays = posDays{}

func (p posDays) POSDay(ctx context.Context, tenantID uuid.UUID, date string, branchID *uuid.UUID) (contracts.POSDay, error) {
	return p.s.day(ctx, tenantID, date, branchID)
}
