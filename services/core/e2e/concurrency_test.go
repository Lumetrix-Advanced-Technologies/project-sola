package e2e

import (
	"fmt"
	"os"
	"strconv"
	"sync"
	"testing"
)

// Scenario 5 — inventory integrity under concurrency.
//
// The last 3 units of a product are on sale and 12 customers (OWLETLY_E2E_RUSH) submit their checkout pages at the same instant
// (each their own link and phone). Exactly 3 orders may be created; everyone else is refused with
// insufficient_stock; stock never goes negative and on-hand + reserved add up to the orders. A second burst
// hammers ONE link with 6 identical submits (a customer double-tapping on a bad connection): one order. A third
// is a live stream: 15 viewers comment the code of the last 3 units at once — exactly 3 locks.
func TestInventoryConcurrency(t *testing.T) {
	e := E2E(t)
	const units = 3
	buyers := 12 // more than the API's default pool size on most dev machines (pgx: max(4, NumCPU))
	if n, err := strconv.Atoi(os.Getenv("OWLETLY_E2E_RUSH")); err == nil && n > units {
		buyers = n
	}
	p := e.NewProduct(t, ProductSpec{Label: "Last units", ListPrice: 120000, Cost: 60000, Qty: units})

	tokens := make([]string, buyers)
	bodies := make([]map[string]any, buyers)
	for i := range tokens {
		tokens[i] = e.StaffLink(t, []Line{{p.ID, 1}}, "")
		bodies[i] = SubmitBody(NewCustomer(fmt.Sprintf("Rush %d %s", i, e.RunID), 2), []Line{{p.ID, 1}}, "cod", "")
	}
	results := make([]*Res, buyers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range tokens {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = e.Public.call("POST", "/public/v1/checkout/links/"+tokens[i]+"/submit", bodies[i], []Opt{Idem(e.Uniq("rush"))})
		}(i)
	}
	close(start)
	wg.Wait()

	var created []string
	limited := 0
	for i, r := range results {
		recordTrail(t, r)
		switch {
		case r.Status == 201:
			created = append(created, r.J.Get("order_number").Str())
		case r.Status == 422 && r.J.Get("code").Str() == "insufficient_stock":
		case r.Status == 429: // per-IP public rate limit (burst 60): only with a large OWLETLY_E2E_RUSH from one machine
			limited++
		default:
			t.Errorf("buyer %d: unexpected answer\n%s", i, r.Dump())
		}
	}
	if limited > 0 {
		t.Logf("%d of %d submits were rate-limited (one client IP); %d orders created", limited, buyers, len(created))
		if len(created) > units {
			t.Fatalf("OVERSOLD: %d orders for %d units", len(created), units)
		}
		return
	}
	if len(created) != units {
		var b string
		for _, r := range results {
			b += r.Short() + "\n"
		}
		t.Fatalf("%d orders created for %d units (oversold or undersold):\n%s", len(created), units, b)
	}
	s, sr := e.Stock(t, p.ID)
	Check(t, sr, s.OnHand >= 0 && s.Reserved >= 0 && s.Available >= 0, "negative stock after the rush: %+v", s)
	Eq(t, sr, "on hand + reserved never exceed what was received", s.OnHand <= units && s.Reserved <= s.OnHand, true)
	Eq(t, sr, "available after selling the last units", s.Available, int64(0))
	for _, n := range created {
		o := e.OrderByNumber(t, n)
		e.WaitDispatched(t, o.J.Get("id").Str())
	}
	s = e.WaitStock(t, p.ID, "all three orders shipped", func(s StockLevel) bool { return s.OnHand == 0 && s.Reserved == 0 })
	Eq(t, sr, "available after shipping", s.Available, int64(0))

	// --- one link, six identical submits at once: one order ----------------------------------------------------
	q := e.NewProduct(t, ProductSpec{Label: "Double tap", ListPrice: 90000, Cost: 40000, Qty: 5})
	tok := e.StaffLink(t, []Line{{q.ID, 1}}, "")
	body := SubmitBody(NewCustomer("Double Tap "+e.RunID, 2), []Line{{q.ID, 1}}, "cod", "")
	taps := make([]*Res, 6)
	start = make(chan struct{})
	for i := range taps {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			taps[i] = e.Public.call("POST", "/public/v1/checkout/links/"+tok+"/submit", body, nil)
		}(i)
	}
	close(start)
	wg.Wait()
	numbers := map[string]bool{}
	for i, r := range taps {
		recordTrail(t, r)
		switch r.Status {
		case 200, 201:
			numbers[r.J.Get("order_number").Str()] = true
		case 409: // a tap that raced the first one may be told to retry; it must not create anything
		default:
			t.Errorf("tap %d: unexpected answer\n%s", i, r.Dump())
		}
	}
	if len(numbers) != 1 {
		t.Fatalf("double-tapping one link created %d different orders: %v", len(numbers), numbers)
	}
	s, sr = e.Stock(t, q.ID)
	Eq(t, sr, "one unit held/shipped for the double-tapped link", s.Available, int64(4))

	// --- a live stream: 15 viewers comment the code of the last 3 units at the same moment --------------------
	lp := e.NewProduct(t, ProductSpec{Label: "Live rush", ListPrice: 150000, Cost: 70000, Qty: units})
	sess := e.Owner.Post(t, "/v1/live/sessions", map[string]any{"title": "E2E rush " + e.RunID, "platform": "facebook",
		"featured": []map[string]any{{"code": "C4", "product_id": lp.ID}}}).Expect(t, 201)
	sid := sess.J.Get("id").Str()
	e.Owner.Post(t, "/v1/live/sessions/"+sid+"/start", map[string]any{}).Expect(t, 200)
	t.Cleanup(func() {
		e.Owner.call("POST", "/v1/live/sessions/"+sid+"/end", map[string]any{"release_locked": true}, nil)
	})
	const viewers = 15
	comments := make([]*Res, viewers)
	start = make(chan struct{})
	for i := range comments {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			comments[i] = e.Owner.call("POST", "/v1/live/sessions/"+sid+"/simulate-comment", map[string]any{"text": "C4 1ta",
				"author_id": e.Uniq(fmt.Sprintf("fb-rush%d", i)), "author_name": fmt.Sprintf("Rusher %d", i)}, nil)
		}(i)
	}
	close(start)
	wg.Wait()
	claimed := 0
	for i, r := range comments {
		recordTrail(t, r)
		switch {
		case r.Status != 200 && r.Status != 201:
			t.Errorf("viewer %d: comment not processed\n%s", i, r.Dump())
		case r.J.Get("comment.action").Str() == "claimed":
			claimed++
		case r.J.Get("comment.action").Str() != "out_of_stock":
			t.Errorf("viewer %d: unexpected outcome %q\n%s", i, r.J.Get("comment.action").Str(), r.Dump())
		}
	}
	Eq(t, nil, "live locks granted for the last units", claimed, units)
	ls, lsr := e.Stock(t, lp.ID)
	Eq(t, lsr, "units locked by the live claims", ls.Reserved, int64(units))
	Eq(t, lsr, "nothing left to lock", ls.Available, int64(0))
}
