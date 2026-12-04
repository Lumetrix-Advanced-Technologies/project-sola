"""Labelled evaluation of the deterministic NLU (intent accuracy + key entities)."""

from __future__ import annotations

from collections import Counter

import pytest

from owletly_brain.evaluation import evaluate, load_rows
from owletly_brain.intents import INTENTS

from .conftest import DATA, EVAL_SUMMARIES

MIN_ACCURACY = 0.85


def test_eval_set_shape() -> None:
    rows = load_rows(DATA / "eval_utterances.jsonl")
    assert len(rows) >= 90
    buckets = Counter("banglish+mixed" if r["lang"] in ("banglish", "mixed") else r["lang"] for r in rows)
    for lang in ("bn", "en", "banglish+mixed"):
        assert buckets[lang] >= 28, buckets
    assert {r["intent"] for r in rows} == set(INTENTS), "every intent must be covered"
    assert len({r["id"] for r in rows}) == len(rows), "duplicate ids"
    assert sum(1 for r in rows if r.get("entities")) >= 30, "key entities must be labelled"


def test_eval_intent_accuracy() -> None:
    report = evaluate(load_rows(DATA / "eval_utterances.jsonl"))
    EVAL_SUMMARIES["eval_utterances.jsonl"] = report.summary()
    print(report.summary())
    assert report.accuracy >= MIN_ACCURACY, report.summary()
    for lang, acc in report.lang_accuracy().items():
        assert acc >= 0.8, f"{lang} accuracy {acc:.3f}\n{report.summary()}"
    assert report.entity_accuracy >= 0.9, report.summary()


# fresh_*: written in session 3 and measured before any tuning (45/45 untuned).
# hard_*: typos / slang ("pp", "kto tk") / indirect phrasing — 14/25 = 0.56 untuned; the lexicon gaps it
# exposed were then fixed, so it is now a regression set (24/25), not a blind measurement.
@pytest.mark.parametrize(
    "name",
    [
        "holdout_utterances.jsonl",
        "challenge_utterances.jsonl",
        "blind_utterances.jsonl",
        "fresh_utterances.jsonl",
        "hard_utterances.jsonl",
    ],
)
def test_extra_sets(name: str) -> None:
    report = evaluate(load_rows(DATA / name))
    EVAL_SUMMARIES[name] = report.summary()
    assert report.accuracy >= MIN_ACCURACY, report.summary()


def test_confidence_is_informative() -> None:
    """Correct predictions should be more confident than wrong ones, and ECE should be moderate."""
    rows = []
    for name in (
        "eval_utterances.jsonl",
        "holdout_utterances.jsonl",
        "challenge_utterances.jsonl",
        "blind_utterances.jsonl",
    ):
        rows.extend(load_rows(DATA / name))
    report = evaluate(rows)
    assert report.expected_calibration_error() < 0.2
    ok = [c for c, k in report.confidences if k]
    assert sum(ok) / len(ok) > 0.7


def test_pipeline_latency() -> None:
    report = evaluate(load_rows(DATA / "eval_utterances.jsonl"))
    assert report.p50_latency_ms() < 10.0
