package flags

// SetTestHookLoaded installs a hook that runs after a scope was read from the database and before it is cached
// (tests only; nil removes it).
func SetTestHookLoaded(f func()) { testHookLoaded = f }
