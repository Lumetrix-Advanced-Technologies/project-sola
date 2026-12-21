## What

<!-- One paragraph: what changes and why. Link the bug ids (BUG-NNNN) and decisions (D-NNNN) it touches. -->

## Checklist (kb/onboarding/how-we-work.md §5)

- [ ] Tests: every fix has a regression test named after its bug; the touched packages' tests, typecheck and lint pass locally
- [ ] Bug log: each defect found is in `kb/logbook/bugs.md` (append-only; status and the regression test named)
- [ ] Decisions: a choice worth remembering has a row in `kb/decisions/decision-log.md` (or an ADR when it is significant)
- [ ] Docs: the module doc, runbook or README that describes the behaviour is updated
- [ ] Changelog: `kb/changelog.md` has a line under the release in progress
- [ ] Migrations: forward-only, apply as the non-superuser owner, and `make migrate-verify` passes
- [ ] Security: no secret or real personal data in the diff; tenancy (RLS) and money (minor units + currency) rules kept
- [ ] Founders' decisions respected: D-587 (Owletly never holds buyer money), D-746 (no platform data for AI training), D-1120 (Nagad only for Owletly's own subscriptions), D-1081 (the name is "Owletly")

## How to verify

<!-- Commands or screens a reviewer can use. -->
