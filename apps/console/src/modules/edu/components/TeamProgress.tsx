import { useMemo } from 'react'
import { Users } from 'lucide-react'
import { ProblemError, identity, identityKeys, type Member } from '@owletly/sdk'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { edu, eduKeys, type MemberProgress, type TeamProgress as Team } from '@owletly/sdk/modules/edu'
import { Button, DateTime, Skeleton } from '@owletly/ui'
import { ProgressRing } from './ProgressRing'
import { eduProblem } from '../lib/problem'

/** One member's row: a name from the members list, else the start of the id (a member who left). */
export interface TeamRow extends MemberProgress {
  name: string
  email?: string
  percent: number
}

/**
 * Join the team's progress with the members list (names), most lessons completed first, then most recent activity.
 * Members who never opened a lesson are listed too (0 %), so the owner sees who has not started. Without the members
 * list (`null`: it could not be read) only the people with progress are listed, as "Member <id>". Exported for tests.
 */
export function teamRows(team: Team, members: readonly Member[] | null): TeamRow[] {
  const byId = new Map(team.members.map((m) => [m.user_id, m]))
  const rows: TeamRow[] = []
  const pct = (done: number) => (team.published_lessons > 0 ? Math.min(100, Math.round((done / team.published_lessons) * 100)) : 0)
  for (const m of members ?? []) {
    if (m.disabled_at) continue
    const p = byId.get(m.user_id) ?? { user_id: m.user_id, lessons_started: 0, lessons_completed: 0, quizzes_passed: 0, quiz_attempts: 0, courses_completed: 0, learning_days: 0 }
    byId.delete(m.user_id)
    rows.push({ ...p, name: m.name || m.email, email: m.email, percent: pct(p.lessons_completed) })
  }
  const unnamed = members ? 'Former member' : 'Member'
  for (const p of byId.values()) rows.push({ ...p, name: `${unnamed} ${p.user_id.slice(0, 6)}`, percent: pct(p.lessons_completed) })
  return rows.sort((a, b) => b.lessons_completed - a.lessons_completed || (b.last_activity_day ?? '').localeCompare(a.last_activity_day ?? '') || a.name.localeCompare(b.name))
}

/** Why the members list (names) could not be read: a role without users.read is told so, not "cannot open the academy". */
function membersProblem(error: unknown): string {
  if (error instanceof ProblemError && error.status === 403) return 'Your role cannot read the members list (users.read).'
  return eduProblem(error)
}

/**
 * B-10 (P2s): owners and admins see how far each person on the team has come in the academy. A failed read says why
 * with a retry (review 2: a failed members list used to leave the skeleton forever); without the members list the
 * progress still shows, without names.
 */
export function TeamProgress() {
  const team = useOwletlyQuery(eduKeys.team(), (c, { signal }) => edu.team(c, { signal }), { staleTime: 60_000, retry: false })
  const members = useOwletlyQuery(identityKeys.users({ limit: 100 }), (c, { signal }) => identity.listUsers(c, { limit: 100 }, { signal }), { staleTime: 60_000 })
  const rows = useMemo(
    () => (team.data && (members.data || members.isError) ? teamRows(team.data, members.data?.data ?? null) : null),
    [team.data, members.data, members.isError],
  )

  return (
    <section aria-labelledby="edu-team-h" className="mt-10 rounded-xl border border-line bg-surface">
      <header className="flex flex-wrap items-start justify-between gap-3 border-b border-line px-5 py-4">
        <div className="min-w-0">
          <h2 id="edu-team-h" className="flex items-center gap-2 font-display text-md font-semibold text-fg">
            <Users className="size-4 text-product" aria-hidden="true" />
            Your team’s learning
          </h2>
          <p className="text-sm text-fg-muted">
            Only owners and admins see this.{' '}
            {team.data
              ? `${team.data.published_lessons} lessons in ${team.data.published_courses} courses. ${
                  team.data.quiz_required ? 'A lesson with a quiz counts as done only when its quiz is passed.' : 'Quizzes are optional.'
                }`
              : null}
          </p>
        </div>
      </header>
      {team.isError ? (
        <div role="alert" className="flex flex-wrap items-center justify-between gap-3 px-5 py-4">
          <p className="min-w-0 text-sm text-down">{eduProblem(team.error)}</p>
          <Button size="sm" variant="secondary" loading={team.isFetching} onClick={() => void team.refetch()}>
            Try again
          </Button>
        </div>
      ) : !rows ? (
        <div className="flex flex-col gap-3 px-5 py-4">
          <Skeleton className="h-10 w-full" />
          <Skeleton className="h-10 w-full" />
        </div>
      ) : (
        <>
          {members.isError ? (
            <div role="alert" className="flex flex-wrap items-center justify-between gap-3 border-b border-line px-5 py-3">
              <p className="min-w-0 text-sm text-fg-muted">
                Names could not be loaded. {membersProblem(members.error)} People who have not opened a lesson are not listed.
              </p>
              <Button size="sm" variant="secondary" loading={members.isFetching} onClick={() => void members.refetch()}>
                Try again
              </Button>
            </div>
          ) : null}
          {rows.length === 0 ? (
            <p className="px-5 py-4 text-sm text-fg-muted">Nobody on the team has opened a lesson yet.</p>
          ) : (
            <ul className="divide-y divide-line" aria-label="Team members’ progress">
              {rows.map((r) => (
                <li key={r.user_id} className="grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-4 gap-y-1 px-5 py-3 sm:grid-cols-[auto_minmax(0,1fr)_auto]">
                  <ProgressRing percent={r.percent} size={40} label={`${r.name}: ${r.lessons_completed} of ${team.data!.published_lessons} lessons done`}>
                    <span className="text-[11px] font-medium tabular-nums text-fg">{r.percent}%</span>
                  </ProgressRing>
                  <div className="min-w-0">
                    <p className="truncate font-medium text-fg">{r.name}</p>
                    <p className="text-sm text-fg-muted">
                      {r.lessons_completed} of {team.data!.published_lessons} lessons · {r.quizzes_passed} {r.quizzes_passed === 1 ? 'quiz' : 'quizzes'} passed
                      {r.quiz_attempts > r.quizzes_passed ? ` (${r.quiz_attempts} tries)` : ''} · {r.courses_completed} {r.courses_completed === 1 ? 'course' : 'courses'}
                    </p>
                  </div>
                  <p className="col-start-2 text-xs text-fg-subtle sm:col-start-auto sm:text-right">
                    {r.last_activity_day ? (
                      <>
                        Last learned <DateTime value={r.last_activity_day} format="date" />
                        <span className="block">
                          {r.learning_days} {r.learning_days === 1 ? 'day' : 'days'} of learning
                        </span>
                      </>
                    ) : r.lessons_started || r.lessons_completed ? (
                      `${r.learning_days} ${r.learning_days === 1 ? 'day' : 'days'} of learning`
                    ) : (
                      'Not started yet'
                    )}
                  </p>
                </li>
              ))}
            </ul>
          )}
        </>
      )}
    </section>
  )
}
