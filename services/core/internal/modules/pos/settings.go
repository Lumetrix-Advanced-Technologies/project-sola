package pos

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Settings are the pos module settings (ops edits them globally or per tenant).
type Settings struct {
	// WalkInName is the customer name of a sale that names nobody.
	WalkInName string `json:"walk_in_name" min:"1" max:"80" default:"Walk-in customer" doc:"Customer name of a counter sale that names nobody (receipt and order)."`
	// TillAccountCode is the books account of the cash in the tills: it must be books' account of the cash method
	// (1101 Cash in hand by default), since sales' cash payments post there; the session variance and posted cash
	// movements use it too.
	TillAccountCode string `json:"till_account_code" pattern:"^[0-9]{4}(\\.[0-9]{1,4})?$" default:"1101" doc:"Books account of the cash in the tills. Must be books' account of the cash payment method (1101 Cash in hand): the session variance and posted cash movements use it."`
	// CardTerminalAccountCode is the books account of what the merchant's own card terminal took and its acquirer
	// still owes (created when it is the default and the chart has none).
	CardTerminalAccountCode string `json:"card_terminal_account_code" pattern:"^[0-9]{4}(\\.[0-9]{1,4})?$" default:"1154" doc:"Books account of card payments taken on the merchant's own terminal, until its acquirer settles them (1154, created when missing)."`
	// VarianceAccountCode is where a session's cash over or short is posted at the close.
	VarianceAccountCode string `json:"variance_account_code" pattern:"^[0-9]{4}(\\.[0-9]{1,4})?$" default:"6990" doc:"Books account a session's cash over or short is posted to at the close (6990 Rounding & settlement differences)."`
	// CashTransferAccountCodes are the accounts cash may be paid into the till from or out of it to, posted (petty cash,
	// the bank: a float top-up, a deposit of the takings). A posted paid-out may also name any expense account; nothing
	// else is posted from the counter (a cashier holds no books.journal.post).
	CashTransferAccountCodes []string `json:"cash_transfer_account_codes" max:"20" unique:"true" elem.pattern:"^[0-9]{4}(\\.[0-9]{1,4})?$" default:"1102,1110,1111" doc:"Books accounts cash may be paid into the till from, or out of it to, when posted (1102 Petty cash, 1110 and 1111 the bank). A posted paid-out may also name any expense account; no other account can be posted from the counter."`
	// MaxClockSkewMinutes bounds how far in the future a till's sold_at may be (the till's clock).
	MaxClockSkewMinutes int `json:"max_clock_skew_minutes" min:"0" max:"1440" default:"10" doc:"How far in the future a till's sold_at may be (the till's clock) before the sale is refused."`
	// MaxOfflineHours bounds how old a till's sale may be when it reaches the server (B4 review): an offline sale
	// sold_at longer ago is refused (sold_too_long_ago) and the till holds it for the manager. It bounds what a late
	// sale can restate (a closed session no older than this) and the instant a counter sale is priced at.
	MaxOfflineHours int `json:"max_offline_hours" min:"1" max:"720" default:"72" doc:"How old an offline sale may be when the till sends it (sold_at): older, it is refused and held on the till for the manager, so a replay cannot restate a long-closed session or take a long-ended price."`
}

// defaultCardTerminalAcc is the default card_terminal_account_code (books' chart, kb/architecture/modules/books.md): pos
// creates it when the chart has none.
const defaultCardTerminalAcc = "1154"

func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return Settings{}, err
	}
	if cfg.MaxOfflineHours <= 0 { // a tenant override written before the setting existed
		cfg.MaxOfflineHours = 72
	}
	return cfg, nil
}

// maxOffline is how old a sale may be when it reaches the server.
func (c Settings) maxOffline() time.Duration { return time.Duration(c.MaxOfflineHours) * time.Hour }
