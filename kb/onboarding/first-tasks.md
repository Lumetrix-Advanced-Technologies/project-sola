# Onboarding — First tasks

> Status: **Living** · Owner: Architecture · Created 2026-12-18 · Last reviewed 2026-12-19 · Issue list chosen on
> 2026-12-18 from the open S4 bugs in [`../logbook/bugs.md`](../logbook/bugs.md), leaving out those the fix round open
> that day is changing; Architecture re-derives it once that round is committed · Start page: [onboarding](README.md)
> · Companions: [how we work](how-we-work.md), [cheat sheet](cheat-sheet.md)
> Goal: by the end of your first day, a small, real fix is on a pull request with its regression test, its bug-log
> note and its changelog line. Then a list of good first issues for the days after.

Contents (day one: §1 and §2; later: §3 to §5): 1 Before you start · 2 A guided first change (BUG-0983) ·
3 Good first issues · 4 Not good first issues · 5 When you are stuck

---

## 1. Before you start

This page fills the first-change slots of the one-day plan ([start page](README.md) §4, from 4:15). You need:

- [ ] The stack running with the demo workspace and `/readyz` answering ([set up your machine](setup.md) §3 to §10).
- [ ] The demo owner signed in to the console (logins: [start page](README.md) §3; development only).
- [ ] The rules read ([start page](README.md) §5) and [how we work](how-we-work.md) §2 to §5.
- [ ] The GitHub CLI signed in (`gh auth status`) and push access to the repository ([start page](README.md) §1).
- [ ] Your issue, agreed with your lead: one per newcomer. Only one person takes BUG-0983 (§2); everyone else does the
      same steps on an issue from §3.
- [ ] A look at how a module is built: "How to build a module" in [`services/core/README.md`](../../services/core/README.md)
      and, for the change below, [billing.md §3.14](../architecture/modules/billing.md) (action tokens).

**Is anyone else fixing it?** The bug index does not always say. Before you start, check all three:

```bash
git fetch origin
git log --oneline -S 'BUG-NNNN' origin/dev -- services apps packages   # code that already names it
gh pr list --state open --search 'BUG-NNNN'                                  # an open pull request about it
grep -n 'BUG-NNNN' kb/logbook/bugs.md | head -3                              # its status: Open, In progress, Fixed
```

Then ask your lead whether an orchestrated fix round is open and touches it: such a round works on the files for
hours before it commits, so none of the three commands sees it yet.

## 2. A guided first change (BUG-0983)

**Read this section even when BUG-0983 is no longer open.** It is the worked example of the whole loop; if the bug is
taken or fixed, do the same steps on your issue from §3.

[BUG-0983](../logbook/bugs.md#bug-0983) is small, real and safe: wording in one Go package, a unit test with no
database and a few KB lines. It touches every step a bigger change has.

**The bug.** `GET /v1/billing/tokens` tells the owner how long an unused token pack can be refunded. The sentence is
built with a fixed plural, so when an operator sets the window to one day it reads "within 1 business days". The
console and owletly.com already say "1 business day".

### Step 1. Read the entry and confirm it is yours

```bash
grep -n 'BUG-0983' kb/logbook/bugs.md      # the index row and the entry; both should say Open
```

Run the three checks of §1 with `BUG-0983`. Then read the whole entry: symptom, root cause and the suggested fix. The
log is append-only; you will add to this entry, never rewrite it.

### Step 2. Branch

```bash
git fetch origin
gh pr list --state open                    # what is in flight; finished work lands on dev (runbooks/git-workflow.md)
git switch -c fix/bug-0983-business-day origin/dev
```

Why `dev` and not `master`, and why the `fix/` prefix: [how we work](how-we-work.md) §2 and the [git workflow runbook](../runbooks/git-workflow.md).

### Step 3. Find every occurrence

```bash
cd services/core
grep -rn '%d business day' --include=*.go internal/ | grep -v _test.go
```

You get two places in `internal/modules/billing`: the note in `tokens_http.go` (`tokensView`) and the
`refund_window_passed` refusal in `tokens_pack_refund.go`. Same mistake, same fix: fix both and say so in the bug note.
(Without the `grep -v` you also see two test files that only print the number; leave them.)

### Step 4. Write the failing test

Add a unit test to `internal/modules/billing/tokens_test.go` (package `billing`, so it can call unexported helpers;
it needs no database):

```go
// BUG-0983: a one-day pack refund window reads "1 business day", not "1 business days".
func TestBusinessDaysText(t *testing.T) {
	for n, want := range map[int]string{1: "1 business day", 3: "3 business days"} {
		if got := businessDaysText(n); got != want {
			t.Errorf("businessDaysText(%d) = %q, want %q", n, got, want)
		}
	}
}
```

```bash
go test ./internal/modules/billing/ -run TestBusinessDaysText    # fails: undefined: businessDaysText
```

That failure is your proof that the test guards the bug.

### Step 5. Fix it

In `tokens_http.go`, next to `rolloverAllowance` (which solves the same problem for months):

```go
// businessDaysText writes a refund window: "1 business day", "3 business days" (BUG-0983).
func businessDaysText(n int) string {
	if n == 1 {
		return "1 business day"
	}
	return fmt.Sprintf("%d business days", n)
}
```

Use it in `tokensView`:

```go
v.Notes = append(v.Notes, fmt.Sprintf("A token pack you have not used is refundable on request within %s of buying it.", businessDaysText(n)))
```

And in the refusal in `tokens_pack_refund.go`:

```go
fmt.Sprintf("an untouched pack is refundable within %s of its purchase (until %s)",
	businessDaysText(cfg.Pricing.Refunds.UnusedPackRefundBusinessDays), deadline.Format(time.RFC3339))
```

### Step 6. Run the checks

```bash
gofmt -l internal/modules/billing                # prints nothing
go vet ./internal/modules/billing/
go test ./internal/modules/billing/ -run 'TestBusinessDaysText|TestCatalogueViewsCarryTokenRules'
# the whole module, integration tests included (needs `make up`; takes a few minutes)
OWLETLY_TEST_DATABASE_URL='postgres://owletly:owletly@localhost:55432/postgres?sslmode=disable' \
  go test -p 2 ./internal/modules/billing/...
```

### Step 7. See it in the running API

Stop `make run` (Ctrl-C) and start it again so the new code serves :8080. Then:

```bash
API=localhost:8080
TOKEN=$(curl -s -X POST $API/public/v1/identity/auth/login -H 'content-type: application/json' \
  -d '{"email":"owner@dhakathreads.test","password":"owletly-dev-password"}' | jq -r .access_token)   # development only
curl -s -H "authorization: Bearer $TOKEN" $API/v1/billing/tokens | jq .notes
```

The demo catalogue's window is three business days (D-1133), so the note still reads "3 business days": you have
checked that the plural did not break. The singular is proven by the unit test.

### Step 8. Update the KB in the same change

1. **Bug log** ([`../logbook/bugs.md`](../logbook/bugs.md)). You write it yourself in your pull request, unless an
   orchestrated fix round is open: then you report the note below to its orchestrator, which appends it
   ([how we work](how-we-work.md) §5, "Who writes the two logs"). Change BUG-0983's status from `Open` to `Fixed` in
   its index row and in its entry's title line, then add a note under the entry:

   ```markdown
   * **Note (YYYY-MM-DD):** Fixed: `businessDaysText` (billing, tokens_http.go) writes "1 business day"; the note of
     `GET /v1/billing/tokens` and the `refund_window_passed` refusal (tokens_pack_refund.go) use it. Regression test:
     `TestBusinessDaysText` (services/core/internal/modules/billing/tokens_test.go). PR #NN.
   ```

2. **Changelog** ([`../changelog.md`](../changelog.md)). Under `## [Unreleased]`, in `### Fixed` (add the heading if it
   is missing):

   ```markdown
   * (billing) The token note and the pack-refund refusal say "1 business day" for a one-day window ([BUG-0983](logbook/bugs.md#bug-0983)).
   ```

3. **Module doc.** Search it for what you changed: `grep -n 'business day' kb/architecture/modules/billing.md`.
   §3.14.5 describes the pack refund window and how the console words its refusal; add one sentence there saying the
   API's note and its `refund_window_passed` detail use the singular too. A change of a field, a rule or a default
   would need more.
4. **Decision log: nothing.** You made no choice others could dispute: you matched the console's existing wording.
   Had you chosen, say, to change what the window counts, that would be a decision-log row
   ([how we work](how-we-work.md) §5).

### Step 9. Commit

```bash
cd "$(git rev-parse --show-toplevel)"
git status --short           # only your files
git diff --check             # no whitespace errors
git add services/core/internal/modules/billing/tokens_http.go \
        services/core/internal/modules/billing/tokens_pack_refund.go \
        services/core/internal/modules/billing/tokens_test.go \
        kb/logbook/bugs.md kb/changelog.md kb/architecture/modules/billing.md
git commit
```

Leave `kb/logbook/bugs.md` out of `git add` if you reported the note to a fix round instead (step 8).

```text
billing: say "1 business day" for a one-day pack refund window (BUG-0983)

GET /v1/billing/tokens built its pack-refund note with a fixed plural,
so a one-day window read "1 business days" (BUG-0983). A helper,
businessDaysText, now writes the singular; the refund_window_passed
refusal uses it too. The console and owletly.com already did.

Verified: gofmt, go vet and go test -p 2 ./internal/modules/billing/...
with the dev database; regression test TestBusinessDaysText.
```

### Step 10. Push and open the pull request

Write the description outside the repository (for example `~/pr-body.md`) so it is never committed. It has the four
sections of [how we work](how-we-work.md) §2 and ends with the checklist of [how we work](how-we-work.md) §5:

```markdown
## Summary

- **billing:** `businessDaysText` writes "1 business day" or "N business days"; the note of `GET /v1/billing/tokens` and the `refund_window_passed` refusal use it.
- **KB:** BUG-0983 closed with its regression test; changelog line; billing.md §3.14.5.

## Why

With the pack refund window set to one day, the API said "1 business days" (BUG-0983). The console and owletly.com already used the singular.

## Reviewer notes

- Wording only: no field, rule or default changed, so no decision-log row.

## Test plan

- [x] `gofmt -l`, `go vet ./internal/modules/billing/`
- [x] `go test -p 2 ./internal/modules/billing/...` with the dev database (new: `TestBusinessDaysText`)
- [x] `GET /v1/billing/tokens` on the restarted core still says "3 business days" for the demo workspace
- [ ] CI green

<the checklist of how-we-work.md §5, ticked>
```

```bash
git push -u origin feat/bug-0983-business-day
gh pr create --draft --base dev \
  --title 'billing: say "1 business day" for a one-day pack refund window (BUG-0983)' \
  --body-file ~/pr-body.md
gh pr checks --watch          # the four CI jobs (how we work §4)
```

### Step 11. Review and merge

When CI is green, or red only where the base branch is red too ([how we work](how-we-work.md) §4), mark it ready
(`gh pr ready`) and ask the reviewer your lead named ([start page](README.md) §1). Answer each comment with a commit,
not a force-push. Put the pull request number in the bug note (`PR #NN`) before merge. So far the repository owner has
merged every pull request.

That is the whole loop. Every change you make later is the same eleven steps, with more code in step 5.

## 3. Good first issues

Chosen on 2026-12-18 from the **open S4** bugs that the fix round open that day was not changing (owner:
Architecture, who re-derives the list after each round is committed). Statuses move: run the checks of §1 first, and
if the issue is taken, take the next one. Each link leads to the full entry, with the symptom, the root cause and a
suggested fix. Rows run roughly from smallest to largest. The round was also editing `billing.md`,
`event-catalog.md` and `contracts/billing.go` elsewhere, so rebase onto `dev` once it lands.

| Bug | Kind | Hint | Look at |
|---|---|---|---|
| [BUG-1037](../logbook/bugs.md#bug-1037) | Go, demo seed copy | Seeded conversations tell the customer an order "is confirmed" before it is ready for dispatch. Say "received" until `ready_for_dispatch`, like the live agent (BUG-0821, D-1507). | `services/core/internal/modules/closer/seed.go` (the `c01-nadia` line and `readableStatus`) |
| [BUG-1058](../logbook/bugs.md#bug-1058) | Docs | The module index footnote says a missing module doc means "not yet written", but `kb_docs_test.go` fails without one. Two test comments cite kb/README.md §5 where §7 is meant. | [modules/README.md](../architecture/modules/README.md), `packages/ui/src/markdown/kb-diagrams.test.ts` |
| [BUG-1000](../logbook/bugs.md#bug-1000) | Docs | billing.md §6.2 says `UpdateSubscription` is still "requested". It exists (`payment.SubscriptionUpdater`, used for modules and tiers); ladder-plan changes open a replacement checkout from the period end on purpose. | [billing.md §6.2](../architecture/modules/billing.md), `services/core/internal/integrations/payment/subscription_update.go` |
| [BUG-0992](../logbook/bugs.md#bug-0992) | Docs and code comments | Three comments say every month row of a revenue report falls inside the period. Outstanding balances stay under their month of issue, which can be earlier. Reword all three. | [billing.md §3.7](../architecture/modules/billing.md), `services/core/internal/contracts/billing.go` (`RevenueQuery`), `apps/ops/src/lib/revenue.ts` (`monthFigures`) |
| [BUG-0991](../logbook/bugs.md#bug-0991) | UI (ops) | The tenant Billing panel offers "Sync from Stripe" only when the rail is `stripe`. A Bangladesh workspace with an unadopted card-contingency checkout needs it too. Add a case to the panel's test. | `apps/ops/src/pages/tenant/BillingPanel.tsx`, `BillingPanel.test.tsx`; run `npm test -w @owletly/ops -- BillingPanel` |
| [BUG-0993](../logbook/bugs.md#bug-0993) | Go, small backend | The tax-profile note says "bKash or Nagad" even when one wallet is switched off. Pass the usable wallets into `profileView` and word the note with `walletList`, as `collectionNotice` does. | `services/core/internal/modules/billing/taxprofile.go`, `nagad.go` (`walletList`), `bkash.go` (`collectionNotice`), `tax_test.go` (`TestBDTaxProfileNoteNamesBothWallets`) |
| [BUG-0989](../logbook/bugs.md#bug-0989) | Go, small backend | A "trial ending, choose a plan" notice stays after the owner buys a plan. Dismiss that workspace's open `trial_ending` notices in the transaction that adopts a paid plan; prove it with a `testkit` integration test. | `services/core/internal/modules/billing/sweep.go` (`sweepTrial`), `store.go` (notifications), the subscribe and adoption paths |
| [BUG-1061](../logbook/bugs.md#bug-1061) | Docs, learn the events | The event catalog has no rows for four `notify.*` and four `billing.tokens.*` events, and its header counts are old. Add the rows (payload, consumers, status per D-054) and re-derive the counts. | [event-catalog.md](../architecture/event-catalog.md); `go run ./cmd/owletly modules --json` from `services/core`; `services/core/internal/modules/notify/module.go` |
| [BUG-1063](../logbook/bugs.md#bug-1063) | Docs, learn the ports | Overview §10.3 misses eight provided ports (notify's three, billing's `Tokens` and four more) and its intro count is old. Re-derive the table from the `ports.ProvideAs[contracts.X]` calls and each port's `ports.Get` callers. | [overview.md §10.3](../architecture/overview.md), `services/core/internal/modules/*/module.go`, `services/core/internal/contracts/` |

**After the fix round lands.** [BUG-1042](../logbook/bugs.md#bug-1042) (Go, test tooling): every `make e2e` run
prints a fake "e2e: waited 1s …" line from a hermetic unit test; send the note through an injectable writer (default
`os.Stderr`) and capture it in the test. Its files, `services/core/e2e/harness_test.go` (`settleJobs`) and
`settle_test.go`, were being edited by the round on 2026-12-18; take it only once the round is committed and the
entry still says Open.

For every one of them: a regression test where code changes (a test is impossible for pure wording in a doc; say so
in the note), the bug note, the changelog line, and the module doc if behaviour changed. Exactly as in §2.

## 4. Not good first issues

Some open S4 bugs look small but are not for a first week:

* **BUG-1057 and BUG-1060** (the contract does not list `notify`): the contract is binding and changes only through
  the Platform owner, with an ADR reference and a decision-log row (D-1536).
* **BUG-1059** (a broken row in the bug-log index): it is an edit of `logbook/bugs.md` itself, which the open fix
  round's orchestrator writes until the round is committed ([how we work](how-we-work.md) §5).
* **BUG-0986, BUG-1019, BUG-1031, BUG-1032** (old text in the demo fixtures): the fixtures are recorded from a running
  stack, not edited by hand ([demo runbook](../runbooks/demo.md)).

## 5. When you are stuck

* **The stack misbehaves:** [setup §14](setup.md) and [local-dev §10](../runbooks/local-dev.md) (troubleshooting),
  [local-dev §9](../runbooks/local-dev.md) (reset). Never prune Docker volumes on a shared machine.
* **Integration tests "pass" instantly:** they skip without `OWLETLY_TEST_DATABASE_URL`. Use `make test`, or export it
  as in §2 step 6.
* **A query returns zero rows although data exists:** RLS has no tenant set. Use `db.InTenantTx`, or see the
  [cheat sheet](cheat-sheet.md) §8.
* **"Why is it like this?"** Ask the history before a person:

  ```bash
  git log -S 'text you are looking at' --oneline -- <path>    # the commits that added or removed it
  grep -n '<file or function name>' kb/logbook/bugs.md       # bugs that touched it
  grep -n '\[billing\]' kb/decisions/decision-log.md          # a module's decisions, by its tag in brackets
  ```

* **Who owns it:** [start page](README.md) §8. The provider of a port owns `internal/contracts/<port>.go`.
* **You found another bug on the way:** log it, even if you fix it in the same change
  ([how we work](how-we-work.md) §5). That is how the team learns which mistakes recur.
