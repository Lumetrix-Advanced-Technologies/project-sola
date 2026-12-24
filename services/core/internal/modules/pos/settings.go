package pos

import (
	"context"

	"github.com/google/uuid"
)

// Settings are the pos module settings (ops edits them globally or per tenant).
type Settings struct {
	// WalkInName is the customer name of a sale that names nobody.
	WalkInName string `json:"walk_in_name"`
	// TillAccountCode is the books account of the cash in the tills: it must be books' account of the cash method
	// (1101 Cash in hand by default), since sales' cash payments post there; the session variance and posted cash
	// movements use it too.
	TillAccountCode string `json:"till_account_code"`
	// CardTerminalAccountCode is the books account of what the merchant's own card terminal took and its acquirer
	// still owes (created when it is the default and the chart has none).
	CardTerminalAccountCode string `json:"card_terminal_account_code"`
	// VarianceAccountCode is where a session's cash over or short is posted at the close.
	VarianceAccountCode string `json:"variance_account_code"`
	// CashTransferAccountCodes are the accounts cash may be paid into the till from or out of it to, posted (petty cash,
	// the bank: a float top-up, a deposit of the takings). A posted paid-out may also name any expense account; nothing
	// else is posted from the counter (a cashier holds no books.journal.post).
	CashTransferAccountCodes []string `json:"cash_transfer_account_codes"`
	// MaxClockSkewMinutes bounds how far in the future a till's sold_at may be (the till's clock).
	MaxClockSkewMinutes int `json:"max_clock_skew_minutes"`
}

// Default account codes (books' chart, kb/architecture/modules/books.md).
const (
	defaultTillAccount     = "1101" // Cash in hand
	defaultCardTerminalAcc = "1154" // Card terminal clearing (created by pos)
	defaultVarianceAccount = "6990" // Rounding & settlement differences
)

var accountCode = map[string]any{"type": "string", "pattern": "^[0-9]{4}(\\.[0-9]{1,4})?$"}

func withDescription(base map[string]any, d string) map[string]any {
	out := map[string]any{"description": d}
	for k, v := range base {
		out[k] = v
	}
	return out
}

var settingsSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"properties": map[string]any{
		"walk_in_name": map[string]any{"type": "string", "minLength": 1, "maxLength": 80,
			"description": "Customer name of a counter sale that names nobody (receipt and order)."},
		"till_account_code": withDescription(accountCode,
			"Books account of the cash in the tills. Must be books' account of the cash payment method (1101 Cash in hand): the session variance and posted cash movements use it."),
		"card_terminal_account_code": withDescription(accountCode,
			"Books account of card payments taken on the merchant's own terminal, until its acquirer settles them (1154, created when missing)."),
		"variance_account_code": withDescription(accountCode,
			"Books account a session's cash over or short is posted to at the close (6990 Rounding & settlement differences)."),
		"cash_transfer_account_codes": map[string]any{"type": "array", "items": accountCode, "maxItems": 20, "uniqueItems": true,
			"description": "Books accounts cash may be paid into the till from, or out of it to, when posted (1102 Petty cash, 1110 and 1111 the bank). A posted paid-out may also name any expense account; no other account can be posted from the counter."},
		"max_clock_skew_minutes": map[string]any{"type": "integer", "minimum": 0, "maximum": 1440,
			"description": "How far in the future a till's sold_at may be (the till's clock) before the sale is refused."},
	},
}

func settingsDefaults() map[string]any {
	return map[string]any{
		"walk_in_name":                "Walk-in customer",
		"till_account_code":           defaultTillAccount,
		"card_terminal_account_code":  defaultCardTerminalAcc,
		"variance_account_code":       defaultVarianceAccount,
		"cash_transfer_account_codes": []any{"1102", "1110", "1111"},
		"max_clock_skew_minutes":      10,
	}
}

func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return Settings{}, err
	}
	return cfg, nil
}
