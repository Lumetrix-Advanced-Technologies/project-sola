"""AI listing writer (ADR-0025 §5): ``POST /v1/listing/write``.

One owletly product → channel-specific listing copy (title, bullets, description, category hint, attributes) for
each requested channel and language (``en``, ``bn``), within each channel's documented limits:

==================  =====  =======  ======  ===========  ===================================================
channel             title  bullets  bullet  description  source
==================  =====  =======  ======  ===========  ===================================================
shopify             255    5        200     5000 (HTML)  Shopify product title limit; bullets in descriptionHtml
woocommerce         200    6        200     5000 (HTML)  WooCommerce REST (no hard limit: owletly default)
daraz               150    6        150     3000 (HTML)  Daraz seller guidance; highlights → short_description
amazon              200    5        200     2000         Amazon product title requirements (2025-01-21)
meta_catalog        200    5        150     5000         Meta catalog fields (title ≤ 200, description ≤ 9999)
google_merchant     150    6        150     5000         Google product data specification
whop                100    5        150     3000         Whop (no documented limit: owletly default)
==================  =====  =======  ======  ===========  ===================================================

**Facts only.** The copy may state only what the product data says. With an LLM (``ANTHROPIC_API_KEY``) every
draft is checked by :func:`check_facts` — any number not in the facts, any price, currency or promotional claim,
any link, e-mail or phone number not in the facts rejects that draft — and a rejected draft (or any LLM failure) is
replaced by the deterministic writer (:func:`template_drafts`), which arranges the facts without inventing anything.
Without an LLM the deterministic writer is used throughout; Bangla drafts then use Bangla labels and the product's
Bangla name, and say that the facts are not translated (``bn_translation_unavailable``).

Platform data serves only that merchant at inference time and is never used to train models (D-746).
"""

from __future__ import annotations

import html
import json
import re
import unicodedata
from dataclasses import dataclass, field
from typing import Any

from .providers.llm import LLMError, LLMProvider


@dataclass(frozen=True, slots=True)
class Limits:
    title: int
    bullets: int
    bullet: int
    description: int
    html: bool = False


LIMITS: dict[str, Limits] = {
    "shopify": Limits(255, 5, 200, 5000, True),
    "woocommerce": Limits(200, 6, 200, 5000, True),
    "daraz": Limits(150, 6, 150, 3000, True),
    "amazon": Limits(200, 5, 200, 2000),
    "meta_catalog": Limits(200, 5, 150, 5000),
    "google_merchant": Limits(150, 6, 150, 5000),
    "whop": Limits(100, 5, 150, 3000),
}

LANGUAGES = ("en", "bn")
INTERNAL_KEYS = {"supplier_offer", "source", "brand"}
BN_LABELS = {
    "color": "রং",
    "colour": "রং",
    "size": "সাইজ",
    "material": "উপাদান",
    "fabric": "কাপড়",
    "brand": "ব্র্যান্ড",
    "weight": "ওজন",
    "origin": "উৎপত্তি",
    "warranty": "ওয়ারেন্টি",
    "model": "মডেল",
    "style": "স্টাইল",
    "pattern": "প্যাটার্ন",
    "capacity": "ধারণক্ষমতা",
    "dimensions": "মাপ",
}
TITLE_KEYS = ("color", "colour", "material", "fabric", "size")
AMAZON_BAD = str.maketrans({"!": "", "$": "", "?": "", "_": " ", "{": "", "}": "", "^": "", "¬": "", "¦": ""})

_SPACE = re.compile(r"\s+")
_TAG = re.compile(r"<[^>]*>")
_BN_DIGITS = str.maketrans("০১২৩৪৫৬৭৮৯", "0123456789")
_NUMBER = re.compile(r"\d+(?:[.,]\d+)?")
_LINK = re.compile(r"(https?://|www\.|\S+@\S+\.\w+)", re.IGNORECASE)
# price, currency and promotional claims the copy must not make unless the facts say so
_CLAIMS = [
    "৳",
    "$",
    "€",
    "£",
    "tk",
    "taka",
    "টাকা",
    "bdt",
    "usd",
    "price",
    "দাম",
    "মূল্য",
    "discount",
    "ছাড়",
    "% off",
    "sale",
    "free shipping",
    "free delivery",
    "ফ্রি ডেলিভারি",
    "cheapest",
    "best price",
    "guarantee",
    "guaranteed",
    "100%",
]


def one_line(s: str | None) -> str:
    return _SPACE.sub(" ", s or "").strip()


def strip_html(s: str | None) -> str:
    return one_line(html.unescape(_TAG.sub(" ", s or "")))


def clip(s: str, n: int) -> str:
    """Shorten ``s`` to at most ``n`` characters, at a word boundary when one is near."""
    s = (s or "").strip()
    if n <= 0 or len(s) <= n:
        return s
    cut = s[:n]
    space = cut.rfind(" ")
    if space > n * 2 // 3:
        cut = cut[:space]
    return cut.strip().rstrip(" ,;:-–—/|")


def _label(key: str, lang: str) -> str:
    k = key.strip().lower()
    if lang == "bn" and k in BN_LABELS:
        return BN_LABELS[k]
    k = k.replace("_", " ")
    return k[:1].upper() + k[1:]


def _has_bengali(s: str) -> bool:
    return any("ঀ" <= ch <= "৿" for ch in s)


def _no_shouting(s: str) -> str:
    words = []
    for w in s.split():
        letters = [c for c in w if c.isalpha()]
        if len(letters) > 4 and all(c.isupper() for c in letters):
            w = w.lower().capitalize()
        words.append(w)
    return " ".join(words)


@dataclass
class Draft:
    channel: str
    language: str
    title: str
    bullets: list[str] = field(default_factory=list)
    description: str = ""
    category_hint: str = ""
    attributes: dict[str, str] = field(default_factory=dict)
    warnings: list[str] = field(default_factory=list)

    def as_dict(self) -> dict[str, Any]:
        return {
            "channel": self.channel,
            "language": self.language,
            "title": self.title,
            "bullets": self.bullets,
            "description": self.description,
            "category_hint": self.category_hint,
            "attributes": self.attributes,
            "warnings": self.warnings,
        }


def _attr_keys(product: dict[str, Any]) -> list[str]:
    attrs = product.get("attributes") or {}
    return sorted(k for k, v in attrs.items() if str(v).strip() and k.lower() not in INTERNAL_KEYS)


def _options(product: dict[str, Any]) -> tuple[list[str], dict[str, list[str]]]:
    opts: dict[str, list[str]] = {}
    for v in product.get("variants") or []:
        for k, val in (v.get("attributes") or {}).items():
            val = str(val).strip()
            if val and val not in opts.setdefault(k, []):
                opts[k].append(val)
            opts.setdefault(k, [])
    return sorted(opts), opts


def template_draft(product: dict[str, Any], channel: str, lang: str) -> Draft:
    """The deterministic draft: the product's facts arranged for ``channel`` in ``lang``."""
    lim = LIMITS[channel]
    attrs = product.get("attributes") or {}
    name = one_line(product.get("name"))
    if lang == "bn" and one_line(product.get("name_bn")):
        name = one_line(product.get("name_bn"))
    title = name
    brand = one_line(product.get("brand"))
    if brand and brand.lower() not in title.lower():
        title = f"{brand} {title}"
    keys = _attr_keys(product)
    extra = [one_line(str(attrs[k])) for k in keys if k.lower() in TITLE_KEYS]
    if extra:
        title += " - " + ", ".join(extra)
    if channel == "amazon":
        title = one_line(title.translate(AMAZON_BAD))
    if channel in ("google_merchant", "meta_catalog"):
        title = _no_shouting(title)
    d = Draft(
        channel=channel,
        language=lang,
        title=clip(title, lim.title),
        category_hint=clip(one_line(product.get("category")), 200),
        attributes={k: str(attrs[k]) for k in keys},
    )
    if len(title) > lim.title:
        d.warnings.append(f"title_shortened: {lim.title} characters at most on {channel}")
    for k in keys:
        if len(d.bullets) < lim.bullets:
            d.bullets.append(clip(f"{_label(k, lang)}: {one_line(str(attrs[k]))}", lim.bullet))
    opt_keys, opts = _options(product)
    for k in opt_keys:
        if len(d.bullets) >= lim.bullets or not opts[k]:
            continue
        if lang == "bn":
            prefix = f"{_label(k, 'bn')} (পাওয়া যাচ্ছে): "
        else:
            prefix = f"Available {_label(k, 'en').lower()}s: "
        d.bullets.append(clip(prefix + ", ".join(opts[k]), lim.bullet))
    desc = strip_html(product.get("description"))
    if not desc:
        desc = name
        d.warnings.append("no_description: the product has no description; add one for a richer listing")
    d.description = clip(desc, lim.description)
    if lang == "bn" and desc and not _has_bengali(desc):
        d.warnings.append("bn_translation_unavailable: facts are kept in their original language")
    return d


def template_drafts(product: dict[str, Any], channels: list[str], languages: list[str]) -> list[Draft]:
    return [
        template_draft(product, ch, lang)
        for ch in channels
        if ch in LIMITS
        for lang in languages
        if lang in LANGUAGES
    ]


# ----------------------------------------------------------------------------- guardrail -------
def _facts_text(product: dict[str, Any]) -> str:
    parts: list[str] = [json.dumps(product, ensure_ascii=False)]
    return unicodedata.normalize("NFC", " ".join(parts)).translate(_BN_DIGITS).lower()


def check_facts(product: dict[str, Any], draft: Draft) -> list[str]:
    """Violations of the facts-only rule (empty = the draft states nothing beyond the product data)."""
    facts = _facts_text(product)
    text = unicodedata.normalize("NFC", " ".join([draft.title, *draft.bullets, draft.description])).translate(
        _BN_DIGITS
    )
    low = text.lower()
    violations: list[str] = []
    fact_numbers = set(_NUMBER.findall(facts))
    for num in _NUMBER.findall(low):
        if num not in fact_numbers and num.replace(",", ".") not in fact_numbers:
            violations.append(f"number_not_in_facts:{num}")
    for claim in _CLAIMS:
        if claim in low and claim not in facts:
            violations.append(f"claim:{claim}")
    for link in _LINK.findall(text):
        if link.lower() not in facts:
            violations.append("link_or_contact")
    return violations


def enforce_limits(d: Draft) -> Draft:
    lim = LIMITS[d.channel]
    d.title = clip(one_line(d.title), lim.title)
    d.bullets = [clip(one_line(b), lim.bullet) for b in d.bullets if one_line(b)][: lim.bullets]
    d.description = clip((d.description or "").strip(), lim.description)
    d.category_hint = clip(one_line(d.category_hint), 200)
    return d


# ------------------------------------------------------------------------------------ LLM -------
SYSTEM_PROMPT = """You write e-commerce listing copy for a small shop's products on several sales channels.
Rules, all mandatory:
- Use ONLY the facts in the product JSON. Never invent specifications, materials, sizes, measurements, numbers,
  certifications, origins, guarantees or benefits that the facts do not state.
- Never mention prices, discounts, currencies, shipping offers, stock levels, links, e-mails or phone numbers.
- No promotional superlatives ("best", "cheapest", "#1"), no ALL CAPS words, no emojis.
- Respect every channel's limits exactly (characters): title, number of bullets, characters per bullet, description.
- Language "en": natural English. Language "bn": natural Bangla (Bengali script); keep brand and model names as written.
- Reply with JSON only: {"drafts": [{"channel": "...", "language": "en|bn", "title": "...", "bullets": ["..."],
  "description": "...", "category_hint": "..."}]} with one draft per requested channel and language."""

TONES = {
    "neutral": "Clear and factual.",
    "friendly": "Warm and conversational, still factual.",
    "premium": "Refined and concise, still factual.",
}


def build_user_prompt(product: dict[str, Any], channels: list[str], languages: list[str], tone: str) -> str:
    limits = {
        ch: {
            "title": LIMITS[ch].title,
            "bullets": LIMITS[ch].bullets,
            "bullet": LIMITS[ch].bullet,
            "description": LIMITS[ch].description,
        }
        for ch in channels
    }
    return json.dumps(
        {
            "product": product,
            "channels": channels,
            "languages": languages,
            "limits": limits,
            "tone": TONES.get(tone or "neutral", TONES["neutral"]),
        },
        ensure_ascii=False,
    )


def _parse_llm(text: str) -> list[dict[str, Any]]:
    t = text.strip()
    if t.startswith("```"):
        t = t.strip("`")
        t = t[t.find("{") :]
    start, end = t.find("{"), t.rfind("}")
    if start < 0 or end < start:
        raise LLMError("unparseable", "no JSON object in the reply")
    try:
        data = json.loads(t[start : end + 1])
    except json.JSONDecodeError as exc:
        raise LLMError("unparseable", str(exc)) from exc
    drafts = data.get("drafts")
    if not isinstance(drafts, list):
        raise LLMError("unparseable", "no drafts list")
    return [d for d in drafts if isinstance(d, dict)]


@dataclass
class ListingResult:
    drafts: list[Draft]
    provider: str
    model: str | None = None
    fallback_reason: str | None = None
    guardrail_violations: list[str] = field(default_factory=list)


async def write_listings(
    product: dict[str, Any],
    channels: list[str],
    languages: list[str],
    llm: LLMProvider,
    mode: str = "auto",
    tone: str = "neutral",
) -> ListingResult:
    channels = [c for c in dict.fromkeys(channels) if c in LIMITS]
    languages = [lang for lang in dict.fromkeys(languages) if lang in LANGUAGES]
    templates = {(d.channel, d.language): d for d in template_drafts(product, channels, languages)}
    if mode == "template" or not llm.available:
        return ListingResult(drafts=list(templates.values()), provider="template")
    try:
        result = await llm.generate(
            system=SYSTEM_PROMPT, user=build_user_prompt(product, channels, languages, tone)
        )
        raw = _parse_llm(result.text)
    except LLMError as exc:
        return ListingResult(
            drafts=list(templates.values()), provider="template", fallback_reason=f"llm_{exc.reason}"
        )
    attrs = {k: str((product.get("attributes") or {})[k]) for k in _attr_keys(product)}
    chosen: dict[tuple[str, str], Draft] = {}
    violations: list[str] = []
    for item in raw:
        ch, lang = str(item.get("channel", "")), str(item.get("language", ""))
        if (ch, lang) not in templates or (ch, lang) in chosen:
            continue
        bullets = item.get("bullets") if isinstance(item.get("bullets"), list) else []
        d = enforce_limits(
            Draft(
                channel=ch,
                language=lang,
                title=str(item.get("title") or ""),
                bullets=[str(b) for b in bullets],
                description=strip_html(str(item.get("description") or "")),
                category_hint=str(item.get("category_hint") or product.get("category") or ""),
                attributes=dict(attrs),
            )
        )
        bad = check_facts(product, d) if d.title else ["empty_title"]
        if bad:
            violations.extend(f"{ch}/{lang}:{v}" for v in bad[:5])
            continue
        chosen[(ch, lang)] = d
    drafts: list[Draft] = []
    for key, tmpl in templates.items():
        if key in chosen:
            drafts.append(chosen[key])
        else:
            tmpl.warnings.append("ai_draft_rejected: written from the product facts instead")
            drafts.append(tmpl)
    fallback = None
    if violations:
        fallback = "guardrail"
    elif len(chosen) < len(templates):
        fallback = "llm_incomplete"
    provider = (result.provider or llm.name) if chosen else "template"
    return ListingResult(
        drafts=drafts,
        provider=provider,
        model=result.model if chosen else None,
        fallback_reason=fallback,
        guardrail_violations=violations,
    )
