// Package e2e is Owletly's black-box end-to-end suite. It drives a RUNNING owletly-core over HTTP the way a
// customer (public checkout / play / advance-payment pages), a merchant (tenant API) and an operator
// (/ops/v1) would, plus the provider webhooks a courier, telephony gateway or wallet would send, and asserts
// on the state of the module under test AND on the state other modules derived from it (books, crm, pulse,
// shield, stock …) through their own APIs.
//
// The suite only talks HTTP (stdlib only, no internal imports) and is skipped unless OWLETLY_E2E_BASE_URL is
// set, so `go test ./...` stays hermetic. Run it with `make e2e` against a local stack; see
// kb/runbooks/e2e.md for the environment variables, the scenarios and how to read a failure.
package e2e
