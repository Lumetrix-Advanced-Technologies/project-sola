"""Text normalisation for Bengali / Banglish / English chat.

Two views of every message are produced:

* ``clean`` — Unicode NFC, Bangla digits → ASCII, zero-width joiners removed, emoji stripped,
  whitespace collapsed. **Case is preserved** — entity extraction (product codes, sizes) needs it.
* ``normalized`` — ``clean`` lower-cased, elongations repaired ("plzzz" → "please"),
  Banglish spelling variants canonicalised ("kto" → "koto", "vai" → "bhai"), digits split from
  classifiers ("2ta" → "2 ta", "৩টা" → "3 টা"). This is what the intent lexicons match against and
  what ``/v1/understand`` returns as ``normalized_text``.

NFC note: Unicode composition-excludes য় ড় ঢ় (U+09DF/U+09DC/U+09DD), so NFC *decomposes* them into
base + nukta. Every lexicon in this package is passed through :func:`nfc` at load time so both
sides of every comparison use the same form.
"""

from __future__ import annotations

import re
import unicodedata
from dataclasses import dataclass

from .lexicon import KNOWN_VOCAB, PHRASE_CANON, SPELLING_VARIANTS

BN_DIGITS = "০১২৩৪৫৬৭৮৯"
_DIGIT_TABLE = str.maketrans(
    BN_DIGITS + "٠١٢٣٤٥٦٧٨٩" + "۰۱۲۳۴۵۶۷۸۹",
    "0123456789" * 3,
)
_TO_BN_DIGITS = str.maketrans("0123456789", BN_DIGITS)

# Bengali block. Letters are what we count for script detection (vowel signs etc. are marks).
BN_BLOCK = "ঀ-৿"
_BN_LETTER_RE = re.compile(r"[অ-হৎড়-য়ৰৱ]")
_ZERO_WIDTH_RE = re.compile(r"[​‌‍⁠﻿]")
_EMOJI_RE = re.compile(
    "["
    "\U0001f000-\U0001faff"  # emoticons, pictographs, transport, supplemental symbols, flags
    "☀-➿"  # misc symbols + dingbats (❤ ✔ ☺ …)
    "⬀-⯿"  # stars/arrows (⭐)
    "︎️"  # variation selectors
    "]+",
)
_URL_RE = re.compile(r"https?://\S+|www\.\S+", re.IGNORECASE)
_WS_RE = re.compile(r"\s+")
_HSPACE_RE = re.compile(r"[^\S\n]+")
_NEWLINES_RE = re.compile(r" ?\n\s*")
_ELONGATION_RE = re.compile(r"([a-z])\1{2,}")
_DOUBLE_RE = re.compile(r"([a-z])\1")
_PUNCT_RUN_RE = re.compile(r"([?!.।,])\1+")
# Tokeniser over the (lower-cased) clean text: product-code-like alnum tokens (#a12, sku123),
# Bengali runs, Latin words (with apostrophes), numbers (with thousands separators / decimals),
# any other single non-space symbol.
_TOKEN_RE = re.compile(
    rf"#?[a-z]{{1,4}}-?\d+[a-z]?(?![a-z0-9])|#\d+|[{BN_BLOCK}]+|[a-z]+(?:'[a-z]+)?|\d+(?:[.,]\d+)*|[^\s\w]",
    re.UNICODE,
)
_PUNCT_TOKENS = frozenset("?!.,।;:)(\"'")


def nfc(text: str) -> str:
    """Unicode NFC + zero-width removal. Use for *every* lexicon entry and every input."""
    return _ZERO_WIDTH_RE.sub("", unicodedata.normalize("NFC", text))


def bn_digits_to_ascii(text: str) -> str:
    """Convert Bangla (০-৯), Arabic-Indic and Persian digits to ASCII."""
    return text.translate(_DIGIT_TABLE)


def ascii_digits_to_bn(text: str) -> str:
    return text.translate(_TO_BN_DIGITS)


def extract_emojis(text: str) -> list[str]:
    return [m.group(0) for m in _EMOJI_RE.finditer(text)]


def count_bn_letters(text: str) -> int:
    return len(_BN_LETTER_RE.findall(text))


def canonical_token(token: str) -> str:
    """Canonicalise one lower-case Latin token (elongation repair + Banglish spelling variants)."""
    if not token or not token.isascii() or not token.isalpha():
        return token
    reduced = _ELONGATION_RE.sub(r"\1\1", token)  # "plzzzz" -> "plzz"
    if reduced in SPELLING_VARIANTS:
        return SPELLING_VARIANTS[reduced]
    if reduced in KNOWN_VOCAB:
        return reduced
    single = _DOUBLE_RE.sub(r"\1", reduced)  # "kooto" -> "koto", "vaii" -> "vai"
    if single in SPELLING_VARIANTS:
        return SPELLING_VARIANTS[single]
    if single in KNOWN_VOCAB:
        return single
    return reduced


@dataclass(frozen=True, slots=True)
class NormalizedText:
    original: str
    clean: str
    normalized: str
    tokens: tuple[str, ...]
    emojis: tuple[str, ...]

    @property
    def word_tokens(self) -> tuple[str, ...]:
        return tuple(t for t in self.tokens if t not in _PUNCT_TOKENS)


def clean_text(text: str) -> str:
    out = nfc(text)
    out = bn_digits_to_ascii(out)
    out = _EMOJI_RE.sub(" ", out)
    out = _PUNCT_RUN_RE.sub(r"\1", out)
    # Collapse whitespace but keep line breaks: customers put name / phone / address on separate
    # lines, and the address segmenter relies on them.
    out = _HSPACE_RE.sub(" ", out)
    return _NEWLINES_RE.sub("\n", out).strip()


def normalize(text: str) -> NormalizedText:
    original = text
    emojis = tuple(extract_emojis(nfc(text)))
    clean = clean_text(text)

    lowered = _URL_RE.sub(" link ", clean).lower()
    for phrase, canon in PHRASE_CANON:
        if phrase in lowered:
            lowered = re.sub(rf"(?<![a-z]){re.escape(phrase)}(?![a-z])", canon, lowered)

    tokens: list[str] = []
    for raw in _TOKEN_RE.findall(lowered):
        if raw.isascii() and raw.isalpha():
            tokens.append(canonical_token(raw))
        else:
            tokens.append(raw)

    parts: list[str] = []
    for tok in tokens:
        if parts and tok in _PUNCT_TOKENS:
            parts[-1] = parts[-1] + tok
        else:
            parts.append(tok)
    normalized = " ".join(parts)
    return NormalizedText(
        original=original,
        clean=clean,
        normalized=normalized,
        tokens=tuple(tokens),
        emojis=emojis,
    )
