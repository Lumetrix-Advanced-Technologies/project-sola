"""Lexicon sentiment for Bengali / Banglish / English chat, with negation, intensifiers and emoji.

Bengali and Banglish negate *after* the word ("valo na", "ভালো না", "bhalo lage nai"); English
negates *before* it ("not good"). Both windows are checked. Output: label + score in [-1, 1].
"""

from __future__ import annotations

import math
from dataclasses import dataclass

from .normalize import NormalizedText, nfc

_POS_LATIN = {
    "good": 1.0,
    "great": 1.4,
    "nice": 1.0,
    "awesome": 1.5,
    "excellent": 1.6,
    "love": 1.4,
    "loved": 1.4,
    "beautiful": 1.3,
    "pretty": 1.0,
    "perfect": 1.5,
    "amazing": 1.5,
    "best": 1.3,
    "happy": 1.2,
    "satisfied": 1.3,
    "thanks": 0.8,
    "recommended": 1.2,
    "fast": 0.8,
    "valo": 1.0,
    "sundor": 1.2,
    "joss": 1.4,
    "darun": 1.4,
    "osadharon": 1.6,
    "khushi": 1.3,
    "mashallah": 1.0,
    "alhamdulillah": 0.6,
    "dhonnobad": 0.8,
    "wow": 1.0,
    "cool": 0.8,
    "superb": 1.5,
    "fantastic": 1.5,
    "genuine": 0.8,
}
_NEG_LATIN = {
    "bad": 1.2,
    "worst": 1.8,
    "poor": 1.1,
    "terrible": 1.7,
    "horrible": 1.7,
    "awful": 1.6,
    "fake": 1.6,
    "fraud": 2.0,
    "scam": 2.0,
    "cheat": 1.8,
    "cheated": 1.8,
    "damaged": 1.5,
    "broken": 1.4,
    "torn": 1.4,
    "late": 0.8,
    "delay": 0.9,
    "delayed": 0.9,
    "angry": 1.5,
    "disappointed": 1.6,
    "useless": 1.5,
    "rubbish": 1.6,
    "waste": 1.3,
    "wrong": 1.0,
    "faltu": 1.6,
    "baje": 1.4,
    "kharap": 1.3,
    "bekar": 1.4,
    "noshto": 1.4,
    "chera": 1.3,
    "chhera": 1.3,
    "vanga": 1.3,
    "bhanga": 1.3,
    "dhoka": 1.8,
    "batpar": 2.0,
    "protarona": 2.0,
    "rag": 1.0,
    "koshto": 1.0,
    "hotash": 1.4,
    "jhamela": 1.0,
    "birokto": 1.3,
    "jaghonno": 1.8,
    "vua": 1.6,
    "bhua": 1.6,
    "unhappy": 1.4,
    "hate": 1.6,
    "refund": 0.6,
    "complaint": 0.8,
    "pathetic": 1.8,
    "nonsense": 1.4,
    "bogus": 1.6,
    "chor": 1.8,
}
_POS_BN = {
    nfc(k): v
    for k, v in {
        "ভালো": 1.0,
        "ভাল": 1.0,
        "সুন্দর": 1.2,
        "দারুণ": 1.4,
        "দারুন": 1.4,
        "অসাধারণ": 1.6,
        "চমৎকার": 1.5,
        "খুশি": 1.3,
        "ধন্যবাদ": 0.8,
        "পছন্দ": 1.1,
        "জোস": 1.4,
        "সেরা": 1.3,
        "পারফেক্ট": 1.5,
        "মাশাআল্লাহ": 1.0,
    }.items()
}
_NEG_BN = {
    nfc(k): v
    for k, v in {
        "খারাপ": 1.3,
        "বাজে": 1.4,
        "ফালতু": 1.6,
        "নষ্ট": 1.4,
        "ছেঁড়া": 1.3,
        "ছেড়া": 1.3,
        "ভাঙা": 1.3,
        "ভাঙ্গা": 1.3,
        "ভুয়া": 1.6,
        "প্রতারণা": 2.0,
        "প্রতারক": 2.0,
        "ধোকা": 1.8,
        "ঠকানো": 1.8,
        "বিরক্ত": 1.3,
        "রাগ": 1.0,
        "হতাশ": 1.4,
        "দেরি": 0.8,
        "দেরী": 0.8,
        "ঝামেলা": 1.0,
        "বেকার": 1.4,
        "জঘন্য": 1.8,
        "ভুল": 0.8,
        "বাটপার": 2.0,
        "চোর": 1.8,
    }.items()
}
_NEGATORS_AFTER = {nfc(w) for w in ("na", "nai", "noy", "ni", "না", "নাই", "নয়", "নেই", "নি")}
_NEGATORS_BEFORE = {
    "not",
    "no",
    "never",
    "don't",
    "didn't",
    "isn't",
    "wasn't",
    "doesn't",
    "nothing",
    "hardly",
}
_INTENSIFIERS = {
    nfc(w)
    for w in (
        "very",
        "so",
        "too",
        "really",
        "extremely",
        "khub",
        "onek",
        "ekdom",
        "beshi",
        "অনেক",
        "খুব",
        "একদম",
        "বেশি",
        "totally",
        "super",
    )
}
_POS_EMOJI = set("😍😊😀😁😃😄🥰😘🙏👌💯🔥✨😎👍❤💕💖🤩☺🥳")
_NEG_EMOJI = set("😡😠🤬👎😤😞😢😭💔🙄😒😩😫🤮")


@dataclass(frozen=True, slots=True)
class SentimentResult:
    label: str  # positive | neutral | negative
    score: float  # [-1, 1]
    positive_terms: tuple[str, ...]
    negative_terms: tuple[str, ...]


def _polarity(token: str) -> tuple[float, str] | None:
    if token in _POS_LATIN:
        return _POS_LATIN[token], token
    if token in _NEG_LATIN:
        return -_NEG_LATIN[token], token
    if token and not token.isascii():
        # Bengali words take suffixes (ভালোই, খারাপটা) — allow a short tail.
        for lex, sign in ((_NEG_BN, -1.0), (_POS_BN, 1.0)):
            for term, weight in lex.items():
                if token.startswith(term) and len(token) - len(term) <= 3:
                    return sign * weight, term
    return None


def analyze_sentiment(text: NormalizedText) -> SentimentResult:
    tokens = [t for t in text.tokens if t not in "?!.,।;:"]
    total = 0.0
    pos: list[str] = []
    neg: list[str] = []
    for i, tok in enumerate(tokens):
        hit = _polarity(tok)
        if hit is None:
            continue
        value, term = hit
        before = tokens[max(0, i - 3) : i]
        after = tokens[i + 1 : i + 3]
        if any(b in _NEGATORS_BEFORE for b in before) or any(a in _NEGATORS_AFTER for a in after):
            value = -0.7 * value
        if any(b in _INTENSIFIERS for b in before[-1:]) or any(a in _INTENSIFIERS for a in after[:1]):
            value *= 1.5
        total += value
        (pos if value > 0 else neg).append(term)

    for e in text.emojis:
        for ch in e:
            if ch in _POS_EMOJI:
                total += 0.8
                pos.append(ch)
            elif ch in _NEG_EMOJI:
                total -= 1.0
                neg.append(ch)

    if total < 0 and text.original.count("!") >= 2:
        total *= 1.2  # "fraud!!!" is angrier than "fraud"
    score = round(math.tanh(total / 2.0), 3)
    label = "positive" if score > 0.25 else "negative" if score < -0.25 else "neutral"
    return SentimentResult(label, score, tuple(pos), tuple(neg))


def sentiment_lexicon_size() -> int:
    return len(_POS_LATIN) + len(_NEG_LATIN) + len(_POS_BN) + len(_NEG_BN)
