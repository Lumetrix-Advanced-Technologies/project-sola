"""Language identification: ``bn`` | ``en`` | ``banglish`` | ``mixed``.

* Script split first: Bengali words (U+0980–U+09FF) vs Latin words.
* ``mixed`` = both scripts present and the minority script holds at least
  ``Settings.mixed_minority_share`` of the words ("ডেলিভারি charge কত").
* Latin-only text is ``banglish`` vs ``en`` by lexicon evidence: weighted hits in the curated
  Banglish lexicon vs English function words. Commerce nouns (order, price, delivery…) are neutral.
* Tokens that are not language — sizes/codes in caps (``XL``, ``SKU``, ``COD``), alphanumeric codes
  (``A12``), numbers — are ignored.
* Messages with no evidence fall back to the conversation's language, then the locale hint, then a
  configured default.
"""

from __future__ import annotations

import re
from dataclasses import dataclass

from .lexicon import BANGLISH_LEXICON, ENGLISH_FUNCTION_WORDS
from .normalize import NormalizedText, canonical_token

# A Bengali word must contain a letter; a classifier glued to a number ("3টা") is not a word.
_BN_WORD_RE = re.compile(r"(?<![\dঀ-৿])[ঀ-৿]*[অ-হৎড়-য়][ঀ-৿]*")
# Latin words not glued to a preceding letter/digit-letter code; trailing digits disqualify (A12).
_LATIN_WORD_RE = re.compile(r"(?<![A-Za-z])[A-Za-z]+(?:'[A-Za-z]+)?(?![A-Za-z0-9])")


@dataclass(frozen=True, slots=True)
class LanguageResult:
    language: str
    confidence: float
    bn_words: int
    latin_words: int
    banglish_score: float
    english_score: float
    source: str  # "script" | "lexicon" | "fallback"


def _locale_to_language(locale_hint: str | None) -> str | None:
    if not locale_hint:
        return None
    hint = locale_hint.strip().lower().replace("_", "-")
    if hint in ("bn", "en", "banglish", "mixed"):
        return hint
    if hint.startswith("bn"):
        # bn-latn / bn-en style hints mean romanised Bengali
        return "banglish" if "latn" in hint or "en" in hint.split("-")[1:] else "bn"
    if hint.startswith("en"):
        return "en"
    return None


def _latin_tokens(clean: str) -> list[str]:
    out: list[str] = []
    for m in _LATIN_WORD_RE.finditer(clean):
        word = m.group(0)
        start = m.start()
        # glued to a preceding digit+letter code like "2XL" is fine ("2ta" is Banglish), but
        # short all-caps tokens are sizes / codes / abbreviations (XL, SKU, COD, BDT), not language.
        if word.isupper() and len(word) <= 4:
            continue
        if start > 0 and clean[start - 1] == "#":
            continue
        out.append(canonical_token(word.lower()))
    return out


def detect_language(
    text: NormalizedText,
    *,
    locale_hint: str | None = None,
    context_language: str | None = None,
    default_language: str = "banglish",
    mixed_minority_share: float = 0.2,
) -> LanguageResult:
    bn_words = len(_BN_WORD_RE.findall(text.clean))
    latin = _latin_tokens(text.clean)
    latin_words = len(latin)

    b_score = sum(BANGLISH_LEXICON.get(t, 0.0) for t in latin)
    e_score = sum(ENGLISH_FUNCTION_WORDS.get(t, 0.0) for t in latin if BANGLISH_LEXICON.get(t, 0.0) < 1.0)

    def fallback(conf: float) -> LanguageResult:
        lang = (
            (context_language if context_language in ("bn", "en", "banglish", "mixed") else None)
            or _locale_to_language(locale_hint)
            or default_language
        )
        return LanguageResult(lang, conf, bn_words, latin_words, b_score, e_score, "fallback")

    if bn_words == 0 and latin_words == 0:
        return fallback(0.3)

    if latin_words == 0:
        return LanguageResult("bn", 0.98, bn_words, 0, 0.0, 0.0, "script")

    if bn_words > 0:
        minority = min(bn_words, latin_words) / (bn_words + latin_words)
        if minority >= mixed_minority_share:
            conf = round(0.6 + min(0.35, minority), 3)
            return LanguageResult("mixed", conf, bn_words, latin_words, b_score, e_score, "script")
        if bn_words > latin_words:
            conf = round(0.9 - minority, 3)
            return LanguageResult("bn", conf, bn_words, latin_words, b_score, e_score, "script")

    # Latin (dominant or only): Banglish vs English by lexicon evidence.
    if b_score >= 1.0 and b_score >= 0.5 * e_score:
        conf = round(min(0.97, 0.6 + 0.1 * b_score - 0.05 * e_score), 3)
        return LanguageResult("banglish", max(conf, 0.55), bn_words, latin_words, b_score, e_score, "lexicon")
    if e_score > 0:
        conf = round(min(0.97, 0.6 + 0.08 * e_score - 0.1 * b_score), 3)
        return LanguageResult("en", max(conf, 0.5), bn_words, latin_words, b_score, e_score, "lexicon")
    if b_score > 0:
        if context_language in ("en", "banglish"):
            return fallback(0.45)
        return LanguageResult("banglish", 0.5, bn_words, latin_words, b_score, e_score, "lexicon")
    # Only neutral words (e.g. "price?", "XL ok", "Dhaka"): follow the conversation if we know it.
    if context_language in ("bn", "en", "banglish", "mixed") or _locale_to_language(locale_hint):
        return fallback(0.4)
    return LanguageResult("en", 0.4, bn_words, latin_words, b_score, e_score, "lexicon")
