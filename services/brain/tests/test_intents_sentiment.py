"""Intent classifier behaviour beyond the labelled sets: context boosts, calibration, sentiment."""

from __future__ import annotations

import pytest

from owletly_brain.intents import INTENTS, calibrate
from owletly_brain.nlu import understand
from owletly_brain.normalize import normalize
from owletly_brain.sentiment import analyze_sentiment


def intent(text: str, **context: str) -> str:
    return understand(text, context=context or None).intent.intent


def test_closed_intent_set_matches_contract() -> None:
    assert set(INTENTS) == {
        "greeting",
        "product_inquiry",
        "price_inquiry",
        "availability",
        "order_intent",
        "provide_phone",
        "provide_address",
        "confirm_order",
        "cancel_order",
        "order_status",
        "complaint",
        "human_handoff",
        "smalltalk",
        "unknown",
    }


@pytest.mark.parametrize(
    ("text", "context", "expected"),
    [
        ("01712345678", {"previous_intent": "order_intent"}, "provide_phone"),
        ("০১৭১২৩৪৫৬৭৮", {"awaiting": "phone"}, "provide_phone"),
        ("Mirpur 10, Dhaka", {"awaiting": "address"}, "provide_address"),
        ("House 7, Road 3, Uttara", {"previous_intent": "provide_phone"}, "provide_address"),
        ("ji", {"awaiting": "confirmation"}, "confirm_order"),
        ("হ্যাঁ", {"awaiting": "confirmation"}, "confirm_order"),
        ("na thak", {"awaiting": "confirmation"}, "cancel_order"),
    ],
)
def test_conversation_context_boost(text: str, context: dict[str, str], expected: str) -> None:
    assert intent(text, **context) == expected


def test_context_raises_confidence_of_bare_yes() -> None:
    bare = understand("ji").intent
    awaited = understand("ji", context={"awaiting": "confirmation"}).intent
    assert awaited.intent == "confirm_order"
    assert awaited.confidence > bare.confidence + 0.2


def test_gibberish_is_unknown_with_no_evidence() -> None:
    u = understand("asdf qwerty zxcv")
    assert u.intent.intent == "unknown"
    assert all(score == 0.0 for score in u.intent.scores.values())
    assert u.intent.evidence == {}


def test_confidence_calibration_is_monotonic_and_bounded() -> None:
    assert 0.0 <= calibrate(0.0, 0.0) <= 1.0
    assert calibrate(6.0, 0.0) > calibrate(3.0, 0.0) > calibrate(1.0, 0.0)
    assert calibrate(5.0, 0.5) > calibrate(5.0, 4.5)  # a clear margin is more confident
    for top in (0.5, 2.0, 10.0, 100.0):
        assert 0.0 <= calibrate(top, top / 2) <= 1.0


def test_alternatives_are_sorted_and_include_top() -> None:
    u = understand("vai dam koto ar stock e ache?")
    alts = u.intent.alternatives
    assert alts and alts[0][0] == u.intent.intent
    assert [s for _, s in alts] == sorted((s for _, s in alts), reverse=True)


# -------------------------------------------------------------------------------- sentiment -----
@pytest.mark.parametrize(
    ("text", "label"),
    [
        ("khub valo product, thank you apu 😍", "positive"),
        ("প্রোডাক্ট খুব ভালো, ধন্যবাদ", "positive"),
        ("Great quality, loved it!", "positive"),
        ("faltu product, taka ferot chai 😡", "negative"),
        ("একদম বাজে প্রোডাক্ট", "negative"),
        ("not good at all", "negative"),
        ("valo na", "negative"),  # post-posed Bengali negator
        ("dam koto?", "neutral"),
        ("ok", "neutral"),
    ],
)
def test_sentiment_labels(text: str, label: str) -> None:
    r = analyze_sentiment(normalize(text))
    assert r.label == label, r
    assert -1.0 <= r.score <= 1.0


def test_complaint_carries_negative_sentiment() -> None:
    u = understand("product ta faltu, chera chilo. taka ferot chai")
    assert u.intent.intent == "complaint"
    assert u.sentiment.label == "negative"
