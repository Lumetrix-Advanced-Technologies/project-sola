// Package all lists every Owletly module. It is the ONLY shared registration
// file (contract §4): adding a module means adding one line here. The
// registry sorts modules topologically by DependsOn, so order here only
// breaks ties.
package all

import (
	"github.com/patihash/owletly/core/internal/platform/module"

	"github.com/patihash/owletly/core/internal/modules/billing"
	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/modules/edu"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/live"
	"github.com/patihash/owletly/core/internal/modules/notify"
	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/modules/pilot"
	"github.com/patihash/owletly/core/internal/modules/play"
	"github.com/patihash/owletly/core/internal/modules/pos"
	"github.com/patihash/owletly/core/internal/modules/pulse"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/modules/try"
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
		connect.New(),
		notify.New(),
		pos.New(),
		pilot.New(),
	}
}
