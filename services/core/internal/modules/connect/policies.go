package connect

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// policiesPort implements contracts.ConnectPolicies: the merchant's per-connection switches other modules honour.
//
// P2j (NEW-20, D-1077): automatic courier booking of a connection's merchant-shipped orders is the merchant's switch
// (PATCH /connections/{id} {"auto_courier_booking": true}), off by default. shield's auto-dispatch asks it before it
// books a courier for an imported order; an unknown or disconnected connection answers false.
type policiesPort struct{ s *service }

var _ contracts.ConnectPolicies = policiesPort{}

func (p policiesPort) AutoCourierBooking(ctx context.Context, tid, connID uuid.UUID) (bool, error) {
	var on bool
	err := p.s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		c, err := getConn(ctx, tx, connID, false)
		if apperr.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		on = c.Status != StatusDisconnected && c.Settings.AutoCourierBooking
		return nil
	})
	return on, err
}
