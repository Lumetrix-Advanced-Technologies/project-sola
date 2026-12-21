package app

import "time"

// SetSchemaGuardInterval shortens the worker's schema re-check (tests only) and returns a restore func.
func SetSchemaGuardInterval(d time.Duration) func() {
	old := schemaGuardInterval
	schemaGuardInterval = d
	return func() { schemaGuardInterval = old }
}
