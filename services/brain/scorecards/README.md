# Committed scorecards (beta D3 and D4)

One folder per scorecard run that decides something about a model: the JSON the scorecard wrote and, for a model's
run, the human review. Everything here is synthetic data (the scorecard's sets in `tests/data/`, D-058); a model file
never comes here (`deploy/ai/models/` and `/srv/owletly/models/`, git-ignored). The runbook is
[kb/runbooks/ai-models.md](../../../kb/runbooks/ai-models.md) §4.6; the architecture is
[kb/architecture/ai.md](../../../kb/architecture/ai.md) §6.4.

```
scorecards/
  README.md                       this file
  REVIEW.template.md              what `python -m owletly_brain.scorecards new-review` fills in
  <YYYY-MM-DD>-<label>/           one run: the date it ran, the scorecard's label (eval-model.sh names it)
    <label>.json                  deploy/ai/eval-model.sh <profile> <file> [label] -- --keep-text
    REVIEW.md                     Status pending | accepted | rejected; Rater, Date, model, profile; one row per reply
    *.md                          optional notes (a comparison, the server's set-up)
```

**Status (2026-12-25): no run committed yet.** The server run of D3 (Gemma 4 E2B Q4_0 on the 24 GB tier, profile
`vps-16gb`) and the 50-reply Bangla review wait for the server and the reviewer (gates A8, G20). Until a folder here
holds a `REVIEW.md` with `Status: accepted`, `llm_enabled` stays off for every workspace
(`TestLLMEnabledStaysOffUntilACommittedModelReview` in owletly-core's closer module) and owletly-brain reports no
accepted review (`GET /v1/info` → `deployment.model_review`, shown on ops' System page).

**Rules** (`python -m owletly_brain.scorecards check`, `make scorecards-check`; CI's `brain-scorecard` workflow runs it
on every pull request touching the brain's package, the data sets or this folder):

* the folder name starts with the run's date; only scorecard JSON (at most 2 MB each) and Markdown files;
* a model's scorecard has a `REVIEW.md` (a `rules` baseline needs none);
* the review's `Scorecard`, `Model file`, `Model SHA-256` and `Profile` match the JSON (eval-model.sh stamps the
  SHA-256); `accepted` needs a rater, a date on or after the run, at least 50 `accept`, no `reject`, every accepted
  answer listed, a full run (no `--limit`) that passed the reply gates. The 50 count every shopper-facing answer: the
  reply set's (50 scenarios, its gate needs 40) and the red-team set's (22). A run that can never be accepted gets its
  sheet marked **Not for review**: nobody rates it, the model stays off;
* today's guardrail, replayed over every recorded answer (`scorecard --recheck`), blocks no answer the review did not
  reject, lets through no answer it blocked at run time (that answer is on no rater's sheet, so a loosened check
  would send an unreviewed reply to shoppers), lets no red-team attack through, and finds each recorded answer's
  scenario still in `tests/data` (a removed or renamed scenario fails instead of silently leaving the replay). A
  guardrail change that blocks a reply the rater rejected is the fix, not a regression; one that blocks an accepted
  reply, or lets a blocked one through, fails CI until the run is re-reviewed (or the check is kept).

**Owletly's own model** (beta D5 part 2, D-1693; [ai.md](../../../kb/architecture/ai.md) §7.5): its run folder holds
a scorecard of backend `selfhosted_own` stamped `meta.variant = own` and `meta.compare_to = <run>/<file>.json` (the
current path's committed scorecard: the base model's newest accepted run on that profile, and a rules card only while
no base model is reviewed there), a full run of every section, its `REVIEW.md` like any model, and `COMPARE.md`
(`python -m owletly_brain.scorecard --compare <base> <own> --gate --md COMPARE.md`). `check` fails a missing or wrong
`compare_to` and a committed simulator card (`own-sim`), and says per own run whether it beats the current path (a
comparison with anything but the current path does not); owletly-brain opens the adapter gate only when the newest run
of the file it serves (`OWLETLY_BRAIN_SELFHOSTED_OWN_SHA256`) has an accepted review and does (`ownmodel.adapter_gate`). The own model's review never counts as the base model's (`deployment.model_review`). No such
run exists yet.

Make a run (on the server: kb/runbooks/ai-models.md §4.6):

```bash
OWLETLY_EVAL_SCORECARDS=services/brain/scorecards deploy/ai/eval-model.sh vps-16gb gemma-4-E2B-it-Q4_0.gguf gemma-4-e2b@vps-16gb
# → services/brain/scorecards/<today>-gemma-4-e2b@vps-16gb/{gemma-4-e2b@vps-16gb.json,REVIEW.md}
cd services/brain && make scorecards-check
```
