// Package all lists every Owletly module. It is the ONLY shared registration
// file (contract §4): adding a module means adding one line here. The
// registry sorts modules topologically by DependsOn, so order here only
// breaks ties.
package all

import (
	"github.com/patihash/sola/core/internal/platform/module"

	"github.com/patihash/sola/core/internal/modules/billing"
	"github.com/patihash/sola/core/internal/modules/books"
	"github.com/patihash/sola/core/internal/modules/checkout"
	"github.com/patihash/sola/core/internal/modules/closer"
	"github.com/patihash/sola/core/internal/modules/crm"
	"github.com/patihash/sola/core/internal/modules/edu"
	"github.com/patihash/sola/core/internal/modules/identity"
	"github.com/patihash/sola/core/internal/modules/live"
	"github.com/patihash/sola/core/internal/modules/ops"
	"github.com/patihash/sola/core/internal/modules/payments"
	"github.com/patihash/sola/core/internal/modules/play"
	"github.com/patihash/sola/core/internal/modules/pulse"
	"github.com/patihash/sola/core/internal/modules/sales"
	"github.com/patihash/sola/core/internal/modules/shield"
	"github.com/patihash/sola/core/internal/modules/stock"
	"github.com/patihash/sola/core/internal/modules/try"
)

// Modules returns a fresh instance of every module.
func Modules() []module.Module {
	return []module.Module{
		identity.New(),
		books.New(),
		stock.New(),
		crm.New(),
		sales.New(),
		checkout.New(),
		payments.New(),
		shield.New(),
		closer.New(),
		live.New(),
		pulse.New(),
		try.New(),
		play.New(),
		ops.New(),
		billing.New(),
		edu.New(),
	}
}
