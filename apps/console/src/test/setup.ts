// The console's test setup: the shared UI setup, plus the shell state that must not leak between tests. The active
// branch (shell/branch.ts) is remembered per workspace in localStorage like it is for a merchant; between tests it
// is forgotten, so a selection made in one test never shows up as the next test's filter.
import '../../../../packages/ui/src/test/setup'
import { afterEach } from 'vitest'
import { resetActiveBranch } from '../shell/branch'

afterEach(() => resetActiveBranch())
