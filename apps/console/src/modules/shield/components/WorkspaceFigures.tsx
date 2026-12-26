import { Link } from 'react-router'
import { Card, CardBody, buttonClass } from '@owletly/ui'
import { useBranchScope } from '../../../shell/branch'

/**
 * Whether this session may ask for shield's workspace-wide figures (GET /v1/shield/stats, /calibration). They mix
 * outcomes, parcels, advance fees and network signals that have no branch, so core refuses them to a branch-scoped
 * member (403 branch_forbidden, BUG-1502). `ready` is false until /me has answered: nothing is asked before then.
 */
export function useWorkspaceFigures(): { ready: boolean; allowed: boolean } {
  const scope = useBranchScope()
  return { ready: !scope.loading, allowed: !scope.loading && !scope.scoped }
}

/** Shown to a branch-scoped member in place of a workspace-wide figure, with the narrowed screens to go to instead. */
export function WorkspaceFiguresNotice({ what }: { what: string }) {
  return (
    <Card>
      <CardBody className="flex flex-col gap-3">
        <p className="text-sm font-medium text-fg">{what} cover every branch of the workspace, so only members who reach every branch see them.</p>
        <p className="text-sm text-fg-muted">The scores, calls and advance payments of your branches’ orders are under Verification and Assessments.</p>
        <div className="flex flex-wrap gap-2">
          <Link to="/shield/verification" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
            Open verification
          </Link>
          <Link to="/shield/assessments" className={buttonClass({ variant: 'ghost', size: 'sm' })}>
            Open assessments
          </Link>
        </div>
      </CardBody>
    </Card>
  )
}
