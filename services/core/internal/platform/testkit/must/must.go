// Package must ends a test on an error it did not expect, in one line instead of three (compaction R4,
// kb/architecture/compaction.md §17). It imports nothing but testing, so the tests of every package can use it (the
// platform's and the integrations' too, which cannot import testkit).
package must

import "testing"

// NoErr fails the test at the caller's line when err is not nil, with t.Fatal(err), or with a step named,
// t.Fatalf("<step>: %v", err): exactly
//
//	if err != nil {
//		t.Fatalf("create order: %v", err) // must.NoErr(t, err, "create order")
//	}
//
// err must be of the interface type error: a nil pointer of a concrete error type is a non-nil error here.
func NoErr(t testing.TB, err error, step ...string) {
	t.Helper()
	switch {
	case err == nil:
	case len(step) == 0:
		t.Fatal(err)
	default:
		t.Fatalf("%s: %v", step[0], err)
	}
}
