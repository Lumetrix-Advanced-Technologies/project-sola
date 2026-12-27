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

## 4. Protection rules

The repository lives in the organisation **`Lumetrix-Advanced-Technologies`** (transferred from the personal account
`SHINO-01` on 2026-12-27; A9), private, on GitHub's **free** organisation plan. That plan gives the repository the
organisation's own Actions minutes (2,000 a month for private repositories) but still no branch protection or rulesets
on a private repository (the API answers *"Upgrade to GitHub Pro or make this repository public to enable this
feature"*; checked again after the transfer). The rules below are therefore **what to configure the day the
organisation moves to GitHub Team**. Until then they are a convention the two maintainers hold each other to, and the
parts that need no plan are in place: `CODEOWNERS`, the pull-request template, CI on every branch and pull request,
"delete head branches on merge", and squash as the default merge.

**`dev` is long-lived, and "delete head branches on merge" deletes it** when a `dev` → `master` pull request merges
(it did on 2026-12-27, PR #17, and `dev` was re-created from `master`). Promote to `master` from a `release/*` branch
cut from `dev` (§2), never from `dev` itself, or re-create `dev` from `master` straight after such a merge.

**Ruleset `protect-master`** (target: `master`):

| Rule | Setting |
|---|---|
| Restrict deletions | on |
| Block force pushes | on |
| Require a pull request before merging | on; **2 approvals**; dismiss stale approvals; require review from code owners; require approval of the most recent push; require conversation resolution |
| Require status checks | on, strict ("branches must be up to date"): `Go (core)`, `Python (brain)`, `TypeScript (console, ops, checkout, ui, sdk, deploy/web)`, `Deploy configs (compose, Caddy, gate, monitoring, scripts)` |
| Require linear history | off (release merges are merge commits) |
| Require signed commits | on once both maintainers sign (recommended) |
| Bypass list | nobody (the repository admin included; use a hotfix pull request instead) |

**Ruleset `protect-dev`** (target: `dev`): the same, with **1 approval** and squash merges only.

**Ruleset `release-branches`** (target: `release/**`, `hotfix/**`): block force pushes and deletions; require the
status checks; 1 approval.

**Tag rule** (target: `v*`): only maintainers may create tags; no deletion; no update.

**Repository settings** (`Settings → General`): default branch `master`; allow squash merging (default title: the pull
request title) and merge commits; disallow rebase merging; automatically delete head branches; require a linear
history off. `Settings → Actions`: require actions pinned to a full-length commit SHA (Dependabot keeps them current,
`.github/dependabot.yml`). `Settings → Environments → alpha`: required reviewers, the two key holders (deploy.md §8).

With the `gh` CLI, once the plan allows it (the JSON is in `.github/rulesets/`):

```bash
for f in .github/rulesets/*.json; do gh api -X POST repos/<owner>/<repo>/rulesets --input "$f"; done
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
