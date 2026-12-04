"""Language detection (bn / en / banglish / mixed) and text normalisation."""

from __future__ import annotations

import pytest

from owletly_brain.lang import detect_language
from owletly_brain.lexicon import BANGLISH_LEXICON, lexicon_sizes
from owletly_brain.normalize import (
    ascii_digits_to_bn,
    bn_digits_to_ascii,
    canonical_token,
    clean_text,
    normalize,
)


def lang(text: str, **kw: object) -> str:
    return detect_language(normalize(text), **kw).language  # type: ignore[arg-type]


# ------------------------------------------------------------------------- language detection --
@pytest.mark.parametrize(
    "text",
    [
        "এই ড্রেসটার দাম কত?",
        "আসসালামু আলাইকুম",
        "আমার অর্ডারটা কোথায়?",
        "৩টা লাগবে",
        "ডেলিভারি চার্জ কত টাকা?",
    ],
)
def test_bengali_script(text: str) -> None:
    assert lang(text) == "bn"


@pytest.mark.parametrize(
    "text",
    [
        "How much is this dress?",
        "Is the red one available in XL?",
        "I want to cancel my order",
        "Please deliver it to my office address",
        "Where is my parcel? It has been five days.",
    ],
)
def test_english(text: str) -> None:
    assert lang(text) == "en"


@pytest.mark.parametrize(
    "text",
    [
        "ei dress ta koto taka?",
        "2 ta lagbe",
        "vai delivery charge koto",
        "amar number 01712345678",
        "apu eta ki stock e ache?",
        "ami order korte chai",
        "kobe pabo product ta?",
        "valo na, ferot dite chai",
    ],
)
def test_banglish(text: str) -> None:
    assert lang(text) == "banglish"


@pytest.mark.parametrize(
    "text",
    [
        "ভাই dress টা কত taka?",
        "apu এই ড্রেসটা stock e ache?",
        "delivery charge কত?",
    ],
)
def test_mixed_script(text: str) -> None:
    assert lang(text) == "mixed"


def test_no_letters_uses_hints_then_default() -> None:
    assert lang("12345") == "banglish"  # service default
    assert lang("12345", default_language="bn") == "bn"
    assert lang("👍", locale_hint="en-US") == "en"
    assert lang("01712345678", context_language="bn") == "bn"


def test_confidence_bounds() -> None:
    for text in ("ei dress ta koto taka?", "এই ড্রেসটার দাম কত?", "How much?", "ok", ""):
        r = detect_language(normalize(text))
        assert 0.0 <= r.confidence <= 1.0
        assert r.language in ("bn", "en", "banglish", "mixed")


def test_banglish_lexicon_is_large_enough() -> None:
    assert len(BANGLISH_LEXICON) >= 150
    assert lexicon_sizes()["banglish_tokens"] == len(BANGLISH_LEXICON)
    for word in ("koto", "taka", "lagbe", "ache", "dam", "vai", "apu", "kobe", "pabo", "chai"):
        assert canonical_token(word) in BANGLISH_LEXICON, word


# ------------------------------------------------------------------------------ normalisation --
def test_bangla_digits_round_trip() -> None:
    assert bn_digits_to_ascii("০১২৩৪৫৬৭৮৯") == "0123456789"
    assert ascii_digits_to_bn("0123456789") == "০১২৩৪৫৬৭৮৯"
    assert bn_digits_to_ascii("দাম ৮৫০ টাকা") == "দাম 850 টাকা"


def test_clean_text_emoji_whitespace_and_punctuation() -> None:
    assert clean_text("  koto   taka???  😍😍 ") == "koto taka?"
    assert clean_text("vai​ koto") == "vai koto"  # zero-width space


def test_clean_text_keeps_line_breaks() -> None:
    """Regression: line breaks used to be collapsed, which merged name/phone/address lines."""
    assert (
        clean_text("Rahima  \n\n 01712345678\r\nHouse 12,  Dhaka") == "Rahima\n01712345678\nHouse 12, Dhaka"
    )


def test_normalize_spelling_variants_and_elongation() -> None:
    n = normalize("vaiii koto takaaa???  😍😍")
    assert n.normalized == "bhai koto taka?"
    assert n.emojis
    # common spelling variants converge on one canonical token
    assert canonical_token("vaia") == canonical_token("bhaiya") or canonical_token("vai") == "bhai"
    assert canonical_token("kto") == canonical_token("koto")


def test_normalize_is_idempotent_on_clean_input() -> None:
    once = normalize("ei dress ta koto taka?").normalized
    assert normalize(once).normalized == once


def test_word_tokens_drop_punctuation() -> None:
    assert "?" not in normalize("koto taka?").word_tokens
