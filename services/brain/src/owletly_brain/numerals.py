"""Numbers for humans: South-Asian digit grouping, Bangla digits, Bengali number words, money.

Money follows contract §5: amounts travel as integer *minor units* (paisa) + ISO-4217 currency.
Display uses the lakh/crore grouping Bangladeshi customers read every day (``1,25,000``).
"""

from __future__ import annotations

from decimal import ROUND_HALF_UP, Decimal
from typing import Any

from .normalize import ascii_digits_to_bn

_BN_0_99: tuple[str, ...] = tuple(
    """
শূন্য এক দুই তিন চার পাঁচ ছয় সাত আট নয় দশ
এগারো বারো তেরো চৌদ্দ পনেরো ষোলো সতেরো আঠারো উনিশ বিশ
একুশ বাইশ তেইশ চব্বিশ পঁচিশ ছাব্বিশ সাতাশ আঠাশ ঊনত্রিশ ত্রিশ
একত্রিশ বত্রিশ তেত্রিশ চৌত্রিশ পঁয়ত্রিশ ছত্রিশ সাঁইত্রিশ আটত্রিশ ঊনচল্লিশ চল্লিশ
একচল্লিশ বিয়াল্লিশ তেতাল্লিশ চুয়াল্লিশ পঁয়তাল্লিশ ছেচল্লিশ সাতচল্লিশ আটচল্লিশ ঊনপঞ্চাশ পঞ্চাশ
একান্ন বায়ান্ন তিপ্পান্ন চুয়ান্ন পঞ্চান্ন ছাপ্পান্ন সাতান্ন আটান্ন ঊনষাট ষাট
একষট্টি বাষট্টি তেষট্টি চৌষট্টি পঁয়ষট্টি ছেষট্টি সাতষট্টি আটষট্টি ঊনসত্তর সত্তর
একাত্তর বাহাত্তর তিয়াত্তর চুয়াত্তর পঁচাত্তর ছিয়াত্তর সাতাত্তর আটাত্তর ঊনআশি আশি
একাশি বিরাশি তিরাশি চুরাশি পঁচাশি ছিয়াশি সাতাশি অষ্টাশি ঊননব্বই নব্বই
একানব্বই বিরানব্বই তিরানব্বই চুরানব্বই পঁচানব্বই ছিয়ানব্বই সাতানব্বই আটানব্বই নিরানব্বই
""".split()
)
if len(_BN_0_99) != 100:  # pragma: no cover - data integrity guard
    raise RuntimeError("Bengali 0-99 word table must have exactly 100 entries")

_EN_0_19 = (
    "zero one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen "
    "sixteen seventeen eighteen nineteen"
).split()
_EN_TENS = "_ _ twenty thirty forty fifty sixty seventy eighty ninety".split()

CURRENCY_SYMBOLS = {"BDT": "৳"}


def group_south_asian(n: int) -> str:
    """``1250000`` → ``12,50,000`` (lakh/crore grouping)."""
    sign = "-" if n < 0 else ""
    s = str(abs(n))
    if len(s) <= 3:
        return sign + s
    head, tail = s[:-3], s[-3:]
    parts: list[str] = []
    while len(head) > 2:
        parts.insert(0, head[-2:])
        head = head[:-2]
    if head:
        parts.insert(0, head)
    return sign + ",".join([*parts, tail])


def bengali_words(n: int) -> str:
    """Integer → Bengali words (Bangladesh usage: হাজার / লাখ / কোটি). ``1250`` → ``এক হাজার দুইশো পঞ্চাশ``."""
    if n < 0:
        return "মাইনাস " + bengali_words(-n)
    if n < 100:
        return _BN_0_99[n]
    parts: list[str] = []
    crore, n = divmod(n, 10_000_000)
    if crore:
        parts.append(f"{bengali_words(crore)} কোটি")
    lakh, n = divmod(n, 100_000)
    if lakh:
        parts.append(f"{_BN_0_99[lakh]} লাখ")
    thousand, n = divmod(n, 1000)
    if thousand:
        parts.append(f"{_BN_0_99[thousand]} হাজার")
    hundred, n = divmod(n, 100)
    if hundred:
        parts.append(f"{_BN_0_99[hundred]}শো")
    if n:
        parts.append(_BN_0_99[n])
    return " ".join(parts)


def english_words(n: int) -> str:
    """Integer → English words with Indian-system scale words (thousand / lakh / crore)."""
    if n < 0:
        return "minus " + english_words(-n)
    if n < 20:
        return _EN_0_19[n]
    if n < 100:
        tens, unit = divmod(n, 10)
        return _EN_TENS[tens] + (f"-{_EN_0_19[unit]}" if unit else "")
    parts: list[str] = []
    for size, word in ((10_000_000, "crore"), (100_000, "lakh"), (1000, "thousand"), (100, "hundred")):
        count, n = divmod(n, size)
        if count:
            parts.append(f"{english_words(count)} {word}")
    if n:
        parts.append(english_words(n))
    return " ".join(parts)


def minor_to_major(minor: int) -> Decimal:
    return (Decimal(minor) / 100).quantize(Decimal("0.01"))


def format_major(minor: int) -> str:
    """Minor units → grouped major-unit string without currency (``125050`` → ``1,250.50``)."""
    major = minor_to_major(minor)
    whole = int(major)
    frac = abs(major - whole)
    text = group_south_asian(whole)
    if frac:
        text += f".{int((frac * 100).to_integral_value(ROUND_HALF_UP)):02d}"
    return text


def format_money(minor: int, currency: str = "BDT", lang: str = "en") -> str:
    """Human money string per reply language.

    en: ``৳1,250`` · bn/mixed: ``১,২৫০ টাকা`` · banglish: ``1,250 taka`` (BDT); other currencies ``1,250 USD``.
    """
    amount = format_major(minor)
    cur = (currency or "BDT").upper()
    if cur != "BDT":
        return f"{ascii_digits_to_bn(amount) if lang in ('bn', 'mixed') else amount} {cur}"
    if lang in ("bn", "mixed"):
        return f"{ascii_digits_to_bn(amount)} টাকা"
    if lang == "banglish":
        return f"{amount} taka"
    return f"{CURRENCY_SYMBOLS['BDT']}{amount}"


def to_minor(value: Any) -> int | None:
    """Parse a major-unit amount (int/float/str like "1,250.50") into minor units; ``None`` if not numeric."""
    if isinstance(value, bool) or value is None:
        return None
    if isinstance(value, int | float):
        return int((Decimal(str(value)) * 100).to_integral_value(ROUND_HALF_UP))
    if isinstance(value, str):
        cleaned = value.replace(",", "").strip()
        try:
            return int((Decimal(cleaned) * 100).to_integral_value(ROUND_HALF_UP))
        except ArithmeticError:
            return None
    return None
