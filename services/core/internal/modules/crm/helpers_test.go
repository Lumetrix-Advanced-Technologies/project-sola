package crm_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

var ctx = context.Background()

func newEnv(t *testing.T) *testkit.Env {
	t.Helper()
	return testkit.New(t, crm.New())
}

// call performs a request, asserts the status and decodes the body into T.
func call[T any](t *testing.T, env *testkit.Env, method, path, token string, body any, want int) T {
	t.Helper()
	rec := env.Do(t, method, path, token, body)
	testkit.Status(t, rec, want)
	var zero T
	if rec.Body.Len() == 0 {
		return zero
	}
	return testkit.JSON[T](t, rec)
}

// problem performs a request and asserts status + problem code.
func problem(t *testing.T, env *testkit.Env, method, path, token string, body any, want int, code string) {
	t.Helper()
	rec := env.Do(t, method, path, token, body)
	if rec.Code != want || (code != "" && testkit.ProblemCode(rec) != code) {
		t.Fatalf("%s %s = %d %q, want %d %q: %s", method, path, rec.Code, testkit.ProblemCode(rec), want, code, rec.Body)
	}
}

type page[T any] struct {
	Data       []T     `json:"data"`
	NextCursor *string `json:"next_cursor"`
}

// publish writes an event for tenant to the outbox (occurredAt zero = now)
// and delivers the outbox.
func publish(t *testing.T, env *testkit.Env, tenant uuid.UUID, typ string, occurredAt time.Time, data any) events.Event {
	t.Helper()
	evt := events.MustNew(tenant, typ, "", data)
	evt.OccurredAt = occurredAt
	if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error { return env.Deps.Bus.PublishTx(ctx, tx, evt) }); err != nil {
		t.Fatal(err)
	}
	env.Drain(t)
	return evt
}

// outbox returns the data of tenant's events of type typ (oldest first).
func outbox(t *testing.T, env *testkit.Env, tenant uuid.UUID, typ string) []map[string]any {
	t.Helper()
	var out []map[string]any
	err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT data FROM platform.outbox WHERE tenant_id=$1 AND type=$2 ORDER BY created_at, id`, tenant, typ)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b []byte
			if err := rows.Scan(&b); err != nil {
				return err
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func contactsPort(t *testing.T, env *testkit.Env) contracts.Contacts {
	t.Helper()
	p, err := ports.Get[contracts.Contacts](env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func setSettings(t *testing.T, env *testkit.Env, values map[string]any) {
	t.Helper()
	if _, err := env.Deps.Settings.Set(ctx, &env.Tenant, crm.ModuleID, values, "test"); err != nil {
		t.Fatal(err)
	}
}

func setFlag(t *testing.T, env *testkit.Env, key string, on bool) {
	t.Helper()
	if err := env.Deps.Flags.Set(ctx, &env.Tenant, key, on, "test"); err != nil {
		t.Fatal(err)
	}
}

func createContact(t *testing.T, env *testkit.Env, token string, body map[string]any) crm.Contact {
	t.Helper()
	return call[crm.Contact](t, env, "POST", "/v1/crm/contacts", token, body, 201)
}

// orderEvent is the subset of the sales OrderEvent payload used in tests.
func orderEvent(orderID uuid.UUID, contactID *uuid.UUID, number string, total int64, extra map[string]any) map[string]any {
	m := map[string]any{"order_id": orderID, "number": number, "contact_id": contactID, "currency": "BDT", "total_minor": total,
		"channel": "messenger"}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

var _ = httpx.MaxLimit

// moduleCall builds a confirmed tenant action call (input "" = {}).
func moduleCall(key string, tenant uuid.UUID, input string) module.ActionCall {
	if input == "" {
		input = "{}"
	}
	return module.ActionCall{Key: key, TenantID: &tenant, Input: json.RawMessage(input), Confirm: true}
}
