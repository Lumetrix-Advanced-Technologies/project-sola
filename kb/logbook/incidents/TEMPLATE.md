# INC-NNNN — <short title: what broke, in plain words>

> Copy this file to `INC-NNNN-short-slug.md`, replace every `<…>`, delete the guidance in *italics*, and add the
> row to the index in [`README.md`](README.md). Blameless: describe systems and decisions, never blame people.
> Do **not** put PII, secrets, phone numbers or customer names here.

| Field | Value |
|---|---|
| **Incident** | INC-NNNN (ops console `platform.incidents.code`) |
| **Severity** | SEV? (final classification; note the peak severity if it changed) |
| **Status** | Draft / In review / Final |
| **Module(s)** | `<module ids>` |
| **Tenants affected** | `<number or slugs>` |
| **Opened** | `YYYY-MM-DD HH:MM +06:00` |
| **Mitigated** | `YYYY-MM-DD HH:MM +06:00` |
| **Resolved** | `YYYY-MM-DD HH:MM +06:00` |
| **Duration of impact** | `<h m>` |
| **Incident commander** | `<role/name>` |
| **Postmortem author** | `<role/name>` |
| **Postmortem review date** | `YYYY-MM-DD` |

## 1. Summary

*Three to five sentences a founder can read in one minute: what happened, who was affected, how long, how it
ended, and the single most important lesson.*

## 2. Impact

*Quantify. Merchants and customers affected; orders delayed/lost/mis-decided; messages unanswered; money posted
wrongly or delayed (৳ and count); data exposed (categories and count — never the data itself); SLO burn;
support contacts. State what was **not** affected, so the reader does not have to guess.*

| Dimension | Measure |
|---|---|
| Tenants | |
| Orders affected | |
| Customers affected | |
| Money (৳, minor units in brackets) | |
| Data exposure | none / categories and counts |
| SLO / error-budget impact | |

## 3. Timeline (Asia/Dhaka, +06:00)

*Facts in time order, with the source (alert, log, chat, console). Include when we **knew**, not only when it
happened. Copy the ops console timeline here.*

| Time | Event | Source |
|---|---|---|
| `HH:MM` | Trigger (deploy, settings change, provider event, traffic spike) | |
| `HH:MM` | First symptom | |
| `HH:MM` | Detected (alert / merchant report / engineer) | |
| `HH:MM` | Incident opened, IC assigned | ops console |
| `HH:MM` | Hypothesis tried and result | |
| `HH:MM` | Mitigation applied | |
| `HH:MM` | Recovery confirmed (what was checked) | |
| `HH:MM` | Resolved | |

## 4. Detection

*How did we find out? Which alert fired, or should have? Time from first symptom to detection. If a merchant told
us first, say so — that is a finding about our monitoring, not about the merchant.*

## 5. Root cause (5 whys)

*Keep asking "why" until you reach a missing control, an unreviewed decision or missing information — not a person.*

1. **Why** did the merchants see `<symptom>`? Because …
2. **Why** did that happen? Because …
3. **Why** …? Because …
4. **Why** …? Because …
5. **Why** …? Because `<root cause>`.

**Contributing factors:** *conditions that made it worse or harder to find (missing runbook, noisy alert,
unclear ownership, a known bug left open).*

## 6. Resolution and recovery

*What we did to stop the bleeding (mitigation) and what we did to fix it properly (resolution). State the commands,
settings, kill switches, replays and reconciliations used, and how we verified correct state afterwards (queries,
counts, ledger checks). If data needed repair, say how it was repaired — ledger corrections are **reversals**, never edits.*

## 7. What went well

*Controls that worked: the alert that fired, the runbook that was right, the kill switch that contained it.*

-

## 8. What went poorly

*Gaps: slow detection, missing runbook, unclear roles, confusing tooling.*

-

## 9. Where we got lucky

*Things that could have made this worse but did not by design. Luck is a finding.*

-

## 10. Action items

*Each item has an owner and a due date, and is one of: **prevent** (stops recurrence), **detect** (finds it
sooner), **mitigate** (reduces impact). Prefer controls that are tested or enforced (CI check, alert, lint, guard in
code) over reminders.*

| # | Action | Type | Owner | Due | Status | Link |
|---|---|---|---|---|---|---|
| 1 | | prevent | | YYYY-MM-DD | open | BUG-NNNN / PR |
| 2 | | detect | | | | |
| 3 | | mitigate | | | | |

## 11. Links

* Ops console incident: `INC-NNNN`
* Bugs: [BUG-NNNN](../bugs.md) *(log every defect found, even if already fixed)*
* ADRs / decisions: [ADR-NNNN](../../adr/) · D-NNN in the [decision log](../../decisions/decision-log.md)
* Runbooks changed or created: [`../../runbooks/`](../../runbooks/)
* Customer communication sent: `<link or "none">`
* Graphs / queries / log searches (no PII): `<links>`

## 12. Lessons

*One to three sentences that should change how we build or operate. These are what the quarterly review reads.*
