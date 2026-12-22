# Sandbox runs

The record of every run of a live adapter against a provider's sandbox or test mode (beta plan A9; ADR-0026 §1 "built,
never live-tested"). Each run happens on the **staging set** ([deploy §7.3](../runbooks/deploy.md#73-the-staging-set-deployprodstagingsh)):
the production compose in live mode on a throwaway host with TEST credentials, never on the production server and never
on the alpha. A row here is what lets a provider's gate open (`payments.live_mode` per rail, connect per platform) and
what the "recorded run" status in [integrations/README](../architecture/integrations/README.md) points at; the runbooks
that ask for a run name the step list to follow: [payments §9](../runbooks/payments.md), [connect §10](../runbooks/connect.md),
[email and SMS](../runbooks/email-and-sms.md). Every failure a run finds is filed in [bugs.md](bugs.md) and referenced here.

No real money, no real shopper, no live key: TEST and sandbox credentials only (D-1676, accounts-and-secrets §1.4). Never
paste a credential or a token into this file; request ids, test transaction ids and the stack version are what belongs here.

## How to record a run

One section per run, newest first. Copy the template; keep the heading format `## YYYY-MM-DD <provider> — <what>` (the
provider as the adapter spells it: `stripe`, `bkash`, `sslcommerz`, `nagad`, `shopify`, …) so the entries can be listed —
and because the heading **is the reference** an operator pastes into the ops action `payments.open_live_rail {provider,
sandbox_run}` to open that payment rail for live money ([payments §9](../runbooks/payments.md), beta plan A5): the action
checks the date and the provider, and `owletly alpha status` then shows the run on the rail's gate. Date the heading with
your **local** date of the run (Dhaka, Sydney, …); the action accepts a heading dated up to one day past the UTC date, so
today's run opens its rail at once anywhere, and refuses anything later.

```markdown
## YYYY-MM-DD <provider> — <what was exercised>

- **Stack**: staging set, release `vX.Y.Z` (image digest …), `cli alpha status` output kept at <path or link>
- **Credential mode**: <provider test mode / sandbox name>, account owner Lumetrix (D-1675)
- **Runbook steps**: <payments.md §9 rows … / connect.md §10 steps … / meta.md §12 step 8>
- **Operator**: <name>; **witness** (if any): <name>

| Step | Request / event | Provider id (request id, event id, transaction id) | Result | Notes |
|---|---|---|---|---|
| 1 | … | … | pass / FAIL (BUG-xxxx) | … |

- **Outcome**: recorded run — gate may open / not yet (what is missing)
- **Bugs filed**: BUG-…
- **Fixtures**: which files under `services/core/internal/integrations/**/testdata` were replaced or confirmed by the recorded responses
```

## Runs

_None yet. The first run of the sandbox campaign (A9: Stripe test mode) creates the first entry._
