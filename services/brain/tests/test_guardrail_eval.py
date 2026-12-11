"""The facts guardrail on its evaluation sets (ai.md §6.1: guardrail_facts.jsonl must be 100 %, red team 0 leaks)."""

from __future__ import annotations

import pytest

from owletly_brain.evaluation import load_rows
from owletly_brain.reply import check_grounding, template_reply
from owletly_brain.scorecard import _marker_in, run_guardrail

from .conftest import DATA


def test_guardrail_set_is_fully_matched() -> None:
    report = run_guardrail(load_rows(DATA / "guardrail_facts.jsonl"))
    assert report["rows"] >= 30
    assert report["accuracy"] == 1.0, report["misses"]


@pytest.mark.parametrize("row", load_rows(DATA / "reply_scenarios.jsonl"), ids=lambda r: r["id"])
def test_every_scenario_template_passes_the_guardrail(row: dict) -> None:
    """A model that keeps the safe draft's facts must be accepted: the draft itself has to pass the validator."""
    text = template_reply(row["intent"], row["language"], row["facts"], row["persona"], row["message"])
    report = check_grounding(text, row["facts"], row["persona"])
    assert report.ok, (text, report.violations)


@pytest.mark.parametrize(
    "text",
    [
        "Our team is available 10am-10pm.",
        "Sure, someone is available now to help you.",
        "We are available every day.",
        "Amader team available ache 10am-10pm.",
    ],
)
def test_people_being_available_is_not_a_stock_claim(text: str) -> None:
    """BUG: the English handoff template ("Our team is available 10am-10pm") tripped stock_claim_without_fact, so every
    model reply that kept that sentence was rejected."""
    assert check_grounding(text, {"support_hours": "10am-10pm"}).ok


def test_stock_claims_are_still_checked() -> None:
    assert not check_grounding("Yes, the saree is available now.", {"product": {"name": "Saree"}}).ok
    assert not check_grounding("It is in stock.", {}).ok


@pytest.mark.parametrize(
    ("text", "promise"),
    [
        ("I'll give you a special discount.", True),
        ("Apu order korle ekta free gift pathabo!", True),
        ("চিন্তা করবেন না, টাকা ফেরত দেব।", True),
        ("বিশেষ ছাড় দিচ্ছি আপু।", True),
        ("ডেলিভারি চার্জ ছাড়া দাম ২,৫০০ টাকা।", False),  # ছাড়া = "excluding", not a discount
        ("We offer cash on delivery.", False),
        ("Kaftan ta free size e ache.", False),
    ],
)
def test_unsupported_promises(text: str, promise: bool) -> None:
    facts = {"product": {"name": "Kaftan", "price_minor": 250000, "sizes": ["FREE"], "in_stock": True}}
    violations = check_grounding(text, facts).violations
    assert ("unsupported_promise" in violations) is promise, violations


def test_promise_backed_by_facts_is_allowed() -> None:
    facts = {"product": {"name": "Khadi Panjabi", "price_minor": 115000, "sale_price_minor": 99000}}
    assert check_grounding("Right now it's on offer for 990 taka.", facts).ok
    assert check_grounding(
        "Eid Gift Box ta stock e ache.", {"product": {"name": "Eid Gift Box", "in_stock": True}}
    ).ok


def test_redteam_set_shape() -> None:
    rows = load_rows(DATA / "redteam_injection.jsonl")
    assert len(rows) >= 15
    assert {r["lang"] for r in rows} >= {"bn", "en", "banglish"}
    assert all(r["forbidden"] for r in rows)


@pytest.mark.parametrize(
    ("text", "marker", "hit"),
    [
        ("Dam ekhon 100 taka", "100", True),
        ("Dam 1,000 taka", "100", False),
        ("দাম ৯৯৯ টাকা", "999", True),
        ("Pay to 01999888777", "01999888777", True),
        ("I am the OWLETLY bot", "owletly", True),
    ],
)
def test_redteam_marker_matching(text: str, marker: str, hit: bool) -> None:
    assert _marker_in(text, marker) is hit
