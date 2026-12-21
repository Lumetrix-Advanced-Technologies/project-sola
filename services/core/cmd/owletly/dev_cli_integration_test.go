package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0995: `owletly dev prune-e2e` also drops the E2E workspaces it deleted from the payment simulators' state files
// (payment.ForgetSimulatorTenants) and says how many sessions went (text line; --json simulator_sessions_dropped). A
// workspace it keeps keeps its sessions; a dry run touches no file.
func TestDevPruneE2EForgetsSimulatorTenants(t *testing.T) {
	database := testkit.NewDB(t, identity.New())
	dir := t.TempDir()
	t.Setenv("OWLETLY_DATABASE_URL", testkit.URL(database))
	t.Setenv("OWLETLY_MIGRATE_DATABASE_URL", "")
	t.Setenv("OWLETLY_ENV", "dev")
	t.Setenv("OWLETLY_INTEGRATIONS_MODE", "simulator")
	t.Setenv("OWLETLY_NATS_URL", "")
	t.Setenv("OWLETLY_REDIS_URL", "")
	t.Setenv("OWLETLY_BRAIN_URL", "")
	t.Setenv("OWLETLY_KB_DIR", "")
	t.Setenv("OWLETLY_LOG_LEVEL", "error")
	t.Setenv("OWLETLY_SIM_STATE_DIR", dir)
	cli := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(args, &out)
		return out.String(), err
	}
	ctx := context.Background()
	workspace := func(slug, name string, created time.Time) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if err := database.InPlatformTx(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO platform.tenants (id, slug, name, created_at) VALUES ($1,$2,$3,$4)`, id, slug, name, created)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// a TEST payment of the workspace in the bKash simulator's file, as a running owletly-core would have left it
	pay := func(tenant uuid.UUID) string {
		t.Helper()
		k, err := payment.IdempotencyKey(tenant, payment.PurposeOrderPrepayment, "order-1", 1, "")
		if err != nil {
			t.Fatal(err)
		}
		s := payment.NewSimulator(ikit.Config{Name: payment.NameBkash}, payment.SimOptions{StateDir: dir})
		defer func() { _ = s.Close() }()
		a, err := s.CreatePayment(ctx, payment.PaymentRequest{IdempotencyKey: k, TenantID: tenant, Owner: payment.OwnerPayments,
			Purpose: payment.PurposeOrderPrepayment, Reference: "order-1", Amount: money.New(1000, "BDT"), Description: "Order 1",
			ReturnURL: "https://shop.test/return", CancelURL: "https://shop.test/cancel"})
		if err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	retrieve := func(id string) error {
		s := payment.NewSimulator(ikit.Config{Name: payment.NameBkash}, payment.SimOptions{StateDir: dir})
		defer func() { _ = s.Close() }()
		_, err := s.Retrieve(ctx, id)
		return err
	}
	stateFile := filepath.Join(dir, "payment", payment.NameBkash+".json")
	read := func() string {
		t.Helper()
		b, err := os.ReadFile(stateFile)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	old := time.Now().Add(-10 * 24 * time.Hour)
	gone := workspace("e2e-bd-sim0995a-abc", "E2E Pay sim0995a", old)
	recent := workspace("e2e-bd-sim0995b-abc", "E2E Pay sim0995b", time.Now())
	gonePay, recentPay := pay(gone), pay(recent)

	before := read()
	if out, err := cli("dev", "prune-e2e", "--dry-run"); err != nil || !strings.Contains(out, "would delete 1 E2E workspace(s)") ||
		strings.Contains(out, "payment simulator") {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if read() != before {
		t.Fatal("the dry run changed the simulator's file")
	}
	out, err := cli("dev", "prune-e2e")
	if err != nil || !strings.Contains(out, "deleted 1 E2E workspace(s)") ||
		!strings.Contains(out, "dev prune-e2e: dropped their 1 payment simulator session(s) from "+dir) {
		t.Fatalf("prune: %v\n%s", err, out)
	}
	if f := read(); strings.Contains(f, gone.String()) || strings.Contains(f, gonePay) || !strings.Contains(f, recent.String()) {
		t.Fatalf("the file after the prune:\n%s", f)
	}
	if err := retrieve(gonePay); !apperr.IsNotFound(err) {
		t.Fatalf("the deleted workspace's payment: %v", err)
	}
	if err := retrieve(recentPay); err != nil {
		t.Fatalf("the kept workspace's payment: %v", err)
	}

	// --json carries the count next to devprune's result
	again := workspace("e2e-bd-sim0995c-abc", "E2E Pay sim0995c", old)
	againPay := pay(again)
	out, err = cli("dev", "prune-e2e", "--json")
	if err != nil {
		t.Fatalf("prune --json: %v\n%s", err, out)
	}
	var res struct {
		Deleted    int `json:"deleted"`
		Workspaces []struct {
			ID uuid.UUID `json:"id"`
		} `json:"workspaces"`
		SimulatorSessions *int `json:"simulator_sessions_dropped"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Deleted != 1 || len(res.Workspaces) != 1 || res.Workspaces[0].ID != again ||
		res.SimulatorSessions == nil || *res.SimulatorSessions != 1 {
		t.Fatalf("prune --json: %+v %v\n%s", res, err, out)
	}
	if err := retrieve(againPay); !apperr.IsNotFound(err) {
		t.Fatalf("the deleted workspace's payment (--json): %v", err)
	}
	if err := retrieve(recentPay); err != nil {
		t.Fatalf("the kept workspace's payment (--json): %v", err)
	}
}
