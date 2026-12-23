package shield_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// shield.network_erase_phone (E7): every network row of one phone goes, by number or by pseudonym, with the request
// reference audited and never the number; another phone's rows stay.
func TestNetworkErasePhone(t *testing.T) {
	h := newHarness(t)
	registered, ok := h.env.Deps.Platform.Registry.Get(shield.ModuleID)
	if !ok {
		t.Fatal("shield not registered")
	}
	mod := registered.(module.ActionRunner)
	pepper := h.env.Deps.Config.PIIPepper
	erased, kept := contracts.PhoneHMAC(pepper, "+8801711000777"), contracts.PhoneHMAC(pepper, "+8801711000778")
	// rows of two merchants about two phones, written through the network's SECURITY DEFINER functions
	now := time.Now()
	write := func(phone, contributor string, orders int, outcome bool) {
		t.Helper()
		if err := h.env.DB.InTenantTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
			for i := 0; i < orders; i++ {
				var ok bool
				if err := tx.QueryRow(h.ctx, `SELECT shield.net_record_order($1, $2, $3, 1::smallint, $4, $5)`,
					uuid.New(), "order:"+uuid.NewString(), phone, contributor, now).Scan(&ok); err != nil {
					return err
				}
			}
			if outcome {
				var ok bool
				return tx.QueryRow(h.ctx, `SELECT shield.net_record_outcome($1, $2, $3, 1::smallint, $4, 'refused', $5)`,
					uuid.New(), "order:"+uuid.NewString(), phone, contributor, now).Scan(&ok)
			}
			return nil
		}); err != nil {
			t.Fatalf("network fixture: %v", err)
		}
	}
	write(erased, "contrib-a", 2, true)
	write(erased, "contrib-b", 1, false)
	write(kept, "contrib-a", 1, true)

	run := func(key string, input map[string]any) (shield.NetworkEraseResult, error) {
		t.Helper()
		raw, _ := json.Marshal(input)
		out, err := mod.RunAction(h.ctx, module.ActionCall{Key: key, Input: raw, Confirm: true})
		if err != nil {
			return shield.NetworkEraseResult{}, err
		}
		return out.(shield.NetworkEraseResult), nil
	}
	// the request reference is required; the phone or its pseudonym, not both
	if _, err := run(shield.ActNetworkErasePhone, map[string]any{"phone": "01711000777"}); err == nil || apperr.From(err).Status() != 400 {
		t.Fatalf("no reason: %v", err)
	}
	if _, err := run(shield.ActNetworkErasePhone, map[string]any{"phone": "01711000777", "phone_hmac": erased, "reason": "PRIV-3"}); err == nil {
		t.Fatal("phone and pseudonym together accepted")
	}
	if _, err := run(shield.ActNetworkErasePhone, map[string]any{"phone_hmac": "not-a-pseudonym", "reason": "PRIV-3"}); err == nil {
		t.Fatal("bad pseudonym accepted")
	}
	// by number: four rows of the two merchants go, the other phone's stay
	res, err := run(shield.ActNetworkErasePhone, map[string]any{"phone": "01711000777", "reason": "PRIV-3: request of 2026-12-20"})
	if err != nil || res.DeletedRows != 4 || res.PhoneHMACPrefix != erased[:12] || res.PepperVersion != 1 {
		t.Fatalf("erase by number: %+v %v", res, err)
	}
	// again: nothing left (idempotent)
	if res, err := run(shield.ActNetworkErasePhone, map[string]any{"phone": "+8801711000777", "reason": "PRIV-3"}); err != nil || res.DeletedRows != 0 {
		t.Fatalf("second erase: %+v %v", res, err)
	}
	// by pseudonym (a forwarded request): the other phone
	if res, err := run(shield.ActNetworkErasePhone, map[string]any{"phone_hmac": strings.ToUpper(kept), "reason": "PRIV-4"}); err != nil || res.DeletedRows != 2 {
		t.Fatalf("erase by pseudonym: %+v %v", res, err)
	}
	// the earlier key still works, without a reference
	if res, err := run(shield.ActEraseNetworkPhn, map[string]any{"phone": "01711000778"}); err != nil || res.DeletedRows != 0 {
		t.Fatalf("alias: %+v %v", res, err)
	}
	// audited with the reference and a prefix of the pseudonym, never the number
	var rows []string
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		r, err := tx.Query(h.ctx, `SELECT resource_id || ' ' || after::text FROM platform.audit_log WHERE action = 'shield.network.phone_erased' ORDER BY at`)
		if err != nil {
			return err
		}
		defer r.Close()
		for r.Next() {
			var s string
			if err := r.Scan(&s); err != nil {
				return err
			}
			rows = append(rows, s)
		}
		return r.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 || !strings.HasPrefix(rows[0], erased[:12]) || !strings.Contains(rows[0], "PRIV-3: request of 2026-12-20") || !strings.Contains(rows[0], `"deleted_rows": 4`) && !strings.Contains(rows[0], `"deleted_rows":4`) {
		t.Fatalf("audit rows %v", rows)
	}
	for _, r := range rows {
		if strings.Contains(r, "01711000777") || strings.Contains(r, "01711000778") || strings.Contains(r, erased) {
			t.Fatalf("audit row carries the number or the full pseudonym: %s", r)
		}
	}
}
