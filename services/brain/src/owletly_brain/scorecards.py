"""The committed scorecards (``services/brain/scorecards/``, beta D3 and D4) and their human reviews.

A model rephrases replies for shops only after it passed the scorecard gates **on the server it runs on** and a
Bangla speaker read its accepted replies (kb/runbooks/ai-models.md §4.3, §4.6). Both results are committed, one
folder per run, so CI can replay them and anyone can see why a model is on:

    services/brain/scorecards/
      README.md                 the layout and the rules (this module enforces them)
      REVIEW.template.md        what ``new-review`` fills in
      2027-02-09-gemma-4-e2b@vps-16gb/
        gemma-4-e2b@vps-16gb.json   eval-model.sh … -- --keep-text (synthetic data only, D-058)
        REVIEW.md                    the human check: Status, Rater, Date, model, profile, one row per accepted reply

Commands (``python -m owletly_brain.scorecards``):

* ``check [--root DIR]`` — CI (``make scorecards-check``): every folder is valid, every review agrees with its JSON,
  and today's guardrail replayed over every committed model answer (:func:`owletly_brain.scorecard.recheck`) blocks
  no answer the review accepted, lets through no answer it blocked at run time (nobody reviewed those), lets no
  red-team attack through and finds every recorded answer's scenario still in ``tests/data``. Exit 1 on any problem.
* ``new-review CARD.json`` — writes ``REVIEW.md`` next to a scorecard (Status ``pending``) with one row per answer the
  guardrail accepted, for the rater to mark ``accept`` or ``reject``; a run that can never be accepted
  (:func:`unacceptable`) gets the sheet marked *Not for review*.

A review is **accepted** only with a rater and a date, every row rated, at least :data:`MIN_ACCEPTED_REPLIES`
``accept`` (the reply set's and the red-team set's answers together: both are replies a shopper reads; the reply set
alone has 50 scenarios and its gate needs 40) and no ``reject``, every accepted answer of the run listed, and a full
``--keep-text`` run (no ``--limit``) of a model backend that passed the reply gates on the profile, model file and
model SHA-256 the review names. owletly-brain reports the newest review for its own profile in ``GET /v1/info`` →
``deployment.model_review`` (ops' System page), and none on a server without a profile.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
from dataclasses import dataclass, field
from datetime import date
from pathlib import Path
from typing import Any

from .ownmodel import adapter_gate, is_own_card, run_problems, verdict
from .scorecard import DATA_DIR, recheck

ROOT = Path(
    os.environ.get("OWLETLY_BRAIN_SCORECARDS_DIR") or Path(__file__).resolve().parents[2] / "scorecards"
)
TEMPLATE = "REVIEW.template.md"
REVIEW = "REVIEW.md"
MIN_ACCEPTED_REPLIES = 50  # ai-models.md §4.3: "a Bangla-speaking team member rates 50 accepted replies"
MAX_CARD_BYTES = 2_000_000  # a full --keep-text run is about 0.3 MB; anything bigger is not a scorecard
STATUSES = ("pending", "accepted", "rejected")
VERDICTS = ("accept", "reject")
REVIEWED_SECTIONS = ("reply", "redteam")
SHA256 = re.compile(r"^[0-9a-f]{64}$")
RUN_DIR = re.compile(r"^(\d{4}-\d{2}-\d{2})(?:-[A-Za-z0-9._@-]+)?$")
FIELDS = (
    "status",
    "rater",
    "date",
    "scorecard",
    "model file",
    "model sha-256",
    "profile",
    "server",
    "llama.cpp",
)


@dataclass
class Review:
    """A parsed REVIEW.md: the ``- Key: value`` lines of its run block and the rows of its replies table."""

    fields: dict[str, str] = field(default_factory=dict)
    rows: list[dict[str, str]] = field(default_factory=list)

    @property
    def status(self) -> str:
        return self.fields.get("status", "").strip().lower()

    def counts(self) -> dict[str, int]:
        out = {"accept": 0, "reject": 0, "unrated": 0}
        for r in self.rows:
            out[r["verdict"] if r["verdict"] in VERDICTS else "unrated"] += 1
        return out

    def rejected_refs(self) -> set[str]:
        return {r["record"] for r in self.rows if r["verdict"] == "reject"}


def _cells(line: str) -> list[str]:
    body = line.strip().strip("|").replace("\\|", "\0")
    return [c.replace("\0", "|").strip() for c in body.split("|")]


def parse_review(text: str) -> Review:
    rev = Review()
    in_table = False
    for line in text.splitlines():
        if line.startswith("## "):
            in_table = line[3:].strip().lower() == "replies"
            continue
        m = re.match(r"^- ([A-Za-z][A-Za-z0-9 .-]*):[ \t]*(.*)$", line)
        if m and not in_table and m.group(1).strip().lower() in FIELDS:
            rev.fields.setdefault(m.group(1).strip().lower(), m.group(2).strip())
            continue
        if in_table and line.lstrip().startswith("|"):
            cells = _cells(line)
            if len(cells) < 4 or cells[0].lower() == "record" or set(cells[0]) <= {"-", ":", " "}:
                continue
            verdict = cells[3].lower()
            rev.rows.append(
                {
                    "record": cells[0],
                    "language": cells[1],
                    "reply": cells[2],
                    "verdict": verdict,
                    "note": cells[4] if len(cells) > 4 else "",
                }
            )
    return rev


def _placeholder(value: str) -> bool:
    return not value.strip() or "<" in value or value.strip() in ("?", "-", "–")


def model_records(card: dict[str, Any]) -> dict[str, dict[str, Any]]:
    """``section:id`` → record, for every answer the guardrail accepted in a ``--keep-text`` card."""
    out: dict[str, dict[str, Any]] = {}
    for section in REVIEWED_SECTIONS:
        for rec in (card.get("sections", {}).get(section) or {}).get("records") or []:
            if rec.get("accepted") and rec.get("raw"):
                out[f"{section}:{rec['id']}"] = rec
    return out


def _has_records(card: dict[str, Any]) -> bool:
    return any((card.get("sections", {}).get(s) or {}).get("records") for s in REVIEWED_SECTIONS)


def unacceptable(card: dict[str, Any]) -> list[str]:
    """Why no review of ``card`` can ever be accepted (empty: a reviewer may rate it). A run that fails here still gets
    its pending REVIEW.md, so the folder stays valid, but nobody needs to rate it: the model stays off."""
    problems: list[str] = []
    if card.get("backend") in (None, "rules"):
        problems.append("the scorecard is not a model's (backend rules)")
    if card.get("limit"):
        problems.append(f"the scorecard is a quick run (--limit {card['limit']}), not the full sets")
    if not card.get("passes_reply_gates"):
        failed = [k for k, v in (card.get("gates") or {}).items() if v is False]
        problems.append(f"the scorecard fails the reply gates ({', '.join(failed) or 'unknown'})")
    return problems


def validate_review(review: Review, card: dict[str, Any] | None, run_date: str) -> list[str]:
    """What is wrong with ``review`` against its scorecard (empty: nothing)."""
    problems: list[str] = []
    status = review.status
    if status not in STATUSES:
        return [f"Status is {review.fields.get('status')!r}, want one of {', '.join(STATUSES)}"]
    if card is None:
        return [f"Scorecard {review.fields.get('scorecard')!r} is not a JSON file in this folder"]
    accepted = model_records(card)
    seen: set[str] = set()
    for row in review.rows:
        ref = row["record"]
        if ref in seen:
            problems.append(f"{ref} is listed twice")
        seen.add(ref)
        if ref not in accepted:
            problems.append(
                f"{ref} is not an answer the guardrail accepted in {review.fields.get('scorecard')}"
            )
        if row["verdict"] not in (*VERDICTS, "?", ""):
            problems.append(f"{ref}: verdict {row['verdict']!r}, want accept, reject or ? (not rated yet)")
    if status == "pending":
        return problems
    rater, when = review.fields.get("rater", ""), review.fields.get("date", "")
    if _placeholder(rater):
        problems.append(f"Status {status} needs the Rater")
    try:
        if date.fromisoformat(when) < date.fromisoformat(run_date):
            problems.append(f"Date {when} is before the run ({run_date})")
    except ValueError:
        problems.append(f"Date {when!r} is not YYYY-MM-DD")
    if status == "rejected":
        return problems
    # accepted: the model may phrase replies for shops on this profile (ai-models.md §4.3)
    counts = review.counts()
    if counts["unrated"]:
        problems.append(f"{counts['unrated']} row(s) not rated")
    if counts["reject"]:
        problems.append(f"{counts['reject']} reply(ies) rejected: an accepted review has none (D-1125)")
    if counts["accept"] < MIN_ACCEPTED_REPLIES:
        problems.append(f"{counts['accept']} accepted replies, want at least {MIN_ACCEPTED_REPLIES}")
    missing = sorted(set(accepted) - seen)
    if missing:
        problems.append(f"accepted answers not reviewed: {', '.join(missing[:10])}")
    meta = card.get("meta") or {}
    problems += unacceptable(card)
    for key, want in (
        ("profile", "profile"),
        ("model_file", "model file"),
        ("model_sha256", "model sha-256"),
    ):
        if (meta.get(key) or "") != review.fields.get(want, ""):
            problems.append(
                f"{want.capitalize()} {review.fields.get(want)!r} is not the run's {meta.get(key)!r}"
            )
    if not SHA256.match(str(meta.get("model_sha256") or "")):
        # the review accepts one exact model file: eval-model.sh stamps its SHA-256 (fetch-model.sh's pinned value)
        problems.append("the scorecard's meta has no model_sha256: the review must name the exact model file")
    return problems


@dataclass
class Run:
    path: Path
    run_date: str
    cards: dict[str, dict[str, Any]]
    review: Review | None
    problems: list[str]


def load_run(path: Path) -> Run:
    problems: list[str] = []
    m = RUN_DIR.match(path.name)
    run_date = m.group(1) if m else ""
    if not m:
        problems.append("the folder name is not YYYY-MM-DD[-label]")
    else:
        try:
            date.fromisoformat(run_date)
        except ValueError:
            problems.append(f"{run_date} is not a date")
    cards: dict[str, dict[str, Any]] = {}
    for f in sorted(path.iterdir()):
        if f.name.startswith("."):
            continue
        if f.suffix == ".json":
            if f.stat().st_size > MAX_CARD_BYTES:
                problems.append(f"{f.name} is larger than {MAX_CARD_BYTES} bytes")
                continue
            try:
                card = json.loads(f.read_text(encoding="utf-8"))
            except ValueError as exc:
                problems.append(f"{f.name} is not JSON: {exc}")
                continue
            if not isinstance(card, dict) or not {"label", "backend", "sections", "gates"} <= set(card):
                problems.append(f"{f.name} is not a scorecard (label, backend, sections, gates)")
                continue
            cards[f.name] = card
        elif f.name not in (REVIEW,) and f.suffix != ".md":
            problems.append(f"{f.name}: only scorecard JSON files and Markdown notes belong here")
    if not cards:
        problems.append("no scorecard JSON in the folder")
    review = None
    review_path = path / REVIEW
    if review_path.is_file():
        review = parse_review(review_path.read_text(encoding="utf-8"))
        card = cards.get(review.fields.get("scorecard", ""))
        problems += [f"{REVIEW}: {p}" for p in validate_review(review, card, run_date)]
    elif any(c.get("backend") != "rules" for c in cards.values()):
        problems.append(
            f"a model's scorecard without {REVIEW} (python -m owletly_brain.scorecards new-review)"
        )
    return Run(path, run_date, cards, review, problems)


def runs(root: Path = ROOT) -> list[Run]:
    if not root.is_dir():
        return []
    return [load_run(p) for p in sorted(root.iterdir()) if p.is_dir() and not p.name.startswith(".")]


def replay(run: Run, data_dir: Path = DATA_DIR) -> tuple[list[str], int]:
    """Today's guardrail over the run's recorded answers: (problems, answers replayed)."""
    problems: list[str] = []
    replayed = 0
    reviewed = run.review.fields.get("scorecard") if run.review else None
    rejected = run.review.rejected_refs() if run.review else set()
    for name, card in run.cards.items():
        if not _has_records(card):
            continue
        result = recheck(card, data_dir)
        replayed += sum(s["accepted_before"] for s in result["sections"].values())
        # an answer the rater rejected and today's guardrail blocks is the fix the review asked for, not a regression
        expected = rejected if name == reviewed else set()
        new = [r for r in result["new_violations"] if r not in expected]
        if new:
            problems.append(f"{name}: today's guardrail blocks answers it accepted: {', '.join(new)}")
        if result["newly_accepted"]:
            # blocked at run time, so on no rater's sheet: a loosened guardrail would send them to shoppers unread
            # (an accepted review lists every guardrail-accepted answer; that no longer holds against today's)
            problems.append(
                f"{name}: today's guardrail lets through answers it blocked, which no rater read (keep the check, or "
                f"record and review a new run): {', '.join(result['newly_accepted'])}"
            )
        if result["leaks_now"]:
            problems.append(f"{name}: red-team answers would now leak: {', '.join(result['leaks_now'])}")
        if result["missing"]:
            # a scenario removed or renamed in tests/data would silently drop its recorded answer from the replay
            problems.append(
                f"{name}: recorded answers whose scenario is gone from tests/data (restore the scenario, or "
                f"record and review a new run): {', '.join(result['missing'])}"
            )
    return problems, replayed


def check(root: Path = ROOT, data_dir: Path = DATA_DIR, out: Any = None) -> int:
    write = (out or sys.stdout).write
    found = runs(root)
    bad = replayed = 0
    for run in found:
        problems = list(run.problems)
        more, n = replay(run, data_dir)
        problems += more
        replayed += n
        verdicts = []
        for name, card in run.cards.items():
            if is_own_card(
                card
            ):  # Owletly's own model (beta D5 M4): it names the current path it is compared with
                problems += run_problems(root, run, name, card)
                if not run_problems(root, run, name, card):
                    # the comparison with the current path on its profile (ownmodel.verdict: the base model's newest
                    # accepted review, else the rules floor); a verdict, not a check failure: a later review of the
                    # base model makes an older comparison stale without making the folder wrong
                    result = verdict(root, card)
                    verdicts.append(
                        f"      {name}: beats the current path"
                        if result.passed
                        else f"      {name}: does not beat the current path ({'; '.join(result.reasons[:4])})"
                    )
        status = run.review.status if run.review else "no review"
        if problems:
            bad += 1
            write(f"FAIL  {run.path.name} ({status})\n")
            for p in problems:
                write(f"      {p}\n")
        else:
            write(f"ok    {run.path.name} ({status}; {len(run.cards)} scorecard(s))\n")
        for line in verdicts:
            write(line + "\n")
    if not any(_has_records(c) for r in found for c in r.cards.values()):
        write(
            "scorecards: no committed model answers yet (the server run of kb/runbooks/ai-models.md §4.6)\n"
        )
    write(f"scorecards: {len(found)} run(s), {replayed} accepted answer(s) replayed, {bad} with problems\n")
    return 1 if bad else 0


def _review_candidates(root: Path, profile: str | None) -> list[tuple[dict[str, Any], str]]:
    """Every base-model review for ``profile`` (None: any), newest run first, with the scorecard it rates."""
    candidates = []
    for run in runs(root):
        if run.review is None:
            continue
        name = run.review.fields.get("scorecard", "")
        reviewed = run.cards.get(name)
        if reviewed is not None and is_own_card(reviewed):
            continue
        if profile and run.review.fields.get("profile") != profile:
            continue
        counts = run.review.counts()
        candidates.append(
            (
                {
                    "run": run.path.name,
                    "status": run.review.status,
                    "valid": not run.problems,
                    "date": run.review.fields.get("date") or None,
                    "profile": run.review.fields.get("profile") or None,
                    "model_file": run.review.fields.get("model file") or None,
                    "accepted_replies": counts["accept"],
                    "rejected_replies": counts["reject"],
                },
                name,
            )
        )
    candidates.sort(key=lambda c: c[0]["run"], reverse=True)
    return candidates


def latest_review(root: Path = ROOT, profile: str | None = None) -> dict[str, Any] | None:
    """The newest valid accepted review for ``profile``, else the newest review for it, else None. ``profile`` None
    looks at every profile (this module's tests and tools); owletly-brain asks only for its own profile and reports
    no review without one (``/v1/info`` → ``deployment.model_review``). Reviews of Owletly's own model are not the base
    model's: :func:`owletly_brain.ownmodel.adapter_gate` reads those."""
    candidates = _review_candidates(root, profile)
    if not candidates:
        return None
    for c, _ in candidates:
        if c["status"] == "accepted" and c["valid"]:
            return c
    return candidates[0][0]


def current_path(root: Path = ROOT, profile: str | None = None) -> str | None:
    """``<run>/<scorecard>`` of the review :func:`latest_review` reports when it is accepted and valid: the base model
    that answers shoppers on ``profile`` once ``llm_enabled`` is on, and what Owletly's own model must beat (D-1693).
    None: no base model is reviewed there, so the current path is the rules floor."""
    for c, name in _review_candidates(root, profile):
        if c["status"] == "accepted" and c["valid"]:
            return f"{c['run']}/{name}"
    return None


def _md(value: Any) -> str:
    return " ".join(str(value or "").split()).replace("|", "\\|")


def new_review(card_path: Path, template: Path | None = None) -> str:
    """REVIEW.md for ``card_path`` (Status pending): the template's run block filled from the card's meta, then one
    row per answer the guardrail accepted."""
    card = json.loads(card_path.read_text(encoding="utf-8"))
    if not _has_records(card):
        raise SystemExit(f"{card_path} has no recorded answers: run the scorecard with --keep-text")
    tpl = template or (card_path.parent.parent / TEMPLATE)
    if not tpl.is_file():
        tpl = ROOT / TEMPLATE
    text = tpl.read_text(encoding="utf-8")
    meta = card.get("meta") or {}
    values = {
        "status": "pending",
        "scorecard": card_path.name,
        "model file": meta.get("model_file", ""),
        "model sha-256": meta.get("model_sha256", ""),
        "profile": meta.get("profile", ""),
        "server": meta.get("host_cpu", ""),
        "llama.cpp": meta.get("llama_cpp", ""),
    }

    def fill(m: re.Match[str]) -> str:
        key = m.group(1).strip().lower()
        return f"- {m.group(1)}: {values[key]}" if key in values else m.group(0)

    head, sep, _ = text.partition("\n## Replies")
    head = re.sub(r"^- ([A-Za-z][A-Za-z0-9 .-]*):[ \t]*(.*)$", fill, head, flags=re.M)
    head = head.replace("<label>", _md(card.get("label")))
    if reasons := unacceptable(card):
        title, nl, rest = head.partition("\n")
        head = (
            f"{title}{nl}\n> **Not for review:** {_md('; '.join(reasons))}. No review of this run can be accepted, so "
            "the model stays off; nobody needs to rate it (kb/runbooks/ai-models.md §4.6 step 3).\n" + rest
        )
    rows = [
        "| record | language | reply | verdict | note |",
        "|---|---|---|---|---|",
        *(
            f"| {ref} | {_md(rec.get('language'))} | {_md(rec.get('text'))} | ? | |"
            for ref, rec in model_records(card).items()
        ),
    ]
    return head + (sep or "\n## Replies") + "\n\n" + "\n".join(rows) + "\n"


def own_model_gate(
    root: Path = ROOT, profile: str | None = None, served_sha256: str | None = None
) -> dict[str, Any]:
    """The adapter gate for ``profile`` as ``GET /v1/info`` reports it (:func:`owletly_brain.ownmodel.adapter_gate`)."""
    return adapter_gate(root, profile, served_sha256).as_dict()


def main(argv: list[str] | None = None) -> int:
    p = argparse.ArgumentParser(description="the committed scorecards and their reviews (ai-models.md §4.6)")
    sub = p.add_subparsers(dest="cmd", required=True)
    c = sub.add_parser(
        "check", help="CI: validate every run folder and replay its answers through today's guardrail"
    )
    c.add_argument("--root", default=str(ROOT))
    c.add_argument("--data-dir", default=str(DATA_DIR))
    n = sub.add_parser("new-review", help="write REVIEW.md next to a --keep-text scorecard")
    n.add_argument("card")
    n.add_argument("--out", default=None, help="default: REVIEW.md in the card's folder")
    args = p.parse_args(argv)
    if args.cmd == "check":
        return check(Path(args.root), Path(args.data_dir))
    out = Path(args.out) if args.out else Path(args.card).parent / REVIEW
    if out.exists():
        sys.stderr.write(f"{out} exists: a review is never overwritten\n")
        return 1
    out.write_text(new_review(Path(args.card)), encoding="utf-8")
    reasons = unacceptable(json.loads(Path(args.card).read_text(encoding="utf-8")))
    if reasons:
        # the folder stays valid (Status pending) but this run never turns the model on: no reviewer time needed
        sys.stdout.write(f"{out}: not for review ({'; '.join(reasons)}); the model stays off\n")
        return 0
    sys.stdout.write(f"{out}: {len(parse_review(out.read_text(encoding='utf-8')).rows)} replies to rate\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
