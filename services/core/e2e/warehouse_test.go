package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// BUG-0965: stock provisions a fresh workspace's default warehouse from the tenant-created event, after the sign-up
// has answered. The suite waits for it (e.DefaultWarehouse) and TenantB.product never sends a receipt without a
// warehouse nor creates its SKU twice. Hermetic: a stub of the workspace's stock API, no stack needed.

// slowStock is a workspace's stock API whose warehouses appear only after the first empty polls.
type slowStock struct {
	mu         sync.Mutex
	emptyPolls int    // GET /v1/stock/warehouses answers an empty list this many times first
	warehouses string // then this data array
	polls      int
	products   int
	moves      []string // the warehouse_id of every receipt
}

func (s *slowStock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/stock/warehouses":
		s.polls++
		if s.polls <= s.emptyPolls {
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, s.warehouses)
	case "POST /v1/stock/products":
		s.products++
		if s.products > 1 {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"code":"sku_taken"}`)
			return
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":"product-1"}`)
	case "POST /v1/stock/moves":
		var in struct {
			Lines []struct {
				WarehouseID string `json:"warehouse_id"`
			} `json:"lines"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		for _, l := range in.Lines {
			s.moves = append(s.moves, l.WarehouseID)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":"move-1"}`)
	default:
		http.Error(w, `{"code":"not_found"}`, http.StatusNotFound)
	}
}

func stubEnv(url string) (*Env, *Client) {
	e := &Env{Cfg: Config{BaseURL: url, Timeout: 5 * time.Second}, RunID: "unit"}
	return e, e.As("ws-owner", "owner-token")
}

func TestDefaultWarehouseWaitsForStock(t *testing.T) {
	for _, tc := range []struct {
		name       string
		emptyPolls int
		warehouses string
		want       string
	}{
		{"provisioned_after_the_sign_up", 3, `[{"id":"wh-main","is_default":true}]`, "wh-main"},
		{"the_default_not_the_first", 0, `[{"id":"wh-2","is_default":false},{"id":"wh-main","is_default":true}]`, "wh-main"},
		{"one_warehouse_without_the_flag", 1, `[{"id":"wh-only"}]`, "wh-only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &slowStock{emptyPolls: tc.emptyPolls, warehouses: tc.warehouses}
			srv := httptest.NewServer(s)
			defer srv.Close()
			e, owner := stubEnv(srv.URL)
			if got := e.DefaultWarehouse(t, owner); got != tc.want {
				t.Fatalf("DefaultWarehouse = %q, want %q", got, tc.want)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.polls != tc.emptyPolls+1 {
				t.Fatalf("%d polls, want %d (the empty answers, then the warehouse)", s.polls, tc.emptyPolls+1)
			}
		})
	}
}

func TestTenantBProductWaitsForTheWarehouseAndIsMadeOnce(t *testing.T) {
	s := &slowStock{emptyPolls: 2, warehouses: `[{"id":"wh-main","is_default":true}]`}
	srv := httptest.NewServer(s)
	defer srv.Close()
	e, owner := stubEnv(srv.URL)
	b := &TenantB{ID: "tenant-b", Owner: owner}
	first, again := b.product(t, e), b.product(t, e)
	products, moves := s.seen()
	if first != "product-1" || again != first {
		t.Fatalf("product = %q then %q, want product-1 both times", first, again)
	}
	if products != 1 || len(moves) != 1 || moves[0] != "wh-main" {
		t.Fatalf("%d products created and receipts into %q; want one product and one receipt into wh-main (never an empty id)",
			products, moves)
	}

	// a product kept by a scenario that failed before its receipt is stocked by the next one, not created again
	// (409 sku_taken)
	kept := &TenantB{ID: "tenant-b", Owner: owner, productID: "product-1"}
	got := kept.product(t, e)
	products, moves = s.seen()
	if got != "product-1" || products != 1 || len(moves) != 2 || moves[1] != "wh-main" {
		t.Fatalf("product = %q after %d creations and receipts into %q; want the kept product-1 stocked into wh-main", got,
			products, moves)
	}
}

// seen returns how many products were created and the warehouse of every receipt so far.
func (s *slowStock) seen() (int, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.products, append([]string(nil), s.moves...)
}
