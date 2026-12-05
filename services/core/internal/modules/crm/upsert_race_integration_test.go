package crm_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
)

// Concurrent upserts of a NEW phone all land on one contact (BUG found by the E2E scenario TestConnect, 2026-12-04):
// the losers of the insert race re-read the contact the winner created, but a shadowed error made each of them fail
// with "contact not found" — a channel order imported by its webhook and by the poll at the same moment lost its crm
// contact for good (no history, no stats; the disconnect erasure treated it as a masked buyer).
func TestUpsertByPhoneConcurrentNewPhone(t *testing.T) {
	env := newEnv(t)
	cp := contactsPort(t, env)
	for round := 0; round < 10; round++ {
		phone := fmt.Sprintf("+8801711%06d", 700+round)
		var wg sync.WaitGroup
		got := make([]contracts.Contact, 8)
		errs := make([]error, 8)
		for i := range got {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				got[i], errs[i] = cp.UpsertByPhone(context.Background(), env.Tenant, contracts.UpsertContactInput{Phone: phone,
					Name: "Race Buyer", Source: contracts.ChannelMarketplace})
			}(i)
		}
		wg.Wait()
		for i := range got {
			if errs[i] != nil {
				t.Fatalf("round %d caller %d: %v", round, i, errs[i])
			}
			if got[i].ID != got[0].ID {
				t.Fatalf("round %d: two contacts for one phone (%s, %s)", round, got[0].ID, got[i].ID)
			}
		}
		if c, err := cp.FindByPhone(context.Background(), env.Tenant, phone); err != nil || c.ID != got[0].ID {
			t.Fatalf("round %d: find %v %v", round, c.ID, err)
		}
	}
}
