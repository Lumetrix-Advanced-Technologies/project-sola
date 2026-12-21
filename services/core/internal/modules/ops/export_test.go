package ops

// SetCreateTenantCrash makes createTenant stop at stage ("before_owner": the tenant committed, the owner not asked for
// yet; "after_owner": the owner exists, nothing announced) with fn's error, without any compensation, as if the
// process died there (BUG-0133). nil clears it.
func SetCreateTenantCrash(m *Module, fn func(stage string) error) { m.svc.crash = fn }
