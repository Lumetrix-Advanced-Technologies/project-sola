# Runbook — Branches, releases and protection (the Git workflow)

> Status: **Living** · Owner: Architecture · Created 2026-12-22 · Asked by the founders on 2026-12-22 ("make the repo in
> GitHub have branch rules and proper branch hierarchy") · Code: `.github/` (`CODEOWNERS`, `pull_request_template.md`,
> `workflows/`), `Makefile` · Related: [onboarding — how we work](../onboarding/how-we-work.md) §2–§5 (the daily habits),
> [deploy](deploy.md) §6 and §8 (releases, CI), [accounts and secrets](accounts-and-secrets.md) A9 (the GitHub organisation)

Contents: 1 The branches · 2 The flow of a change · 3 Releases · 4 Protection rules · 5 Hotfixes · 6 History and the
one-off branches · 7 Limitations

---

## 1. The branches

| Branch | What it is | Who writes to it | Deploys to |
|---|---|---|---|
| `master` | **Production.** Every commit is releasable; releases are tags on it (`vX.Y.Z`). | pull requests from `release/*` and `hotfix/*` only | the server, by `deploy-alpha.yml` with a tag (deploy.md §6) |
| `dev` | **Integration.** Where finished work meets and CI proves it together. | pull requests from topic branches | nothing automatically; the Vercel demo project may track it ([demo §4.4](demo.md#44-vercel-the-chosen-host)) |
| `release/vX.Y` | **Stabilisation** of one release: only fixes, docs and the changelog. Cut from `dev`; merged into `master` and back into `dev`. | the release owner | a release candidate on the server if the founders want one |
| `feat/<topic>`, `fix/<bug-or-topic>`, `chore/<topic>` | **Topic branches**, short-lived, one purpose each. Branch from `dev`. | its author | — |
| `hotfix/<topic>` | An urgent production fix. Branch from `master`; merged into `master` **and** `dev`. | a maintainer | a patch tag |

Naming: `<type>/<kebab-topic>`; for a bug `fix/bug-NNNN-short-topic`. Delete a topic branch once its pull request is
merged (the repository deletes head branches on merge).

```mermaid
flowchart LR
  T[feat/x, fix/x, chore/x] -->|squash PR, 1 review| D[dev]
  D -->|cut| R[release/vX.Y]
  R -->|merge commit, 2 reviews, tag vX.Y.0| M[master]
  R -->|merge back| D
  M -->|branch| H[hotfix/x]
  H -->|merge, tag vX.Y.Z| M
  H -->|merge| D
  M -->|release.yml on the tag| I[signed images → deploy-alpha.yml]
```

## 2. The flow of a change

1. `git fetch origin && git switch -c feat/<topic> origin/dev`.
2. Work in small commits (how-we-work §3). Push early; open a **draft** pull request against **`dev`** so CI runs.
3. The pull request uses the template (`.github/pull_request_template.md`) and its checklist. `CODEOWNERS` names who
   must review which paths; money, tenancy, secrets and deployment need both maintainers.
4. Green CI (all four jobs, deploy.md §8) and the required reviews, then **squash-merge** into `dev` with the pull
   request's title as the commit subject. Never merge your own pull request without a review.
5. `dev` is never force-pushed. Nobody commits to `dev` or `master` directly; the rules in §4 refuse it.

## 3. Releases

1. When `dev` holds what the release needs, the release owner cuts `release/vX.Y` from `dev` and opens a pull request
   `release/vX.Y → master` titled `vX.Y.0: <name>`. Only fixes, the changelog (`kb/changelog.md`, the Unreleased
   section becomes the version), the version note in the KB index and docs land on it.
2. Green CI and both maintainers' approval, then a **merge commit** (not a squash: the history of a release is kept)
   into `master`, and the tag:
   ```bash
   git switch master && git pull --ff-only
   git tag -a vX.Y.0 -m "vX.Y.0: <name>" && git push origin vX.Y.0
   ```
   `release.yml` runs CI again and builds the signed images (deploy.md §8); `deploy-alpha.yml` deploys the tag when a
   key holder approves it in the `alpha` environment.
3. Merge `release/vX.Y` back into `dev` (a pull request, so CI runs), then delete it.

## 4. Protection rules and git hygiene

The repository lives in the organisation **`Lumetrix-Advanced-Technologies`** (transferred from the personal account
`SHINO-01` and made **public** on 2026-12-27), so GitHub's rulesets apply and its Actions minutes are free. The rules
below are **enforced by GitHub**, not a convention: the JSON of each is in `.github/rulesets/`, and a change to one is
a pull request like any other, applied with the command at the end of this section. **Repository admins may bypass
`protect-master`, `protect-dev` and `release-branches` when merging a pull request** (bypass mode *pull request*,
2026-12-28): they can merge without the approval, and with checks pending or failing (`gh pr merge <n> --admin`). It
is for the moments the other maintainer cannot review; a bypassed merge is recorded in the ruleset's insights. Direct
pushes, force pushes and deletions stay blocked for everyone, and branch names and release tags have no bypass.

| Ruleset | Target | What it enforces |
|---|---|---|
| `protect-master` | `master` | no deletion, no force push; a pull request with **1 approval** from a code owner who is not the last pusher, stale approvals dismissed on push, every review thread resolved; merge commits (releases) or squash (hotfixes); the required checks below, on a branch up to date with `master` |
| `protect-dev` | `dev` | the same, with **squash merges only** and a **linear history**; `dev` cannot be deleted, so "delete head branches on merge" no longer removes it when `dev` merges into `master` |
| `release-branches` | `release/**`, `hotfix/**` | no deletion, no force push; a pull request with 1 approval; squash; the required checks |
| `branch-names` | every other branch | a branch can only be **created** under `feat/`, `fix/`, `chore/`, `docs/`, `ci/`, `refactor/`, `test/`, `perf/`, `release/`, `hotfix/` or `dependabot/` (`master` and `dev` aside) |
| `release-tags` | tags `v*` | only maintainers create a tag; no deletion, no update |

**Required checks** (the job names of `ci.yml` and `hygiene.yml`): Go (core); Go (voice gateway) and its end-to-end
calls; Python (brain); TypeScript (console, ops, checkout, ui, sdk, deploy/web); Deploy configs (compose, Caddy, gate,
monitoring, scripts); Compaction guards (code budgets, file length, line width, knip, jscpd); Repository hygiene. A job
renamed in a workflow must be renamed in the rulesets in the same pull request, or every merge waits for a check that
never reports.

**Code owners** (`.github/CODEOWNERS`): every path names both maintainers, so either approves the other's change; an
author never approves their own (`require_last_push_approval`).

**Git hygiene** (`.github/scripts/hygiene.sh`, the required check *Repository hygiene*; run it before pushing with
`.github/scripts/hygiene.sh origin/dev`):

1. the branch name follows §1 (lower case, one of the prefixes above);
2. the pull request title says what kind of change it is: `type(scope): summary` (feat, fix, chore, docs, ci,
   refactor, test, perf, build, revert, style) or a release `vX.Y.Z: summary`, because the title becomes the squash
   commit's subject on `dev`;
3. no `fixup!`, `squash!`, `amend!` or WIP commit is left in the branch;
4. nothing that must never be committed: a real env file (only `*.env.example`), key material outside `testdata`,
   build output, local litter (`tmp/`, logs, editor and OS files);
5. no file over 5 MB;
6. no merge-conflict marker in a changed file.

**Repository settings:** default branch `master`; squash merging (title and body from the pull request) and merge
commits allowed, rebase merging off; head branches deleted on merge (`dev` is safe: its ruleset forbids deletion).
Security: secret scanning with push protection, Dependabot alerts and security updates (they open against the
default branch `master`: retarget each to `dev` with `gh pr edit <n> --base dev`; version updates target `dev` in
`.github/dependabot.yml`), private vulnerability reporting, CodeQL code scanning (default setup). Actions: every action pinned to a commit SHA
(`.github/scripts/check-pinned-actions.sh`); workflow runs on pull requests from forks wait for a maintainer's approval
(all outside contributors). `Settings → Environments → alpha`: required reviewers, the two key holders (deploy.md §8).

Re-apply every ruleset after editing its JSON (an existing ruleset is updated by its id):

```bash
R=repos/Lumetrix-Advanced-Technologies/project-sola
for f in .github/rulesets/*.json; do
  id=$(gh api "$R/rulesets" --jq ".[] | select(.name == \"$(jq -r .name "$f")\") | .id")
  if [ -n "$id" ]; then gh api -X PUT "$R/rulesets/$id" --input "$f"; else gh api -X POST "$R/rulesets" --input "$f"; fi
done
```

## 5. Hotfixes

```bash
git switch -c hotfix/<topic> origin/master      # fix, test, changelog line under a patch version
gh pr create --base master --title "vX.Y.Z: <what>"   # 2 approvals, green CI, merge commit, tag vX.Y.Z
gh pr create --base dev --head hotfix/<topic>         # the same fix into dev; then delete the branch
```

## 6. History and the one-off branches

Before 2026-12-22 the work landed through **stacked pull requests** (#1 to #5, each based on the one below, merged in
order into `master` on 2026-12-21). `dev` was created by the second maintainer on 2026-12-21 (Vercel hosting, three
commits) from the pre-merge `feat/alpha`, and was merged into `master` on 2026-12-22 together with this runbook. The
merged topic branches (`feat/alpha`, `feat/owletly-connect`, `feat/owletly-rebrand`, `feat/tax-revenue-bd-card-contingency`,
`chore/rename-sola-to-owletly`) were deleted the same day; their history is in `master`.

## 7. Limitations

- No protection is enforced by GitHub on the free personal plan (§4): a maintainer could push to `master` by mistake.
  Mitigation until the transfer: `git config branch.master.pushRemote no_push` on every clone, and the convention.
- `CODEOWNERS` requires a review only when protection asks for it; today it documents ownership and drives the
  reviewer suggestion.
- The release process has not been run end to end yet (no `vX.Y.Z` tag exists; `release.yml` was rehearsed only in
  CI's `workflow_call` path). The first real release is v0.8.0.
