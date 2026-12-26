package must

import (
	"errors"
	"fmt"
	"testing"
)

// recorder is a testing.TB that records what NoErr asks of it instead of ending the test.
type recorder struct {
	testing.TB
	helper bool
	fatal  []string
}

func (r *recorder) Helper()           { r.helper = true }
func (r *recorder) Fatal(args ...any) { r.fatal = append(r.fatal, fmt.Sprintln(args...)) }
func (r *recorder) Fatalf(format string, args ...any) {
	r.fatal = append(r.fatal, fmt.Sprintf(format, args...))
}

func TestNoErr(t *testing.T) {
	var r recorder
	NoErr(&r, nil)
	NoErr(&r, nil, "create order")
	if r.fatal != nil || !r.helper {
		t.Fatalf("nil error: fatal %q, helper %v", r.fatal, r.helper)
	}
	err := errors.New("boom")
	NoErr(&r, err)
	NoErr(&r, err, "create order")
	// t.Fatal(err) and t.Fatalf("create order: %v", err), as the three lines they replace wrote them
	if want := []string{"boom\n", "create order: boom"}; fmt.Sprint(r.fatal) != fmt.Sprint(want) {
		t.Fatalf("fatal %q, want %q", r.fatal, want)
	}
}
