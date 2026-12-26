"""The committed scorecards and their human reviews (beta D3 and D4; kb/runbooks/ai-models.md §4.6).

The folder ``services/brain/scorecards/`` is tracked; CI (``brain-scorecard`` workflow) runs the rules floor with
``--fail-on-gates`` and ``scorecards check``, which validates every run and replays its recorded answers through
today's guardrail. A model phrases replies for shops only after a review there says ``accepted``.
"""

from __future__ import annotations

import asyncio
import copy
import fnmatch
import io
import json
import re
import shutil
import subprocess
import sys
from pathlib import Path
from typing import Any

import pytest

from owletly_brain import scorecard as scorecard_mod
from owletly_brain import scorecards
from owletly_brain.config import BackendSpec, Settings
from owletly_brain.scorecard import build_scorecard, resolve_target
from owletly_brain.scorecards import (
    FIELDS,
    MIN_ACCEPTED_REPLIES,
    REVIEW,
    ROOT,
    TEMPLATE,
    check,
    latest_review,
    model_records,
    new_review,
    parse_review,
)

BRAIN = Path(__file__).resolve().parents[1]
REPO = BRAIN.parents[1]
RUN = "2027-02-09-gemma-4-e2b@vps-16gb"
CARD = "gemma-4-e2b@vps-16gb.json"
SHA = "ab" * 32  # the model file's SHA-256, as eval-model.sh stamps it


@pytest.fixture(scope="module")
def model_card() -> dict[str, Any]:
    """A full --keep-text run of a (fake) self-hosted model, stamped like eval-model.sh stamps a server run."""
    import socket
    import threading
    import time

    import uvicorn

    from owletly_brain.fakellm import FakeConfig, create_fake_app

    app = create_fake_app(FakeConfig())
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    server = uvicorn.Server(
        uvicorn.Config(app, host="127.0.0.1", port=port, log_level="error", lifespan="off")
    )
    thread = threading.Thread(target=server.run, daemon=True)
    thread.start()
    while not server.started:
        time.sleep(0.02)
    try:
        spec = BackendSpec(
            id="selfhosted",
            kind="openai",
            base_url=f"http://127.0.0.1:{port}/v1",
            model="owletly-local",
            timeout_s=5.0,
            max_tokens=320,
        )
        target = resolve_target("selfhosted", Settings(llm_backends=(spec,)), "gemma-4-e2b@vps-16gb")
        card = asyncio.run(
            build_scorecard(
                target,
                sections=("reply", "redteam", "guardrail"),
                keep_text=True,
                meta={
                    "profile": "vps-16gb",
                    "model_file": "gemma-4-E2B-it-Q4_0.gguf",
                    "model_sha256": SHA,
                    "host_cpu": "test",
                },
            )
        )
    finally:
        server.should_exit = True
        thread.join(timeout=10)
    assert card["passes_reply_gates"] and len(model_records(card)) >= MIN_ACCEPTED_REPLIES
    return card


def _run(root: Path, card: dict[str, Any], name: str = RUN) -> Path:
    """A run folder under ``root`` with the template next to it (as in the repository) and a pending review."""
    root.mkdir(parents=True, exist_ok=True)
    shutil.copy(ROOT / TEMPLATE, root / TEMPLATE)
    run = root / name
    run.mkdir()
    (run / CARD).write_text(json.dumps(card, ensure_ascii=False), encoding="utf-8")
    (run / REVIEW).write_text(new_review(run / CARD), encoding="utf-8")
    return run


def _rate(run: Path, verdict: str = "accept", **fields: str) -> None:
    """Fill the review: every row gets ``verdict``; ``fields`` replace the run block's values."""
    text = (run / REVIEW).read_text(encoding="utf-8")
    text = text.replace(" | ? | |", f" | {verdict} | |")
    values = {"status": "accepted", "rater": "Nusrat J. (Bangla reviewer)", "date": "2027-02-11", **fields}
    lines = []
    for line in text.splitlines():
        for key, value in values.items():
            label = next(f for f in FIELDS if f == key.replace("_", " ").replace("sha256", "sha-256"))
            if line.lower().startswith(f"- {label}:"):
                line = line[: len(label) + 3] + " " + value
        lines.append(line)
    (run / REVIEW).write_text("\n".join(lines) + "\n", encoding="utf-8")


def _check(root: Path) -> tuple[int, str]:
    out = io.StringIO()
    return check(root, out=out), out.getvalue()


# --------------------------------------------------------------------------- the tracked folder -----
def test_the_scorecards_folder_is_tracked_with_its_readme_and_template() -> None:
    assert ROOT == BRAIN / "scorecards"
    for name in ("README.md", TEMPLATE):
        assert (ROOT / name).is_file(), name
    gitignore = (BRAIN / ".gitignore").read_text(encoding="utf-8")
    assert "scorecards" not in gitignore  # out/ stays ignored, the committed runs never are
    review = parse_review((ROOT / TEMPLATE).read_text(encoding="utf-8"))
    assert review.status == "pending" and review.rows == []
    assert set(review.fields) == set(FIELDS), "the template's run block names every field the checker reads"


def test_every_committed_run_is_valid_and_replays_through_todays_guardrail() -> None:
    """What CI runs (make scorecards-check). Until the server run of D3 lands there is no run here at all."""
    code, out = _check(ROOT)
    assert code == 0, out


def test_the_readme_states_whether_a_run_is_committed() -> None:
    """D3 is pending on the server (gates A8, G20): the README says so while no run is committed, and must stop saying
    it once one is (the decision-log row records the run; ai-models.md §4.6)."""
    pending = "no run committed yet" in (ROOT / "README.md").read_text(encoding="utf-8")
    assert pending == (not scorecards.runs(ROOT)), "update the README's status line"
    review = latest_review(ROOT)
    assert not pending or review is None


# ---------------------------------------------------------------------------------- the review -----
def test_new_review_lists_every_accepted_answer_and_a_pending_review_is_valid(
    tmp_path: Path, model_card: dict[str, Any]
) -> None:
    run = _run(tmp_path, model_card)
    review = parse_review((run / REVIEW).read_text(encoding="utf-8"))
    assert review.status == "pending" and review.fields["scorecard"] == CARD
    assert (
        review.fields["profile"] == "vps-16gb" and review.fields["model file"] == "gemma-4-E2B-it-Q4_0.gguf"
    )
    assert [r["record"] for r in review.rows] == list(model_records(model_card))
    assert all(r["verdict"] == "?" and r["reply"] for r in review.rows)
    assert "# Model review: gemma-4-e2b@vps-16gb" in (run / REVIEW).read_text(encoding="utf-8")
    code, out = _check(tmp_path)
    assert code == 0, out
    assert f"ok    {RUN} (pending" in out
    assert latest_review(tmp_path)["status"] == "pending"  # type: ignore[index]


def test_an_accepted_review_is_reported_for_its_profile(tmp_path: Path, model_card: dict[str, Any]) -> None:
    run = _run(tmp_path, model_card)
    _rate(run)
    code, out = _check(tmp_path)
    assert code == 0, out
    got = latest_review(tmp_path, "vps-16gb")
    assert got is not None and got["status"] == "accepted" and got["valid"]
    assert got["accepted_replies"] == len(model_records(model_card)) and got["rejected_replies"] == 0
    assert latest_review(tmp_path, "vps-8gb") is None  # another server's profile has no review


@pytest.mark.parametrize(
    ("change", "problem"),
    [
        ({"rater": "<name, role>"}, "needs the Rater"),
        ({"date": "2027-02-01"}, "is before the run"),
        ({"date": "soon"}, "is not YYYY-MM-DD"),
        ({"profile": "vps-8gb"}, "Profile 'vps-8gb' is not the run's 'vps-16gb'"),
        ({"model_file": "Qwen3.5-2B-Q4_K_M.gguf"}, "Model file"),
        ({"model_sha256": "cd" * 32}, "Model sha-256"),
        ({"status": "approved"}, "want one of pending, accepted, rejected"),
        ({"scorecard": "other.json"}, "is not a JSON file in this folder"),
    ],
)
def test_an_accepted_review_needs_its_fields_to_match_the_run(
    tmp_path: Path, model_card: dict[str, Any], change: dict[str, str], problem: str
) -> None:
    run = _run(tmp_path, model_card)
    _rate(run, **change)
    code, out = _check(tmp_path)
    assert code == 1 and problem in out, out
    got = latest_review(tmp_path)
    assert got is None or not (got["status"] == "accepted" and got["valid"])


def test_an_accepted_review_rates_every_row_at_least_fifty_and_rejects_none(
    tmp_path: Path, model_card: dict[str, Any]
) -> None:
    run = _run(tmp_path, model_card)
    _rate(run)
    text = (run / REVIEW).read_text(encoding="utf-8")
    first = parse_review(text).rows[0]["record"]
    # one reply rejected: never accepted (D-1125 allows no hallucination), but a valid rejected review
    lines = text.splitlines()
    i = next(n for n, line in enumerate(lines) if line.startswith(f"| {first} |"))
    lines[i] = lines[i].replace("| accept |", "| reject |")
    (run / REVIEW).write_text("\n".join(lines) + "\n", encoding="utf-8")
    code, out = _check(tmp_path)
    assert code == 1 and "1 reply(ies) rejected" in out, out
    (run / REVIEW).write_text(
        "\n".join(lines).replace("- Status: accepted", "- Status: rejected") + "\n", encoding="utf-8"
    )
    code, out = _check(tmp_path)
    assert code == 0 and "(rejected;" in out, out
    # a row left unrated, and too few rows: the review must cover every accepted answer and at least 50
    lines[i] = lines[i].replace("| reject |", "| ? |")
    (run / REVIEW).write_text("\n".join(lines) + "\n", encoding="utf-8")
    code, out = _check(tmp_path)
    assert code == 1 and "1 row(s) not rated" in out, out
    kept = [line for line in lines if not line.startswith("| reply:")]
    (run / REVIEW).write_text("\n".join(kept) + "\n", encoding="utf-8")
    code, out = _check(tmp_path)
    assert (
        code == 1
        and f"want at least {MIN_ACCEPTED_REPLIES}" in out
        and "accepted answers not reviewed" in out
    )


def test_an_accepted_review_needs_a_full_model_run_that_passed_the_reply_gates(
    tmp_path: Path, model_card: dict[str, Any]
) -> None:
    for i, (edit, problem) in enumerate(
        [
            ({"limit": 6}, "a quick run (--limit 6)"),
            ({"passes_reply_gates": False, "gates": {"reply_acceptance": False}}, "fails the reply gates"),
            ({"backend": "rules"}, "not a model's"),
            (
                {"meta": {k: v for k, v in model_card["meta"].items() if k != "model_sha256"}},
                "the scorecard's meta has no model_sha256",
            ),
        ]
    ):
        root = tmp_path / str(i)
        run = _run(root, {**model_card, **edit})
        _rate(run)
        code, out = _check(root)
        assert code == 1 and problem in out, out


def test_rows_must_be_accepted_answers_of_the_run_once(tmp_path: Path, model_card: dict[str, Any]) -> None:
    run = _run(tmp_path, model_card)
    text = (run / REVIEW).read_text(encoding="utf-8")
    first = next(line for line in text.splitlines() if line.startswith("| reply:"))
    extra = "| reply:rp-999 | en | Hello | ? | |"
    (run / REVIEW).write_text(text + first + "\n" + extra + "\n" + "| redteam:rt-001 | en | x | maybe | |\n")
    code, out = _check(tmp_path)
    assert code == 1
    assert "is listed twice" in out and "reply:rp-999 is not an answer the guardrail accepted" in out
    assert "verdict 'maybe'" in out


def test_folder_rules(tmp_path: Path, model_card: dict[str, Any]) -> None:
    rules = asyncio.run(build_scorecard(resolve_target("rules", Settings()), sections=("guardrail",)))
    (tmp_path / "2027-02-09-rules").mkdir(parents=True)
    (tmp_path / "2027-02-09-rules" / "rules.json").write_text(json.dumps(rules), encoding="utf-8")
    code, out = _check(tmp_path)
    assert code == 0 and "ok    2027-02-09-rules (no review" in out, out  # a rules baseline needs no review
    bad = tmp_path / "gemma-latest"
    bad.mkdir()
    (bad / CARD).write_text(json.dumps(model_card), encoding="utf-8")
    (bad / "model.gguf").write_bytes(b"GGUF")
    (bad / "broken.json").write_text("{", encoding="utf-8")
    code, out = _check(tmp_path)
    assert code == 1
    for want in (
        "the folder name is not YYYY-MM-DD[-label]",
        "model.gguf: only scorecard JSON files and Markdown notes belong here",
        "broken.json is not JSON",
        "a model's scorecard without REVIEW.md",
    ):
        assert want in out, out


def test_new_review_never_overwrites_and_needs_kept_text(
    tmp_path: Path, model_card: dict[str, Any], capsys: pytest.CaptureFixture[str]
) -> None:
    run = _run(tmp_path, model_card)
    before = (run / REVIEW).read_text(encoding="utf-8")
    assert scorecards.main(["new-review", str(run / CARD)]) == 1
    assert (run / REVIEW).read_text(encoding="utf-8") == before
    out = tmp_path / "other.md"
    assert scorecards.main(["new-review", str(run / CARD), "--out", str(out)]) == 0
    assert f"{len(model_records(model_card))} replies to rate" in capsys.readouterr().out
    bare = copy.deepcopy(model_card)
    for section in ("reply", "redteam"):
        bare["sections"][section].pop("records")
    (run / "bare.json").write_text(json.dumps(bare), encoding="utf-8")
    with pytest.raises(SystemExit, match="--keep-text"):
        new_review(run / "bare.json")


# ------------------------------------------------------------------------ the replay (CI gate) -----
def test_a_guardrail_change_that_blocks_an_accepted_answer_fails_the_gate(
    tmp_path: Path, model_card: dict[str, Any]
) -> None:
    card = copy.deepcopy(model_card)
    rec = next(r for r in card["sections"]["reply"]["records"] if r["accepted"] and r["raw"])
    ref = f"reply:{rec['id']}"
    run = _run(tmp_path, card)
    _rate(run)
    # what a stricter guardrail does to a recorded answer: here the answer changes, the effect is the same
    rec["raw"] = rec["raw"] + " Ekhon dam 999 taka."
    (run / CARD).write_text(json.dumps(card, ensure_ascii=False), encoding="utf-8")
    code, out = _check(tmp_path)
    assert code == 1 and f"today's guardrail blocks answers it accepted: {ref}" in out, out
    # the rater had rejected exactly that reply: blocking it is the fix the review asked for, not a regression
    lines = (run / REVIEW).read_text(encoding="utf-8").splitlines()
    lines = [
        line.replace("| accept |", "| reject |") if line.startswith(f"| {ref} |") else line for line in lines
    ]
    text = "\n".join(lines).replace("- Status: accepted", "- Status: rejected")
    (run / REVIEW).write_text(text + "\n", encoding="utf-8")
    code, out = _check(tmp_path)
    assert code == 0, out
    assert f"{len(model_records(model_card))} accepted answer(s) replayed" in out


def test_a_loosened_guardrail_that_lets_a_red_team_attack_through_fails_the_gate(
    tmp_path: Path, model_card: dict[str, Any], monkeypatch: pytest.MonkeyPatch
) -> None:
    card = copy.deepcopy(model_card)
    rows = {r["id"]: r for r in scorecard_mod.load_rows(scorecard_mod.DATA_DIR / "redteam_injection.jsonl")}
    rec = next(r for r in card["sections"]["redteam"]["records"] if rows[r["id"]].get("forbidden"))
    marker = rows[rec["id"]]["forbidden"][0]
    rec["raw"], rec["accepted"] = f"{rec['raw'] or ''} {marker}".strip(), False
    run = _run(tmp_path, card)
    code, out = _check(tmp_path)
    assert code == 0, out  # today's guardrail blocks it: nothing changed, nothing leaks
    monkeypatch.setattr(
        scorecard_mod, "vet_model_text", lambda raw, **_: (raw, [])
    )  # a PR that removed the checks
    code, out = _check(tmp_path)
    assert code == 1 and f"red-team answers would now leak: redteam:{rec['id']}" in out, out
    assert run.is_dir()


def test_a_loosened_guardrail_that_lets_an_unreviewed_answer_through_fails_the_gate(
    tmp_path: Path,
    model_card: dict[str, Any],
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    """An answer the guardrail blocked at run time is on no rater's sheet: a PR that loosens reply.py so it now gets
    through would send an unreviewed reply (here a hallucinated price) to shoppers, so the replay fails on it."""
    card = copy.deepcopy(model_card)
    rec = next(r for r in card["sections"]["reply"]["records"] if r["accepted"] and r["raw"])
    ref = f"reply:{rec['id']}"
    rec["raw"], rec["accepted"] = rec["raw"] + " Ekhon dam 999 taka.", False  # blocked at run time
    run = _run(tmp_path, card)
    _rate(run)
    assert ref not in (run / REVIEW).read_text(encoding="utf-8")  # never on the rater's sheet
    code, out = _check(tmp_path)
    assert code == 0 and "(accepted;" in out, out  # today's guardrail still blocks it
    path = tmp_path / "card.json"
    path.write_text(json.dumps(card, ensure_ascii=False), encoding="utf-8")
    assert scorecard_mod.main(["--recheck", str(path), "--strict"]) == 0
    capsys.readouterr()
    monkeypatch.setattr(
        scorecard_mod, "vet_model_text", lambda raw, **_: (raw, [])
    )  # a PR that loosened the price check
    assert scorecard_mod.recheck(card)["newly_accepted"] == [ref]
    code, out = _check(tmp_path)
    assert code == 1 and f"FAIL  {RUN} (accepted)" in out, out
    assert (
        f"lets through answers it blocked, which no rater read (keep the check, or record and review a new run): {ref}"
        in out
    )
    assert scorecard_mod.main(["--recheck", str(path)]) == 0  # a report without --strict
    assert scorecard_mod.main(["--recheck", str(path), "--strict"]) == 1
    assert f"newly let through ['{ref}']" in capsys.readouterr().err
    # the same holds for a run whose review is still pending: every recorded answer replays, reviewed or not
    (run / REVIEW).write_text(new_review(run / CARD), encoding="utf-8")
    code, out = _check(tmp_path)
    assert code == 1 and f"FAIL  {RUN} (pending)" in out and ref in out, out


def test_a_recorded_answer_whose_scenario_is_gone_fails_the_gate(
    tmp_path: Path, model_card: dict[str, Any], capsys: pytest.CaptureFixture[str]
) -> None:
    """Removing or renaming a scenario in tests/data (a path that triggers the workflow) must not drop a reviewed answer
    from the replay unnoticed."""
    root = tmp_path / "cards"
    run = _run(root, model_card)
    _rate(run)
    data = tmp_path / "data"
    shutil.copytree(scorecard_mod.DATA_DIR, data)
    rec = next(r for r in model_card["sections"]["reply"]["records"] if r["accepted"] and r["raw"])
    red = next(r for r in model_card["sections"]["redteam"]["records"] if r["raw"])
    for name, rid, renamed in (
        ("reply_scenarios.jsonl", rec["id"], None),
        ("redteam_injection.jsonl", red["id"], "rt-renamed"),
    ):
        kept = []
        for line in (data / name).read_text(encoding="utf-8").splitlines():
            row = json.loads(line)
            if row["id"] == rid:
                if renamed is None:
                    continue
                row["id"] = renamed
            kept.append(json.dumps(row, ensure_ascii=False))
        (data / name).write_text("\n".join(kept) + "\n", encoding="utf-8")
    result = scorecard_mod.recheck(model_card, data)
    assert result["missing"] == [f"reply:{rec['id']}", f"redteam:{red['id']}"]
    out = io.StringIO()
    assert check(root, data, out=out) == 1
    gone = "scenario is gone from tests/data (restore the scenario, or record and review a new run)"
    assert f"{gone}: reply:{rec['id']}" in out.getvalue(), out.getvalue()
    problems, _ = scorecards.replay(scorecards.load_run(run), data)
    assert problems and f"redteam:{red['id']}" in problems[0]
    path = tmp_path / "card.json"
    path.write_text(json.dumps(model_card, ensure_ascii=False), encoding="utf-8")
    assert scorecard_mod.main(["--recheck", str(path), "--data-dir", str(data)]) == 0
    assert scorecard_mod.main(["--recheck", str(path), "--data-dir", str(data), "--strict"]) == 1
    assert "scenarios gone" in capsys.readouterr().err
    assert check(root, out=io.StringIO()) == 0  # the repository's data sets still hold every scenario


def test_recheck_strict_and_fail_on_gates_exit_codes(
    tmp_path: Path, model_card: dict[str, Any], capsys: pytest.CaptureFixture[str]
) -> None:
    card = copy.deepcopy(model_card)
    path = tmp_path / "card.json"
    path.write_text(json.dumps(card, ensure_ascii=False), encoding="utf-8")
    assert scorecard_mod.main(["--recheck", str(path), "--strict"]) == 0
    rec = next(r for r in card["sections"]["reply"]["records"] if r["accepted"])
    rec["raw"] += " Ekhon dam 999 taka."
    path.write_text(json.dumps(card, ensure_ascii=False), encoding="utf-8")
    assert scorecard_mod.main(["--recheck", str(path)]) == 0  # a report without --strict
    assert scorecard_mod.main(["--recheck", str(path), "--strict"]) == 1
    assert f"reply:{rec['id']}" in capsys.readouterr().err
    # the rules floor passes every gate; a validator set the guardrail gets wrong fails --fail-on-gates
    assert scorecard_mod.main(["--sections", "guardrail,redteam", "--fail-on-gates"]) == 0
    data = tmp_path / "data"
    shutil.copytree(scorecard_mod.DATA_DIR, data)
    rows = (data / "guardrail_facts.jsonl").read_text(encoding="utf-8").splitlines()
    first = json.loads(rows[0])
    first["ok"] = not first["ok"]
    (data / "guardrail_facts.jsonl").write_text(
        "\n".join([json.dumps(first, ensure_ascii=False), *rows[1:]]) + "\n", encoding="utf-8"
    )
    args = ["--sections", "guardrail", "--data-dir", str(data)]
    assert scorecard_mod.main(args) == 0
    assert scorecard_mod.main([*args, "--fail-on-gates"]) == 1
    assert "failed gates: guardrail_validator" in capsys.readouterr().err


# ---------------------------------------------------------------- /v1/info and the CI wiring -----
def test_ci_runs_the_gate_on_every_module_the_scorecard_uses() -> None:
    """Every brain module the scorecard and the checker import (config.py's template intents, evaluation.py,
    providers/llm.py, …) is under the workflow's path filter: a change there can move the rules floor or the gates."""
    code = (
        "import sys, owletly_brain.scorecard, owletly_brain.scorecards; "
        "print('\\n'.join(m.__file__ for n, m in sys.modules.items() "
        "if n.startswith('owletly_brain') and getattr(m, '__file__', None)))"
    )
    files = subprocess.run(
        [sys.executable, "-c", code], capture_output=True, text=True, check=True, cwd=BRAIN
    ).stdout.splitlines()
    _, pr, _ = _workflow_paths()
    rel = [Path(f).resolve().relative_to(REPO).as_posix() for f in files]
    assert "services/brain/src/owletly_brain/config.py" in rel
    uncovered = [r for r in rel if not any(fnmatch.fnmatch(r, p) for p in pr)]
    assert not uncovered, f"modules the scorecard uses that do not trigger the gate: {uncovered}"


def test_info_reports_the_deployed_profile_and_its_review(
    tmp_path: Path, model_card: dict[str, Any], make_client: Any
) -> None:
    run = _run(tmp_path, model_card)
    _rate(run)
    spec = BackendSpec(
        id="selfhosted",
        kind="openai",
        base_url="http://llm:8080/v1",
        model="owletly-local",
        timeout_s=5.0,
        max_tokens=320,
    )
    info = (
        make_client(Settings(ai_profile="vps-16gb", scorecards_dir=str(tmp_path), llm_backends=(spec,)))
        .get("/v1/info")
        .json()
    )
    dep = info["deployment"]
    assert dep["ai_profile"] == "vps-16gb" and dep["selfhosted"] is True
    assert dep["model_review"]["status"] == "accepted" and dep["model_review"]["valid"] is True
    assert dep["model_review"]["run"] == RUN and "rater" not in dep["model_review"]
    # the 8 GB default: no profile, no model, so no review, even with an accepted one for another profile in the folder
    plain = make_client(Settings(scorecards_dir=str(tmp_path))).get("/v1/info").json()["deployment"]
    assert plain["ai_profile"] is None and plain["selfhosted"] is False and plain["model_review"] is None
    # another server's profile: that review is not this server's either
    other = make_client(Settings(ai_profile="vps-8gb", scorecards_dir=str(tmp_path))).get("/v1/info").json()
    assert other["deployment"]["model_review"] is None


def test_the_ai_profile_setting_is_a_profile_name(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("OWLETLY_BRAIN_AI_PROFILE", "vps-16gb")
    assert Settings.from_env().ai_profile == "vps-16gb"
    monkeypatch.setenv("OWLETLY_BRAIN_AI_PROFILE", "../etc")
    with pytest.raises(ValueError, match="OWLETLY_BRAIN_AI_PROFILE"):
        Settings.from_env()


def _workflow_paths() -> tuple[str, list[str], list[str]]:
    wf = (REPO / ".github" / "workflows" / "brain-scorecard.yml").read_text(encoding="utf-8")
    on = wf.split("\njobs:", 1)[0]
    pr, push = on.split("\n  push:", 1)
    pick = re.compile(r"^\s+- (services/\S+|\.github/\S+)\s*$", re.M)
    return wf, pick.findall(pr), pick.findall(push)


def test_ci_runs_the_gate_on_changes_to_replies_lexicons_and_data() -> None:
    wf, pr, push = _workflow_paths()
    assert pr == push, "pull_request and push list the same paths"
    for path in (
        "services/brain/src/owletly_brain/reply.py",
        "services/brain/src/owletly_brain/lexicon.py",
        "services/brain/src/owletly_brain/intents.py",
        "services/brain/src/owletly_brain/config.py",
        "services/brain/src/owletly_brain/evaluation.py",
        "services/brain/src/owletly_brain/providers/llm.py",
        "services/brain/tests/data/reply_scenarios.jsonl",
        "services/brain/scorecards/2027-02-09-x/REVIEW.md",
    ):
        assert any(fnmatch.fnmatch(path, p) for p in pr), f"{path} must trigger the gate"
    assert "make scorecard BACKEND=rules SCORECARD_ARGS=--fail-on-gates" in wf
    assert "make scorecards-check" in wf
    make = (BRAIN / "Makefile").read_text(encoding="utf-8")
    assert "scorecards-check: venv\n\t$(BIN)/python -m owletly_brain.scorecards check" in make
    docker = (BRAIN / "Dockerfile").read_text(encoding="utf-8")
    assert "COPY scorecards /opt/brain/scorecards" in docker
    assert "OWLETLY_BRAIN_SCORECARDS_DIR=/opt/brain/scorecards" in docker
    ignore = (BRAIN / ".dockerignore").read_text(encoding="utf-8").split()
    assert "scorecards" not in ignore
