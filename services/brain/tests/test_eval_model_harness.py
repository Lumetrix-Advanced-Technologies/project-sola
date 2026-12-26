"""deploy/ai/eval-model.sh end to end against a stub llama.cpp endpoint (beta D3: the server run, rehearsed here).

The real run downloads nothing either, but needs a fetched model and docker on the 24 GB server
(kb/runbooks/ai-models.md §4.6). Here a fake ``docker`` on PATH plays the compose project: ``up -d llm`` starts
owletly-brain's fake OpenAI-compatible server (``owletly_brain.fakellm``: ``/health``, ``/props``,
``/v1/chat/completions`` like llama.cpp's server) on the eval port, ``inspect`` reports its real PID and the profile's
limits, ``down`` stops it. Everything after that is the script itself: the health wait, the build stamp, the
scorecard through the ``selfhosted`` backend, the memory stamp, and with ``OWLETLY_EVAL_SCORECARDS`` the dated run
folder with ``--keep-text`` and a REVIEW.md for the Bangla reviewer.
"""

from __future__ import annotations

import io
import json
import os
import shutil
import socket
import subprocess
import sys
from datetime import date
from pathlib import Path

import pytest

from owletly_brain.scorecards import REVIEW, ROOT, TEMPLATE, check, parse_review

REPO = Path(__file__).resolve().parents[3]
SCRIPT = REPO / "deploy" / "ai" / "eval-model.sh"
MODEL = "gemma-4-E2B-it-Q4_0.gguf"
LABEL = "gemma-4-e2b@vps-16gb"

FAKE_DOCKER = r"""#!/usr/bin/env bash
set -u
echo "$*" >>"$FAKE_STATE/calls"
case "$1" in
  network) exit 0 ;;
  compose)
    case " $* " in
      *" up -d llm "*)
        env | grep -E '^OWLETLY_(LLM_MODEL_FILE|MODELS_DIR|NETWORK)=' | sort >"$FAKE_STATE/env"
        [ -n "${FAKE_DIE:-}" ] && exit 0 # the server exits at once (e.g. "failed to load model")
        "$FAKE_PY" -m owletly_brain.fakellm --port "$OWLETLY_EVAL_PORT" >"$FAKE_STATE/llm.log" 2>&1 &
        echo $! >"$FAKE_STATE/pid" ;;
      *" ps -q llm "*) echo fakecid ;;
      *" down "*)
        [ -f "$FAKE_STATE/pid" ] && kill "$(cat "$FAKE_STATE/pid")" 2>/dev/null
        echo down >>"$FAKE_STATE/downs" ;;
    esac ;;
  inspect)
    case "$3" in
      '{{.State.Running}}')
        if [ -f "$FAKE_STATE/pid" ] && kill -0 "$(cat "$FAKE_STATE/pid")" 2>/dev/null; then echo true; else echo false; fi ;;
      '{{.State.Pid}}') cat "$FAKE_STATE/pid" ;;
      '{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}') echo "5000000000 4831838208" ;;
      '{{.Id}}') echo fakecid ;;
    esac ;;
  logs) echo "llama_model_load: error loading model: failed to load model" ;;
esac
exit 0
"""


def _free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


@pytest.fixture
def harness(tmp_path: Path) -> dict[str, Path]:
    if not shutil.which("curl") or not shutil.which("sha256sum"):
        pytest.skip("eval-model.sh needs curl and sha256sum")
    bin_dir, state, models, cards = (tmp_path / n for n in ("bin", "state", "models", "scorecards"))
    for d in (bin_dir, state, models, cards):
        d.mkdir()
    (bin_dir / "docker").write_text(FAKE_DOCKER, encoding="utf-8")
    (bin_dir / "docker").chmod(0o755)
    (models / MODEL).write_bytes(b"GGUF not a model")
    shutil.copy(ROOT / TEMPLATE, cards / TEMPLATE)
    return {"bin": bin_dir, "state": state, "models": models, "cards": cards, "out": tmp_path / "out"}


def _run(
    h: dict[str, Path], *extra: str, limit: str | None = "3", **env: str
) -> subprocess.CompletedProcess[str]:
    keep = {k: v for k, v in os.environ.items() if k in ("HOME", "LANG", "TMPDIR")}
    full = {
        **keep,
        "PATH": f"{h['bin']}{os.pathsep}{os.environ['PATH']}",
        "FAKE_STATE": str(h["state"]),
        "FAKE_PY": sys.executable,
        "BRAIN_PY": sys.executable,
        "OWLETLY_MODELS_DIR": str(h["models"]),
        "OWLETLY_EVAL_PORT": str(_free_port()),
        "OWLETLY_EVAL_OUT": str(h["out"]),
        **env,
    }
    quick = ["--limit", limit] if limit else []
    args = [str(SCRIPT), "vps-16gb", MODEL, LABEL, "--", *quick, "--warmup", "0", *extra]
    return subprocess.run(args, env=full, capture_output=True, text=True, timeout=180, check=False)


def test_eval_model_scores_a_stub_llama_cpp_server_and_records_the_run_for_review(
    harness: dict[str, Path],
) -> None:
    res = _run(
        harness,
        "--sections",
        "reply,redteam,guardrail",
        limit=None,  # a full run: only one can be reviewed (a quick one is marked not for review)
        OWLETLY_EVAL_SCORECARDS=str(harness["cards"]),
    )
    assert res.returncode == 0, res.stdout + res.stderr
    run = harness["cards"] / f"{date.today().isoformat()}-{LABEL}"
    card = json.loads((run / f"{LABEL}.json").read_text(encoding="utf-8"))
    # the scorecard went through the selfhosted backend to the stub, stamped like a server run
    assert card["backend"] == "selfhosted" and card["label"] == LABEL
    meta = card["meta"]
    assert (
        meta["profile"] == "vps-16gb" and meta["model_file"] == MODEL and meta["llama_cpp"] == "owletly-fake"
    )
    assert len(meta["model_sha256"]) == 64
    assert meta["server_peak_rss_mb"] and meta["server_peak_rss_mb"] > 0  # the stub's real VmHWM
    assert meta["container_cpus"] == 5.0 and meta["container_memory_mb"] == 4608
    # --keep-text was added for the reviewer, and the review sheet lists the accepted answers, pending
    assert card["sections"]["reply"]["records"][0]["raw"]
    review = parse_review((run / REVIEW).read_text(encoding="utf-8"))
    assert review.status == "pending" and review.fields["scorecard"] == f"{LABEL}.json"
    assert review.fields["profile"] == "vps-16gb" and review.fields["model sha-256"] == meta["model_sha256"]
    assert review.rows and all(r["verdict"] == "?" for r in review.rows)
    assert "next: the Bangla review" in res.stdout and "stop:" not in res.stderr
    assert "Not for review" not in (run / REVIEW).read_text(encoding="utf-8")
    out = io.StringIO()
    assert check(harness["cards"], out=out) == 0, out.getvalue()
    # the compose project got the model file and the private eval network, and was taken down
    env = (harness["state"] / "env").read_text(encoding="utf-8")
    assert f"OWLETLY_LLM_MODEL_FILE={MODEL}" in env and "OWLETLY_NETWORK=owletly-ai-eval" in env
    assert (harness["state"] / "downs").read_text(encoding="utf-8").count("down") == 1
    # a reviewed run folder is never overwritten by a second run the same day
    again = _run(harness, OWLETLY_EVAL_SCORECARDS=str(harness["cards"]))
    assert again.returncode == 2 and "never overwritten" in again.stderr


def test_a_run_that_can_never_be_accepted_is_marked_not_for_review(harness: dict[str, Path]) -> None:
    """ai-models.md §4.6 step 3: a quick run (or one failing the reply gates) still gets its pending REVIEW.md, so the
    folder stays valid, but the sheet and the script say that nobody needs to rate it: the model stays off."""
    res = _run(
        harness, "--sections", "reply,redteam,guardrail", OWLETLY_EVAL_SCORECARDS=str(harness["cards"])
    )
    assert res.returncode == 0, res.stdout + res.stderr
    run = harness["cards"] / f"{date.today().isoformat()}-{LABEL}"
    text = (run / REVIEW).read_text(encoding="utf-8")
    assert "> **Not for review:** the scorecard is a quick run (--limit 3)" in text
    assert parse_review(text).status == "pending"
    assert (
        "stop: this run can never be accepted" in res.stderr and "next: the Bangla review" not in res.stdout
    )
    out = io.StringIO()
    assert check(harness["cards"], out=out) == 0, out.getvalue()


def test_eval_model_without_the_scorecards_folder_writes_to_out(harness: dict[str, Path]) -> None:
    res = _run(harness, "--sections", "guardrail")
    assert res.returncode == 0, res.stdout + res.stderr
    card = json.loads((harness["out"] / f"{LABEL}.json").read_text(encoding="utf-8"))
    assert "records" not in card["sections"].get("reply", {})  # no --keep-text unless asked
    assert not list(harness["cards"].glob("20*"))


def test_eval_model_stops_and_cleans_up_when_the_server_dies(harness: dict[str, Path]) -> None:
    res = _run(harness, FAKE_DIE="1", OWLETLY_EVAL_SCORECARDS=str(harness["cards"]))
    assert res.returncode == 1
    assert "the model server stopped" in res.stderr and "failed to load model" in res.stderr
    assert (harness["state"] / "downs").read_text(encoding="utf-8").count("down") == 1
    assert not list(harness["cards"].glob("20*"))  # no half-made run folder for CI to trip over


def test_eval_model_refuses_a_missing_model_or_profile(harness: dict[str, Path]) -> None:
    (harness["models"] / MODEL).unlink()
    res = _run(harness)
    assert res.returncode == 2 and "fetch-model.sh" in res.stderr
    assert not (harness["state"] / "calls").exists()  # nothing was started


def test_eval_model_scores_an_own_model_release_for_the_adapter_gate(harness: dict[str, Path]) -> None:
    """Beta D5 (D-1693): a release of Owletly's own model runs on the same server, through the brain's selfhosted_own
    backend, stamped as the own model and the current path it is compared with (ownmodel.adapter_gate)."""
    res = _run(harness, "--sections", "reply", OWLETLY_EVAL_VARIANT="own")
    assert res.returncode == 2 and "OWLETLY_EVAL_COMPARE_TO" in res.stderr
    assert not (harness["state"] / "calls").exists()  # refused before anything started
    ref = f"2027-02-09-{LABEL}/{LABEL}.json"
    res = _run(harness, "--sections", "reply", OWLETLY_EVAL_VARIANT="own", OWLETLY_EVAL_COMPARE_TO=ref)
    assert res.returncode == 0, res.stdout + res.stderr
    card = json.loads((harness["out"] / f"{LABEL}.json").read_text(encoding="utf-8"))
    assert card["backend"] == "selfhosted_own"
    assert card["meta"]["variant"] == "own" and card["meta"]["compare_to"] == ref
    assert card["sections"]["reply"]["acceptance"] == 1.0, "the stub answered the own backend"
    res = _run(harness, OWLETLY_EVAL_VARIANT="adapter")
    assert res.returncode == 2 and "base or own" in res.stderr
