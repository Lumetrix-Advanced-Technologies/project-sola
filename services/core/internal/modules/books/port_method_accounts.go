package books

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
)

// contracts.MethodAccounts (an optional extension of the Invoicing port, BUG-1320): the money account a payment
// method's receipts post to, as RecordPayment resolves it (setting payment_method_accounts, then the chart's default).
// pos checks its till account against the cash method's.

var _ contracts.MethodAccounts = (*portImpl)(nil)

// MethodAccountCode implements contracts.MethodAccounts.
func (p *portImpl) MethodAccountCode(ctx context.Context, tid uuid.UUID, method string) (string, error) {
	st, err := p.s.settings(ctx, tid)
	if err != nil {
		return "", err
	}
	return st.methodAccount(strings.ToLower(strings.TrimSpace(method))), nil
}
