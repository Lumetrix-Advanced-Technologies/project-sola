package seed

import (
	"context"
	"fmt"
	"hash/fnv"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/settings"
)

// The helpers every seeder shares (D-1695, compaction K3): deterministic ids and "randomness", and crm's demo contacts,
// which the other modules' seeders refer to without importing crm (modules never import each other).

// ID is the deterministic id of a demo row: the UUIDv5 in the namespace ns of the tenant and the parts, written as text
// and joined with ":" ("<tenant>:contact:07"). A second `owletly seed` derives the same id and finds the row.
func ID(ns, tenantID uuid.UUID, parts ...any) uuid.UUID {
	b := []byte(tenantID.String())
	for _, p := range parts {
		b = fmt.Append(append(b, ':'), p)
	}
	return uuid.NewSHA1(ns, b)
}

// Hash is a stable 32-bit hash of key (FNV-1a): the demo data's deterministic "randomness".
func Hash(key string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return h.Sum32()
}

// Jitter is Hash(key) in [0, mod).
func Jitter(key string, mod int) int { return int(Hash(key) % uint32(mod)) }

// CRMNamespace is the UUIDv5 namespace of crm's demo ids (kb/architecture/modules/crm.md §4.1).
var CRMNamespace = uuid.MustParse("6f0c7f4e-2c1b-5a7d-9e1f-63726d736565")

// ContactID is the id of crm's demo contact n (1–40): ID(CRMNamespace, tenant, "contact", NN).
func ContactID(tenantID uuid.UUID, n int) uuid.UUID {
	return ID(CRMNamespace, tenantID, "contact", fmt.Sprintf("%02d", n))
}

// phoneOperators are the mobile operator prefixes the demo phones cycle through.
var phoneOperators = []string{"17", "18", "19", "15", "16", "13"}

// Phone is the E.164 phone of crm's demo contact n (1–40): "+880" + operator (cycling 17, 18, 19, 15, 16, 13) +
// "115000" + NN (1 → +8801711500001). Seeders that use it reach crm's seeded contact (Contacts.UpsertByPhone returns
// it, with its name, history and risk tags) instead of creating a duplicate.
func Phone(n int) string {
	return fmt.Sprintf("+880%s115000%02d", phoneOperators[(n-1)%len(phoneOperators)], n)
}

// PSID is the Messenger page-scoped id of demo contact n: "24" + 14 digits (7310000000 + n·7919).
func PSID(n int) string { return fmt.Sprintf("24%014d", 7310000000+n*7919) }

// IGSID is the Instagram-scoped id of demo contact n: "17841" + 11 digits (40000000000 + n·104729).
func IGSID(n int) string { return fmt.Sprintf("17841%011d", 40000000000+n*104729) }

// FillSettings gives a workspace's layer of moduleID's settings the values of want it does not hold yet (the demo
// shop's name, colours …); a key the workspace already set keeps its value, and nothing is written when no key is
// missing.
func FillSettings(ctx context.Context, store *settings.Store, tenantID uuid.UUID, moduleID string, want map[string]any) error {
	cur, err := store.Get(ctx, &tenantID, moduleID)
	if err != nil {
		return err
	}
	changed := false
	for k, v := range want {
		if _, ok := cur[k]; !ok {
			cur[k], changed = v, true
		}
	}
	if !changed {
		return nil
	}
	_, err = store.Set(ctx, &tenantID, moduleID, cur, "seed")
	return err
}
