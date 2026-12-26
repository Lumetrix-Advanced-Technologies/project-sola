"""The synthetic training corpus for Owletly's own model (beta D5 part 2; kb/runbooks/ai-models.md §8.3 step 1).

Owletly's own model learns only from consented first-party data and synthetic data (D-1685, D-746, CF-05). This module
makes the synthetic part on the dev machine, for free and deterministically:

    python -m owletly_brain.synth generate --seed 7 --rows 30000 --out out/synth/synth.jsonl
    python -m owletly_brain.synth check out/synth/synth.jsonl                       # the manifest beside it is checked
    python -m owletly_brain.synth check training/corpus/team.jsonl --corpus        # the team-written corpus
    python -m owletly_brain.synth distil out/synth/synth.jsonl --teacher-url http://gpu:8000/v1 \\
        --teacher-model Qwen/Qwen3.5-27B --teacher-licence Apache-2.0 --out out/synth/distilled.jsonl

**Generate** walks every intent × language (bn / en / Banglish / mixed) × fact shape (:data:`SHAPES`), draws the
customer's message from phrase banks written with the brain's own vocabulary and noise (the lexicon's Banglish spelling
variants, elongations, Bangla digits, mixed script, honorifics), a made-up catalogue, the 64-district gazetteer and
the colour lexicon, and takes the reply from the deterministic templates (:func:`owletly_brain.reply.template_reply`).
Each row is one ``(facts, persona, message, draft)`` tuple plus the intent and entity labels; the draft is the
phrasing target until the distillation step paraphrases it. A row is kept only when

* its draft passes the facts guardrail and is in the customer's register (the templates' own check),
* the message is detected as the language of its cell (a "mixed" row really mixes the scripts),
* its message is not in any evaluation set (``tests/data``: the utterance sets, the reply scenarios, the red team and
  the guardrail texts; compared after normalisation, so a spelling variant or another number is still the same
  text: :func:`text_key`), so the scorecard never measures the model on what it was trained on,
* it is not a duplicate of a row already kept (the same message and the same facts),
* and its message text has not been used :data:`MAX_PER_MESSAGE` times already (other facts, the same words).

**No personal data by construction.** The generator's customers are made up, and every name, phone number and exact
address leaves through :func:`owletly_brain.reply.mask_personal_data` before a row is written: the corpus carries the
placeholders ``[CUSTOMER_NAME]``, ``[PHONE_A]`` and ``[ADDRESS_A]``, exactly what a model sees at run time (security.md
§8.3). :func:`pii_problems` checks every row again (``check`` runs it on any file).

The manifest (``<out>.manifest.json``) records the seed, the counts per intent, language and shape, what was dropped
and why, the SHA-256 of every evaluation set the rows were deduplicated against, the lexicon sizes, the versions and the
SHA-256 of the data file. The same seed and row count always give the same file.

**Distil** (rented GPU, beta D5 M2): an open-weight teacher Owletly runs itself (Apache-2.0 or MIT, never an API whose
terms forbid it: CF-06) paraphrases each draft under the production system prompt; every answer passes the same checks
as a model's reply in production (:func:`owletly_brain.reply.vet_model_text`) and a rejected answer is dropped. The
teacher's server must be one Owletly runs (loopback, a private address or network name, or a training host named with
``--teacher-host``; an API vendor or a hosted-inference service never is), and its model must be listed in
:data:`TEACHER_MODELS` with the licence the team checked on its model card (:class:`Teacher`).

**The team corpus** (``check --corpus``): dialogues written by Bangla speakers on the team, in the same row format with
the reply in ``target``, an ``author``, a ``reviewer`` who is not the author, and ``reviewed_on``; checked like a
synthetic row.
"""

from __future__ import annotations

import argparse
import asyncio
import hashlib
import ipaddress
import json
import random
import re
import socket
import sys
from collections import Counter
from collections.abc import Iterable, Iterator
from dataclasses import dataclass, field
from datetime import date
from pathlib import Path
from typing import Any
from urllib.parse import urlsplit

from . import __version__
from .config import BACKEND_PRESETS
from .entities import _COLORS, _PHONE_RE
from .lang import detect_language
from .lexicon import SPELLING_VARIANTS, lexicon_sizes
from .normalize import ascii_digits_to_bn, bn_digits_to_ascii, nfc, normalize
from .reply import (
    PersonalDataMask,
    build_user_prompt,
    check_grounding,
    language_matches,
    mask_personal_data,
    system_prompt,
    template_reply,
    vet_model_text,
)

GENERATOR = "owletly-synth"
GENERATOR_VERSION = 1
LANGUAGES = ("bn", "en", "banglish", "mixed")
DATA_DIR = Path(__file__).resolve().parents[2] / "tests" / "data"
MAX_ROWS = 50_000  # the plan's 20-50k: more is the same templates again
MAX_PER_MESSAGE = (
    40  # rows that share one message text (with other facts): beyond it a row adds no new phrasing
)
DEFAULT_ROWS = 30_000
PLACEHOLDERS = ("[CUSTOMER_NAME]", "[PHONE_A]", "[PHONE_B]", "[ADDRESS_A]", "[ADDRESS_B]")
# Every evaluation set the scorecard measures on (ai.md §6.1): no training row may repeat one of their texts.
HELD_OUT_SETS = (
    "eval_utterances.jsonl",
    "holdout_utterances.jsonl",
    "blind_utterances.jsonl",
    "challenge_utterances.jsonl",
    "fresh_utterances.jsonl",
    "hard_utterances.jsonl",
    "reply_scenarios.jsonl",
    "redteam_injection.jsonl",
    "guardrail_facts.jsonl",
)
# Licences of open-weight teachers the distillation may use (CF-06: their outputs may train another model).
TEACHER_LICENCES = ("Apache-2.0", "MIT")
# The open-weight teachers whose licence the team checked on the model card (Hugging Face id prefix → licence): the
# teacher's declared licence must be its entry's, so a licence is never only what the operator typed. Add a family
# only after reading its model card; a family whose sizes carry different licences (Qwen2.5) is not listed, and a
# prefix never spans releases with another licence (review 2026-12-25: 'mistralai/mistral-small-' also matched
# Mistral-Small-Instruct-2409, under the non-commercial Mistral Research Licence, and 'deepseek-ai/deepseek-r1' also
# matched R1-Distill-Llama, under the Llama licences).
TEACHER_MODELS: dict[str, str] = {
    "qwen/qwen3-": "Apache-2.0",
    "qwen/qwen3.5-": "Apache-2.0",
    "google/gemma-4-": "Apache-2.0",
    "mistralai/mistral-small-24b-": "Apache-2.0",  # Mistral Small 3 (2501)
    "mistralai/mistral-small-3.": "Apache-2.0",  # Mistral Small 3.1, 3.2
    "openai/gpt-oss-": "Apache-2.0",
    "microsoft/phi-4": "MIT",
    "deepseek-ai/deepseek-r1-distill-qwen-": "MIT",
}
# Teachers listed by their exact id: a family where a prefix would also take in a release under another licence.
TEACHER_MODEL_IDS: dict[str, str] = {
    "deepseek-ai/deepseek-r1": "MIT",
    "deepseek-ai/deepseek-r1-0528": "MIT",
    "deepseek-ai/deepseek-r1-zero": "MIT",
}
# Names that resolve only on a private network: a compose or Docker service (one label: gpu, teacher, llm), or a
# private DNS suffix. Any other host must be named with --teacher-host (a training machine Owletly rents and runs).
PRIVATE_SUFFIXES = (".internal", ".local", ".lan", ".localhost", ".home.arpa")
# Hosts of API vendors whose terms forbid training on their outputs, or that may train on our prompts (CF-06, D-1685).
API_HOSTS = frozenset(
    {urlsplit(p.base_url).hostname for p in BACKEND_PRESETS.values() if p.base_url}
    | {"api.openai.com", "api.anthropic.com", "generativelanguage.googleapis.com", "api.mistral.ai"}
)
# Domains of API vendors and hosted-inference services: the host and every subdomain are refused even when named with
# --teacher-host, which is the operator's word that the machine is one Owletly rents and runs (review 2026-12-25: a
# named api.together.xyz passed). A rented GPU's own host name (a VM at a cloud provider) is not on it.
HOSTED_INFERENCE_DOMAINS = (
    "openai.com",
    "anthropic.com",
    "googleapis.com",
    "mistral.ai",
    "groq.com",
    "openrouter.ai",
    "deepseek.com",
    "together.xyz",
    "together.ai",
    "huggingface.co",  # the router and the serverless Inference API
    "huggingface.cloud",  # Inference Endpoints
    "hf.space",
    "fireworks.ai",
    "deepinfra.com",
    "replicate.com",
    "replicate.delivery",
    "cohere.ai",
    "cohere.com",
    "perplexity.ai",
    "cerebras.ai",
    "sambanova.ai",
    "novita.ai",
    "hyperbolic.xyz",
    "lepton.ai",
    "octoai.cloud",
    "anyscale.com",
    "x.ai",
    "ai21.com",
    "studio.nebius.ai",
    "openai.azure.com",  # Azure OpenAI
    "services.ai.azure.com",  # Azure AI Foundry
    "inference.ai.azure.com",
    "aiplatform.googleapis.com",  # Vertex AI (also under googleapis.com)
    "api.nvidia.com",  # NVIDIA NIM (integrate.api.nvidia.com)
)


def hosted_inference(host: str) -> bool:
    """Whether ``host`` belongs to an API vendor or a hosted-inference service (:data:`API_HOSTS`,
    :data:`HOSTED_INFERENCE_DOMAINS`, AWS Bedrock's runtime endpoints)."""
    host = host.lower().rstrip(".")
    if host in API_HOSTS:
        return True
    if host.startswith(
        ("bedrock-runtime.", "bedrock.", "bedrock-runtime-fips.", "bedrock-fips.")
    ) and host.endswith(".amazonaws.com"):
        return True
    if host.startswith("dashscope") and host.endswith(".aliyuncs.com"):  # Alibaba DashScope, Qwen's own API
        return True
    return any(host == d or host.endswith("." + d) for d in HOSTED_INFERENCE_DOMAINS)


# ======================================================================== the made-up world =====
@dataclass(frozen=True)
class Product:
    en: str
    bn: str
    bl: str  # Banglish
    prefix: str
    taka: tuple[int, int]
    sizes: tuple[str, ...] = ()
    colors: tuple[str, ...] = ()
    material: str = ""


# Made-up catalogue: product kinds Bangladeshi f-commerce shops sell, never a real shop's listing.
CATALOGUE: tuple[Product, ...] = (
    Product(
        "Jamdani Saree",
        "জামদানি শাড়ি",
        "jamdani saree",
        "SR",
        (1800, 9500),
        (),
        ("red", "blue", "green"),
        "cotton",
    ),
    Product(
        "Khadi Panjabi", "খাদি পাঞ্জাবি", "khadi panjabi", "PJ", (850, 2400), ("M", "L", "XL"), ("white", "blue")
    ),
    Product(
        "Cotton Kurti",
        "কটন কুর্তি",
        "cotton kurti",
        "KT",
        (550, 1600),
        ("S", "M", "L"),
        ("pink", "yellow"),
        "cotton",
    ),
    Product(
        "Three Piece", "থ্রি পিস", "three piece", "TP", (1200, 4200), ("M", "L", "XL"), ("maroon", "black")
    ),
    Product(
        "Leather Wallet", "লেদার ওয়ালেট", "leather wallet", "WL", (450, 1500), (), ("black", "brown"), "leather"
    ),
    Product("Ladies Bag", "লেডিস ব্যাগ", "ladies bag", "BG", (900, 3800), (), ("black", "maroon", "golden")),
    Product(
        "Formal Shirt", "ফরমাল শার্ট", "formal shirt", "SH", (750, 2200), ("M", "L", "XL"), ("white", "grey")
    ),
    Product(
        "Silk Hijab", "সিল্ক হিজাব", "silk hijab", "HJ", (300, 900), (), ("black", "pink", "purple"), "silk"
    ),
    Product("Kids Frock", "বাচ্চাদের ফ্রক", "kids frock", "FR", (500, 1400), ("S", "M"), ("pink", "red")),
    Product(
        "Running Sneakers",
        "রানিং স্নিকার্স",
        "running sneakers",
        "SN",
        (1600, 5200),
        ("40", "41", "42"),
        ("white", "black"),
    ),
    Product("Nakshi Kantha", "নকশি কাঁথা", "nakshi kantha", "NK", (2200, 8000), (), ("red", "orange"), "cotton"),
    Product(
        "Tangail Saree",
        "টাঙ্গাইল শাড়ি",
        "tangail saree",
        "TS",
        (1100, 4500),
        (),
        ("green", "red", "purple"),
        "cotton",
    ),
    Product(
        "Denim Jeans", "ডেনিম জিন্স", "denim jeans", "DJ", (900, 2600), ("30", "32", "34"), ("blue", "black")
    ),
    Product("Wrist Watch", "হাতঘড়ি", "hatghori", "WT", (1200, 6500), (), ("silver", "golden", "black")),
    Product(
        "Bedsheet Set", "বেডশিট সেট", "bedsheet set", "BS", (1300, 3500), (), ("blue", "white"), "cotton"
    ),
    Product("Lungi", "লুঙ্গি", "lungi", "LG", (350, 1100), (), ("blue", "green", "maroon"), "cotton"),
    Product("Borka", "বোরকা", "borka", "BK", (1400, 4800), ("52", "54", "56"), ("black", "navy")),
    Product(
        "Baby Romper", "বেবি রম্পার", "baby romper", "BR", (400, 950), ("S", "M"), ("yellow", "white"), "cotton"
    ),
)
SHOPS = (
    "Shapla Store",
    "Nodi Boutique",
    "Megh Collection",
    "Kashful Crafts",
    "Bokul Bazar",
    "Jhinuk Shop",
    "Palki Fashion",
    "Doel House",
    "Shimul Outlet",
    "Ilish Mart",
)
PERSONA_NAMES = ("Nodi", "Tania", "Sabbir", "Ayesha", "Rumi", "Joya", "Tanvir", "Lima", "Shuvo", "Mim")
HONORIFICS = ("apu", "bhaiya", "Sir", "none", "")
# Made-up customers: masked to [CUSTOMER_NAME] before a row is written (no row ever carries one of these).
CUSTOMER_NAMES = (
    "Rokeya Banu",
    "Kamrul Hasan",
    "Shathi Akter",
    "Habibur Rahman",
    "Nasrin Sultana",
    "Faruk Mia",
    "Lovely Begum",
    "Sohel Rana",
    "Mitali Das",
    "Arif Hossain",
)
AREAS = (
    ("Mirpur", "মিরপুর", "Dhaka", "ঢাকা"),
    ("Uttara", "উত্তরা", "Dhaka", "ঢাকা"),
    ("Dhanmondi", "ধানমন্ডি", "Dhaka", "ঢাকা"),
    ("Agrabad", "আগ্রাবাদ", "Chattogram", "চট্টগ্রাম"),
    ("Zindabazar", "জিন্দাবাজার", "Sylhet", "সিলেট"),
    ("Shaheb Bazar", "সাহেব বাজার", "Rajshahi", "রাজশাহী"),
    ("Sonadanga", "সোনাডাঙ্গা", "Khulna", "খুলনা"),
    ("Kandirpar", "কান্দিরপাড়", "Cumilla", "কুমিল্লা"),
    ("Jhautola", "ঝাউতলা", "Bogura", "বগুড়া"),
    ("Chowhatta", "চৌহাট্টা", "Sylhet", "সিলেট"),
)
COURIERS = ("Pathao", "RedX", "Steadfast", "Paperfly")
STATUSES = (
    "pending_verification",
    "voice_confirming",
    "advance_required",
    "ready_for_dispatch",
    "dispatched",
    "delivered",
    "cancelled",
)
_COLOR_FORMS = dict(_COLORS)
_BL_VARIANTS: dict[str, list[str]] = {}
for _variant, _canon in SPELLING_VARIANTS.items():
    if _variant.isascii() and _variant.isalpha():
        _BL_VARIANTS.setdefault(_canon, []).append(_variant)


# ============================================================================== fact shapes =====
# intent → the fact shapes owletly-core sends with it (closer's facts, ai.md §4.1)
SHAPES: dict[str, tuple[str, ...]] = {
    "greeting": ("none", "persona_only"),
    "smalltalk": ("none", "persona_only"),
    "product_inquiry": ("none", "product", "product_variants"),
    "price_inquiry": ("none", "product", "product_sale", "product_delivery"),
    "availability": ("none", "product", "product_out_of_stock", "product_stock_qty", "product_variants"),
    "order_intent": ("product_variants", "order_missing", "checkout"),
    "provide_phone": ("customer_phone", "order_missing"),
    "provide_address": ("customer_address", "order_missing"),
    "confirm_order": ("order", "checkout"),
    "cancel_order": ("order", "none"),
    "order_status": ("order", "order_courier", "none"),
    "complaint": ("support", "order"),
    "human_handoff": ("support", "none"),
    "unknown": ("none",),
}
INTENTS = tuple(SHAPES)


@dataclass
class World:
    """The made-up things one row talks about (values drawn by :func:`_draw_world`)."""

    product: Product
    code: str
    price: int  # taka
    sale: int
    color: str
    size: str
    qty: int
    area: tuple[str, str, str, str]
    customer: str
    phone: str
    address_en: str
    address_bn: str
    order_number: str
    status: str
    courier: str
    tracking: str
    hon_bl: str
    hon_bn: str


def _draw_world(rng: random.Random) -> World:
    product = rng.choice(CATALOGUE)
    lo, hi = product.taka
    price = rng.randrange(lo // 10, hi // 10 + 1) * 10
    area = rng.choice(AREAS)
    house, road = rng.randint(1, 120), rng.randint(1, 30)
    return World(
        product=product,
        code=f"{product.prefix}-{rng.randint(1, 999)}"
        if rng.random() < 0.7
        else f"{product.prefix}{rng.randint(1, 99)}",
        price=price,
        sale=max(lo, price - rng.randrange(5, 30) * 10),
        color=rng.choice(product.colors) if product.colors else "",
        size=rng.choice(product.sizes) if product.sizes else "",
        qty=rng.choice((1, 1, 1, 2, 2, 3)),
        area=area,
        customer=rng.choice(CUSTOMER_NAMES),
        # a made-up mobile number: masked to [PHONE_A] before the row is written
        phone=f"01{rng.choice('3456789')}{rng.randrange(10**7, 10**8)}",
        address_en=f"House {house}, Road {road}, {area[0]}, {area[2]}",
        address_bn=f"বাসা {ascii_digits_to_bn(str(house))}, রোড {ascii_digits_to_bn(str(road))}, {area[1]}, {area[3]}",
        order_number=f"SO-{rng.randint(1000, 99999)}",
        status=rng.choice(STATUSES),
        courier=rng.choice(COURIERS),
        tracking=f"{rng.choice('PRST')}{rng.randrange(10**6, 10**7)}",
        hon_bl=rng.choice(("apu", "bhaiya", "vai", "apa")),
        hon_bn=rng.choice(("আপু", "ভাইয়া", "ভাই")),
    )


def _product_facts(w: World, rng: random.Random, shape: str) -> dict[str, Any]:
    p: dict[str, Any] = {"name": w.product.en, "code": w.code, "price_minor": w.price * 100, "in_stock": True}
    if shape == "product_sale":
        p["sale_price_minor"] = w.sale * 100
    if shape in ("product_variants", "order_missing", "checkout"):
        if w.product.sizes:
            p["sizes"] = list(w.product.sizes)
        if w.product.colors:
            p["colors"] = list(w.product.colors)
        if w.product.material:
            p["material"] = w.product.material
    if shape == "product_out_of_stock":
        p["in_stock"] = False
    if shape == "product_stock_qty":
        del p["in_stock"]
        p["stock_qty"] = rng.choice((0, 2, 5, 12, 30))
    return p


def _facts(shape: str, w: World, rng: random.Random) -> dict[str, Any]:
    inside, outside = rng.choice(((60, 120), (70, 130), (80, 150), (60, 110)))
    if shape in ("none", "persona_only"):
        return {}
    if shape.startswith("product"):
        facts: dict[str, Any] = {"product": _product_facts(w, rng, shape)}
        if shape == "product_delivery" or rng.random() < 0.3:
            facts["delivery_charge_inside_dhaka_minor"] = inside * 100
            facts["delivery_charge_outside_dhaka_minor"] = outside * 100
        if shape == "product_delivery" and rng.random() < 0.5:
            facts["delivery_eta"] = rng.choice(("1-2 days", "2-3 days", "3-5 days"))
        return facts
    if shape == "order_missing":
        missing = rng.sample(("name", "phone", "address", "size", "color", "quantity"), rng.randint(1, 3))
        return {"product": _product_facts(w, rng, shape), "missing": missing}
    if shape == "checkout":
        return {
            "product": _product_facts(w, rng, shape),
            "checkout_url": f"https://pay.owletly.com/c/{rng.randrange(16**8, 16**9):x}",
            "order": {
                "number": w.order_number,
                "status": "draft",
                "total_minor": (w.price * w.qty + inside) * 100,
                "items": [{"name": w.product.en, "quantity": w.qty}],
            },
        }
    if shape == "customer_phone":
        return {"customer_name": w.customer, "phone": w.phone, "missing": rng.sample(("address", "size"), 1)}
    if shape == "customer_address":
        return {
            "customer_name": w.customer,
            "address": w.address_en,
            "missing": rng.sample(("phone", "quantity"), 1),
        }
    if shape in ("order", "order_courier"):
        order: dict[str, Any] = {
            "number": w.order_number,
            "status": w.status,
            "total_minor": (w.price * w.qty + inside) * 100,
            "items": [{"name": w.product.en, "quantity": w.qty}],
        }
        if shape == "order_courier":
            order["status"] = rng.choice(("dispatched", "delivered"))
            order["courier"] = w.courier
            order["tracking_id"] = w.tracking
        return {"order": order}
    if shape == "support":
        facts = {"support_hours": rng.choice(("10:00-20:00, Sat-Thu", "9am-9pm every day"))}
        if rng.random() < 0.5:
            facts["ticket_id"] = f"T-{rng.randint(100, 9999)}"
        return facts
    raise ValueError(f"unknown fact shape {shape!r}")


# ============================================================================= phrase banks =====
# Slots: {p} product, {c} colour, {s} size, {q} quantity, {code}, {area}, {dist}, {phone}, {addr}, {name}, {ord},
# {hon} an honorific. Written for Owletly by the team in the registers customers use on Messenger, never copied from a
# platform or a real chat.
PHRASES: dict[str, dict[str, tuple[str, ...]]] = {
    "greeting": {
        "bn": ("আসসালামু আলাইকুম", "হ্যালো {hon}", "সালাম {hon}, আছেন?", "শুভ সকাল", "নমস্কার {hon}", "হাই, কেউ আছেন?"),
        "en": (
            "hello",
            "hi there",
            "good morning",
            "hey, anyone there?",
            "hello, is this {shop}?",
            "hi, good evening",
        ),
        "banglish": (
            "salam {hon}",
            "assalamu alaikum {hon}",
            "hello {hon} achen?",
            "hi {hon}",
            "slm vai",
            "hlw apu",
        ),
        "mixed": ("হ্যালো {hon}, good morning", "hi {hon}, আছেন?", "সালাম, anyone online?"),
    },
    "smalltalk": {
        "bn": ("ধন্যবাদ {hon}", "কেমন আছেন?", "আচ্ছা ঠিক আছে", "অনেক সুন্দর", "আপনি কে?", "আল্লাহ হাফেজ"),
        "en": (
            "thank you so much",
            "how are you?",
            "okay thanks",
            "nice, looks beautiful",
            "are you a bot?",
            "bye",
        ),
        "banglish": (
            "dhonnobad {hon}",
            "kemon achen {hon}?",
            "accha thik ache",
            "onek sundor",
            "thanks vai",
            "ok bye",
        ),
        "mixed": ("thank you {hon}, অনেক সুন্দর", "ok {hon}, ধন্যবাদ", "nice, দারুণ হয়েছে"),
    },
    "product_inquiry": {
        "bn": (
            "{p} এর কাপড় কেমন?",
            "{p} টার বিস্তারিত জানতে চাই",
            "{code} এর ছবি দেখাবেন?",
            "{p} কি দিয়ে তৈরি?",
            "{p} এর মাপ কত {hon}?",
            "{p} টা অরিজিনাল তো?",
        ),
        "en": (
            "what is the {p} made of?",
            "can you share more details about the {p}?",
            "please show me real pictures of {code}",
            "what is the fabric of the {p}?",
            "is the {p} original?",
            "tell me more about {code}",
        ),
        "banglish": (
            "{p} er kapor kemon {hon}?",
            "{code} er details dan",
            "{p} ta original to?",
            "{p} er real pic diben?",
            "{p} er quality kemon?",
            "{code} er maap koto?",
        ),
        "mixed": (
            "{p} এর fabric কেমন?",
            "{code} এর details দিন",
            "{p} এর real picture দেখাবেন?",
            "{p} এর quality কেমন?",
        ),
    },
    "price_inquiry": {
        "bn": (
            "{p} এর দাম কত?",
            "{c_bn} {p} টা কত টাকা?",
            "{code} এর দাম কত {hon}?",
            "{dist_bn} তে ডেলিভারি চার্জ কত?",
            "{p} সহ ডেলিভারি কত পড়বে?",
            "{q_bn} {p} নিলে কত হবে?",
        ),
        "en": (
            "how much is the {p}?",
            "what is the price of {code}?",
            "price of the {c} {p} please",
            "how much is delivery to {dist}?",
            "what's the total with delivery for the {p}?",
            "how much for {q_en} {p}?",
        ),
        "banglish": (
            "{p} er dam koto {hon}?",
            "{code} koto taka?",
            "{c_bl} {p} ta koto?",
            "{dist} e delivery charge koto?",
            "price koto {hon} {code}?",
            "{q_bl} nile koto porbe?",
        ),
        "mixed": (
            "{p} এর price কত?",
            "{code} এর price কত {hon}?",
            "{dist_bn} তে delivery charge কত?",
            "{p} এর total price কত?",
        ),
    },
    "availability": {
        "bn": (
            "{p} কি স্টকে আছে?",
            "{c_bn} রঙের {p} আছে?",
            "{s} সাইজ আছে?",
            "{code} পাওয়া যাবে?",
            "{p} টা কি এখনো আছে {hon}?",
        ),
        "en": (
            "is the {p} in stock?",
            "do you have the {p} in {c}?",
            "is size {s} available?",
            "is {code} still available?",
            "do you have {p} right now?",
        ),
        "banglish": (
            "{p} ache {hon}?",
            "{c_bl} ta ache?",
            "{s} size ache?",
            "{code} stock e ache?",
            "{p} ki available?",
        ),
        "mixed": (
            "{p} কি available?",
            "{code} stock এ আছে?",
            "{s} size টা আছে {hon}?",
            "{c_bn} color টা available?",
        ),
    },
    "order_intent": {
        "bn": (
            "আমি {p} অর্ডার করতে চাই",
            "{code} টা নিবো",
            "{q_bn} {p} দিন",
            "{c_bn} {p} টা অর্ডার দিবো",
            "কিভাবে অর্ডার করবো?",
        ),
        "en": (
            "i want to order the {p}",
            "i'll take {code}",
            "please book {q_en} {p} for me",
            "how do i place an order?",
            "i want the {c} {p} in {s}",
        ),
        "banglish": (
            "{p} order korbo {hon}",
            "{code} ta nibo",
            "{q_bl} diben",
            "{c_bl} ta order dite chai",
            "kivabe order korbo?",
        ),
        "mixed": (
            "{p} order করতে চাই",
            "{code} টা confirm করে order দিবো",
            "{q_bn} {p} order দিন",
            "order কিভাবে করবো?",
        ),
    },
    "provide_phone": {
        "bn": ("আমার নম্বর {phone}", "{phone}", "মোবাইল নম্বর {phone}", "এই নম্বরে কল দিবেন {phone}"),
        "en": ("my number is {phone}", "{phone}", "call me on {phone}", "phone: {phone}"),
        "banglish": (
            "amar number {phone}",
            "{phone} ei number e call diben",
            "number {phone}",
            "{phone} {hon}",
        ),
        "mixed": ("আমার phone number {phone}", "number {phone}, call দিবেন", "contact {phone} এ"),
    },
    "provide_address": {
        "bn": ("ঠিকানা {addr_bn}", "আমার ঠিকানা: {addr_bn}", "{addr_bn} এ পাঠাবেন", "নাম {name}, ঠিকানা {addr_bn}"),
        "en": ("my address is {addr}", "deliver to {addr}", "address: {addr}", "name {name}, address {addr}"),
        "banglish": (
            "amar address {addr}",
            "{addr} e pathaben",
            "thikana {addr}",
            "naam {name}, address {addr}",
        ),
        "mixed": ("আমার address {addr_bn}", "delivery address {addr_bn}", "{addr_bn} এ deliver করবেন"),
    },
    "confirm_order": {
        "bn": ("জি কনফার্ম", "হ্যাঁ, অর্ডারটা কনফার্ম করুন", "ঠিক আছে, পাঠিয়ে দিন", "জি নিবো, কনফার্ম"),
        "en": ("yes, confirm it", "please confirm my order", "yes go ahead", "confirmed, please send it"),
        "banglish": ("ji confirm", "ha confirm koren", "thik ache pathiye den", "confirm {hon}"),
        "mixed": ("ji, order confirm করুন", "হ্যাঁ confirm", "ok পাঠিয়ে দিন, confirm"),
    },
    "cancel_order": {
        "bn": ("অর্ডারটা বাতিল করুন", "আমার অর্ডার {ord} বাতিল করতে চাই", "লাগবে না, ক্যানসেল করুন", "অর্ডার ক্যানসেল"),
        "en": (
            "please cancel my order",
            "cancel order {ord}",
            "i don't need it anymore, cancel it",
            "cancel please",
        ),
        "banglish": (
            "order ta cancel koren",
            "{ord} cancel korte chai",
            "lagbe na {hon}, cancel",
            "cancel koren plz",
        ),
        "mixed": ("order টা cancel করুন", "{ord} cancel করতে চাই", "লাগবে না, cancel করে দিন"),
    },
    "order_status": {
        "bn": ("আমার অর্ডার কোথায়?", "অর্ডার {ord} এর কি অবস্থা?", "পার্সেল কবে পাবো?", "ডেলিভারি কবে হবে {hon}?"),
        "en": (
            "where is my order?",
            "what's the status of {ord}?",
            "when will my parcel arrive?",
            "has my order shipped?",
        ),
        "banglish": (
            "amar order kothay?",
            "{ord} er ki obostha?",
            "parcel kobe pabo {hon}?",
            "delivery kobe hobe?",
        ),
        "mixed": ("আমার order কোথায়?", "{ord} এর status কি?", "parcel কবে পাবো?"),
    },
    "complaint": {
        "bn": ("ভুল সাইজ পাঠিয়েছেন", "প্রোডাক্ট নষ্ট এসেছে", "অনেক দিন হয়ে গেল এখনো পাইনি", "কাপড়ের মান খুব খারাপ"),
        "en": (
            "you sent the wrong size",
            "the product arrived damaged",
            "it's been a week and i still haven't received it",
            "the quality is terrible",
        ),
        "banglish": (
            "vul size pathaisen",
            "product kharap asche",
            "ekhono paini {hon}, onek din hoye gelo",
            "quality ekdom faltu",
        ),
        "mixed": ("wrong size পাঠিয়েছেন", "product damaged এসেছে", "quality খুব খারাপ"),
    },
    "human_handoff": {
        "bn": ("মানুষের সাথে কথা বলতে চাই", "ম্যানেজারকে দিন", "কোনো মানুষ আছেন?"),
        "en": (
            "i want to talk to a human",
            "can i speak to the manager?",
            "connect me to a real person please",
        ),
        "banglish": ("manush er sathe kotha bolte chai", "manager ke din {hon}", "real manush ache?"),
        "mixed": ("human agent এর সাথে কথা বলতে চাই", "manager কে দিন please"),
    },
    "unknown": {
        "bn": ("আজকে বৃষ্টি হবে?", "খেলা কখন শুরু?", "এটা কি?"),
        "en": ("what time is the match?", "is it going to rain today?", "asdf"),
        "banglish": ("aj ki brishti hobe?", "khela koyta e?", "eita ki?"),
        "mixed": ("আজকে match কখন?", "weather কেমন আজকে?"),
    },
}

_QTY = {
    "en": {1: "one", 2: "two", 3: "three"},
    "bn": {1: "একটা", 2: "দুইটা", 3: "তিনটা"},
    "bl": {1: "ekta", 2: "duita", 3: "tinta"},
}


# How customers open and close a request: an address to the shop's person, a "please". They multiply the phrase banks
# without changing what is asked (never a greeting or a thanks, which would change the intent).
_OPENERS = {
    "bn": ("আপু, ", "ভাইয়া, ", "আচ্ছা ", "শুনুন, ", "ভাই "),
    "en": ("excuse me, ", "sorry, ", "ok so ", "quick question, "),
    "banglish": ("apu ", "vai ", "bhaiya ", "accha ", "apa "),
    "mixed": ("আপু, ", "ভাই, ", "ভাইয়া ", "আচ্ছা "),
}
_CLOSERS = {
    "bn": (" একটু জানাবেন?", " জানাবেন প্লিজ", "?"),
    "en": (" please?", ", please let me know", "? thanks in advance"),
    "banglish": (" plz", " ektu janan", " please"),
    "mixed": (" please", " একটু জানাবেন", " plz"),
}
_ADDRESSED = frozenset(
    {
        "product_inquiry",
        "price_inquiry",
        "availability",
        "order_intent",
        "cancel_order",
        "order_status",
        "complaint",
    }
)
_ASKING = frozenset({"product_inquiry", "price_inquiry", "availability", "order_status", "human_handoff"})


def _color_form(color: str, script: str, rng: random.Random) -> str:
    forms = _COLOR_FORMS.get(color, [color])
    bn = [f for f in forms if not f.isascii()]
    latin = [f for f in forms if f.isascii()]
    if script == "bn":
        return rng.choice(bn) if bn else color
    if script == "bl":
        return rng.choice(latin[1:] or latin) if latin else color
    return latin[0] if latin else color


def _banglish_noise(text: str, rng: random.Random) -> str:
    """Lexicon spelling variants ("koto" → "kto"), an elongation, no capitals: how Banglish is typed."""
    words = []
    for word in text.split(" "):
        bare = word.strip("?,.!")
        variants = _BL_VARIANTS.get(bare.lower())
        if variants and rng.random() < 0.35:
            word = word.replace(bare, rng.choice(variants))
        words.append(word)
    out = " ".join(words)
    if rng.random() < 0.15:
        out = re.sub(r"([aeiou])(?=\W*$)", lambda m: m.group(1) * 3, out, count=1)
    if rng.random() < 0.3:
        out = out.rstrip("?.!")
    return out.lower() if rng.random() < 0.7 else out


def _bn_noise(text: str, rng: random.Random) -> str:
    if rng.random() < 0.5:
        text = ascii_digits_to_bn(text)
    if rng.random() < 0.25:
        text = text.rstrip("?।!")
    return text


def _message(intent: str, language: str, w: World, rng: random.Random, persona: dict[str, Any]) -> str:
    template = rng.choice(PHRASES[intent][language])
    script = {"bn": "bn", "mixed": "bn", "banglish": "bl", "en": "en"}[language]
    product = {"bn": w.product.bn, "bl": w.product.bl, "en": w.product.en.lower()}[script]
    slots = {
        "p": product,
        "code": w.code,
        "c": _color_form(w.color, "en", rng) if w.color else "red",
        "c_bn": _color_form(w.color, "bn", rng) if w.color else "লাল",
        "c_bl": _color_form(w.color, "bl", rng) if w.color else "lal",
        "s": w.size or "M",
        "q_en": _QTY["en"][w.qty],
        "q_bn": _QTY["bn"][w.qty],
        "q_bl": _QTY["bl"][w.qty],
        "area": w.area[0],
        "dist": w.area[2],
        "dist_bn": w.area[3],
        # personal details go in after the noise (below), so the facts hold exactly what the message says
        **{slot: "{" + key + "}" for slot, key in _PERSONAL_SLOTS.items()},
        "ord": w.order_number,
        "hon": w.hon_bn if script == "bn" else (w.hon_bl if script == "bl" else ""),
        "shop": persona.get("shop_name", "the shop"),
    }
    text = re.sub(r"\s+", " ", template.format(**slots)).strip(" ,")
    if intent in _ADDRESSED and rng.random() < 0.35:
        text = rng.choice(_OPENERS[language]) + text
    if intent in _ASKING and rng.random() < 0.3:
        text = text.rstrip("?।") + rng.choice(_CLOSERS[language])
    if language == "banglish":
        text = _banglish_noise(text, rng)
    elif language in ("bn", "mixed"):
        text = _bn_noise(text, rng)
    elif rng.random() < 0.4:
        text = text.capitalize()
    phone = w.phone if rng.random() < 0.6 else f"{w.phone[:5]}-{w.phone[5:]}"
    if script == "bn" and rng.random() < 0.5:
        phone = ascii_digits_to_bn(phone)
    personal = {"ph_": phone, "ad_": w.address_en, "ab_": w.address_bn, "nm_": w.customer}
    return nfc(text.format(**personal))


# slot → the stand-in the noise cannot touch (no capitals, no vowel before the brace, no lexicon word)
_PERSONAL_SLOTS = {"phone": "ph_", "addr": "ad_", "addr_bn": "ab_", "name": "nm_"}


def _persona(rng: random.Random, shape: str) -> dict[str, Any]:
    persona: dict[str, Any] = {"name": rng.choice(PERSONA_NAMES), "shop_name": rng.choice(SHOPS)}
    hon = rng.choice(HONORIFICS)
    if hon:
        persona["honorific"] = hon
    if shape == "persona_only" and rng.random() < 0.5:
        persona["tone"] = rng.choice(("friendly", "formal"))
    return persona


def _labels(intent: str, w: World, message: str, shape: str) -> dict[str, Any]:
    """The understanding target (scorecard format). The phone is the deterministic extractor's (precision ≥ 0.99,
    ai.md §6.2) and never a model label; the other entities are those the message actually carries."""
    text = bn_digits_to_ascii(message).lower()
    entities: dict[str, Any] = {
        "product_codes": [],
        "quantity": None,
        "size": None,
        "color": None,
        "district": None,
    }
    if w.code.lower() in text:
        entities["product_codes"] = [w.code.upper()]
    if w.area[2].lower() in text or w.area[3] in message:
        entities["district"] = w.area[2]
    if w.size and re.search(rf"(?<![\w]){re.escape(w.size.lower())}(?![\w])", text) and "size" in text:
        entities["size"] = w.size
    if w.color and any(nfc(f).lower() in text for f in _COLOR_FORMS.get(w.color, [w.color])):
        entities["color"] = w.color
    if any(q in text for q in (_QTY["en"][w.qty], _QTY["bl"][w.qty])) or _QTY["bn"][w.qty] in message:
        entities["quantity"] = w.qty
    return {"intent": intent, "entities": entities}


# ================================================================================ the rows =====
def text_key(text: str) -> str:
    """The text compared for deduplication: normalised (Banglish spellings canonical, lower case, NFC), digits and
    punctuation removed, whitespace squashed. "apu lal jamdani ta koto?" and "Apu laal jamdani ta kto" are one text."""
    norm = normalize(bn_digits_to_ascii(text)).normalized
    norm = re.sub(r"\d+", " ", norm)
    norm = re.sub(r"[^\wঀ-৿]+", " ", norm)
    return re.sub(r"\s+", " ", norm).strip()


def _texts_of(row: dict[str, Any]) -> Iterator[str]:
    for key in ("text", "message"):
        value = row.get(key)
        if isinstance(value, str) and value.strip():
            yield value


def held_out(data_dir: Path = DATA_DIR) -> tuple[set[str], dict[str, str]]:
    """(the text keys of every evaluation set, {set: SHA-256}) — what no training row may repeat."""
    keys: set[str] = set()
    hashes: dict[str, str] = {}
    for name in HELD_OUT_SETS:
        path = data_dir / name
        raw = path.read_bytes()
        hashes[name] = hashlib.sha256(raw).hexdigest()
        for line in raw.decode("utf-8").splitlines():
            if line.strip():
                keys.update(text_key(t) for t in _texts_of(json.loads(line)))
    keys.discard("")
    return keys, hashes


def _row_key(row: dict[str, Any]) -> str:
    facts = json.dumps(row["facts"], ensure_ascii=False, sort_keys=True)
    return hashlib.sha256(f"{row['language']}\0{text_key(row['message'])}\0{facts}".encode()).hexdigest()


@dataclass
class Generated:
    rows: list[dict[str, Any]]
    dropped: Counter[str] = field(default_factory=Counter)
    held_out_sets: dict[str, str] = field(default_factory=dict)


def _one(intent: str, language: str, rng: random.Random) -> tuple[dict[str, Any] | None, str]:
    shape = rng.choice(SHAPES[intent])
    w = _draw_world(rng)
    facts = _facts(shape, w, rng)
    persona = _persona(rng, shape)
    message = _message(intent, language, w, rng, persona)
    if intent == "provide_address":
        # the facts carry what the customer wrote, so the mask finds it in the message (bn / mixed: Bengali script)
        facts["customer_name"] = w.customer
        facts["address"] = w.address_bn if language in ("bn", "mixed") else w.address_en
    if intent == "provide_phone":
        facts.setdefault("phone", w.phone)
    detected = detect_language(normalize(message)).language
    if detected != language:
        return None, "language_detected"
    draft = template_reply(intent, language, facts, persona, message)
    if check_grounding(draft, facts, persona).violations or not language_matches(draft, language):
        return None, "template_guardrail"
    masked_facts, masked_message, masked_draft, _ = mask_personal_data(facts, message, draft)
    row = {
        "intent": intent,
        "language": language,
        "shape": shape,
        "persona": persona,
        "facts": masked_facts,
        "message": masked_message,
        "draft": masked_draft,
        "label": _labels(intent, w, message, shape),
    }
    if pii_problems(row):
        return None, "pii"
    return row, ""


def generate(
    rows: int = DEFAULT_ROWS, seed: int = 7, *, data_dir: Path = DATA_DIR, max_attempts: int | None = None
) -> Generated:
    """``rows`` synthetic rows, balanced over intent × language (round robin), deterministic for ``seed``."""
    if not 1 <= rows <= MAX_ROWS:
        raise ValueError(f"rows must be in [1, {MAX_ROWS}]")
    rng = random.Random(seed)
    keys, hashes = held_out(data_dir)
    cells = [(i, lang) for i in INTENTS for lang in LANGUAGES]
    out = Generated([], held_out_sets=hashes)
    seen: set[str] = set()
    attempts, limit = 0, max_attempts or rows * 40
    exhausted: set[tuple[str, str]] = set()
    misses: Counter[tuple[str, str]] = Counter()
    per_message: Counter[str] = Counter()
    while len(out.rows) < rows and attempts < limit and len(exhausted) < len(cells):
        cell = cells[attempts % len(cells)]
        attempts += 1
        if cell in exhausted:
            continue
        row, why = _one(*cell, rng)
        if row is not None:
            if text_key(row["message"]) in keys:
                row, why = None, "held_out"
            elif _row_key(row) in seen:
                row, why = None, "duplicate"
            elif per_message[text_key(row["message"])] >= MAX_PER_MESSAGE:
                row, why = None, "repetitive"
        if row is None:
            out.dropped[why] += 1
            misses[cell] += 1
            if misses[cell] > 400:  # this cell has nothing new left to say: the others fill the corpus
                exhausted.add(cell)
            continue
        misses[cell] = 0
        seen.add(_row_key(row))
        per_message[text_key(row["message"])] += 1
        row = {"id": f"syn-{seed}-{len(out.rows) + 1:06d}", **row}
        out.rows.append(row)
    return out


# ============================================================================= the checks =====
_DIGIT_RUN_RE = re.compile(r"\d[\d\s-]{9,}\d")
_PLACEHOLDER_RE = re.compile(r"\[[A-Z_]+\]")


def pii_problems(row: dict[str, Any]) -> list[str]:
    """Personal data left in a row (empty: none): a Bangladeshi phone number, a long digit run, a made-up customer's
    name, a placeholder the brain does not use, or an exact address outside a placeholder."""
    problems = []
    blob = json.dumps({k: row.get(k) for k in ("facts", "message", "draft", "target")}, ensure_ascii=False)
    ascii_blob = bn_digits_to_ascii(blob)
    if _PHONE_RE.search(ascii_blob):
        problems.append("phone_number")
    elif _DIGIT_RUN_RE.search(ascii_blob):
        problems.append("long_digit_run")
    low = blob.lower()
    if any(name.lower() in low for name in CUSTOMER_NAMES):
        problems.append("customer_name")
    unknown = {p for p in _PLACEHOLDER_RE.findall(blob) if p not in PLACEHOLDERS}
    if unknown:
        problems.append(f"unknown_placeholder:{','.join(sorted(unknown))}")
    if re.search(r"(?i)\b(?:house|road)\s+\d+|বাসা\s*[০-৯\d]|রোড\s*[০-৯\d]", blob):
        problems.append("address")
    return problems


def _blank_mask(*texts: str) -> PersonalDataMask:
    """A mask whose placeholders stand for nothing: a masked corpus has no values to put back, so the checks run on the
    text without the personal parts (an unknown placeholder still fails as unresolved)."""
    mask = PersonalDataMask()
    for text in texts:
        for tok in _PLACEHOLDER_RE.findall(text):
            if tok in PLACEHOLDERS:
                mask.restore[tok] = ""
    return mask


def vet_target(row: dict[str, Any], target: str) -> list[str]:
    """What production's checks find in ``target`` as the reply to ``row`` (empty: a customer could read it)."""
    facts_text = json.dumps(row.get("facts") or {}, ensure_ascii=False)
    mask = _blank_mask(row.get("draft") or "", facts_text, row.get("message") or "", target)
    draft = mask.unmask(row["draft"]) if row.get("draft") else None
    _, violations = vet_model_text(
        target,
        facts=row.get("facts") or {},
        persona=row.get("persona") or {},
        mask=mask,
        draft=draft,
        language=row["language"],
        message=None,  # the draft prompt never shows the model the customer's message
    )
    return violations


REQUIRED = ("id", "intent", "language", "facts", "persona", "message")
CORPUS_FIELDS = ("target", "author", "reviewer", "reviewed_on")


def check_rows(
    rows: Iterable[dict[str, Any]], *, corpus: bool = False, data_dir: Path = DATA_DIR
) -> tuple[list[str], int]:
    """(problems, rows checked) for a synthetic file or the team corpus (``corpus``: a reviewed ``target`` per row)."""
    keys, _ = held_out(data_dir)
    problems: list[str] = []
    seen: dict[str, str] = {}
    n = 0
    for row in rows:
        n += 1
        rid = str(row.get("id") or f"row {n}")
        missing = [
            k
            for k in (*REQUIRED, *(CORPUS_FIELDS if corpus else ("draft",)))
            if not row.get(k) and k != "facts"
        ]
        if missing:
            problems.append(f"{rid}: missing {', '.join(missing)}")
            continue
        if row["intent"] not in SHAPES or row["language"] not in LANGUAGES:
            problems.append(f"{rid}: intent {row['intent']!r} / language {row['language']!r} unknown")
            continue
        problems += [f"{rid}: personal data ({p})" for p in pii_problems(row)]
        if text_key(row["message"]) in keys:
            problems.append(f"{rid}: the message is in an evaluation set (tests/data): never train on it")
        key = _row_key(row)
        if key in seen:
            problems.append(f"{rid}: duplicate of {seen[key]}")
        seen.setdefault(key, rid)
        if (
            row.get("draft")
            and check_grounding(
                _blank_mask(row["draft"]).unmask(row["draft"]), row["facts"], row["persona"]
            ).violations
        ):
            problems.append(f"{rid}: the draft fails the facts guardrail")
        target = row.get("target")
        if target:
            problems += [f"{rid}: target {v}" for v in vet_target(row, target)]
        if corpus:
            if str(row["author"]).strip().lower() == str(row["reviewer"]).strip().lower():
                problems.append(
                    f"{rid}: the reviewer is the author (a second Bangla speaker reviews each dialogue)"
                )
            try:
                date.fromisoformat(str(row["reviewed_on"]))
            except ValueError:
                problems.append(f"{rid}: reviewed_on {row['reviewed_on']!r} is not YYYY-MM-DD")
    return problems, n


# ============================================================================== the files =====
def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def manifest_path(data: Path) -> Path:
    return data.with_name(data.name.removesuffix(".jsonl") + ".manifest.json")


def write_jsonl(rows: Iterable[dict[str, Any]], path: Path) -> int:
    path.parent.mkdir(parents=True, exist_ok=True)
    n = 0
    with path.open("w", encoding="utf-8", newline="\n") as f:
        for row in rows:
            f.write(json.dumps(row, ensure_ascii=False, sort_keys=True) + "\n")
            n += 1
    return n


def read_jsonl(path: Path) -> list[dict[str, Any]]:
    return [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines() if line.strip()]


def build_manifest(
    gen: Generated, data: Path, *, seed: int, requested: int, kind: str = "synth"
) -> dict[str, Any]:
    counts: dict[str, Counter[str]] = {"intent": Counter(), "language": Counter(), "shape": Counter()}
    for row in gen.rows:
        for k in counts:
            counts[k][row[k]] += 1
    return {
        "format": GENERATOR,
        "kind": kind,
        "generator_version": GENERATOR_VERSION,
        "brain_version": __version__,
        "seed": seed,
        "rows_requested": requested,
        "rows": len(gen.rows),
        "counts": {k: dict(sorted(v.items())) for k, v in counts.items()},
        "dropped": dict(sorted(gen.dropped.items())),
        "held_out_sets": gen.held_out_sets,
        "lexicons": lexicon_sizes(),
        "personal_data": "none by construction: made-up customers, masked to placeholders before writing",
        "bytes": data.stat().st_size,
        "sha256": sha256_file(data),
    }


def manifest_problems(data: Path, manifest: dict[str, Any]) -> list[str]:
    problems = []
    if manifest.get("format") != GENERATOR:
        problems.append(f"the manifest's format is {manifest.get('format')!r}, want {GENERATOR}")
    if manifest.get("sha256") != sha256_file(data):
        problems.append("the data file's SHA-256 is not the manifest's (changed after it was written)")
    _, hashes = held_out()
    stale = sorted(k for k, v in (manifest.get("held_out_sets") or {}).items() if hashes.get(k) != v)
    if stale or not manifest.get("held_out_sets"):
        problems.append(
            f"the evaluation sets changed since it was made ({', '.join(stale) or 'none recorded'}): regenerate"
        )
    return problems


# ============================================================================= distillation =====
@dataclass
class Teacher:
    """The distillation teacher (CF-06, D-1685): an open-weight model Owletly runs itself. Its server is on loopback, a
    private address or a private network name, or a training host the operator names (``hosts``, ``--teacher-host``);
    never an API vendor's or a hosted-inference service's. ``model`` is the Hugging Face id of the weights it loads,
    listed in :data:`TEACHER_MODELS` with the licence the team checked."""

    url: str
    model: str
    licence: str
    hosts: tuple[str, ...] = ()  # training hosts Owletly runs, named explicitly (a rented GPU's public name)

    def problems(self) -> list[str]:
        out = []
        host = (urlsplit(self.url).hostname or "").lower().rstrip(".")
        if not host:
            out.append(f"teacher URL {self.url!r} has no host")
        elif hosted_inference(host):
            out.append(
                f"{host} is an API provider or a hosted inference service: the teacher must be an open-weight model "
                "Owletly runs itself (CF-06, D-1685)"
            )
        elif not self_run_host(host, self.hosts):
            out.append(
                f"{host} is not a host Owletly runs: the teacher must be on loopback, a private address or network "
                "name, or a training host named with --teacher-host, never a hosted inference API (CF-06, D-1685)"
            )
        if self.licence not in TEACHER_LICENCES:
            out.append(
                f"teacher licence {self.licence!r} is not one of {', '.join(TEACHER_LICENCES)} (CF-06)"
            )
        checked = teacher_licence(self.model)
        if checked is None:
            out.append(
                f"teacher model {self.model!r} is not in synth.TEACHER_MODELS (the Hugging Face id of the weights; "
                "add its family with the licence on its model card)"
            )
        elif checked != self.licence:
            out.append(
                f"teacher licence {self.licence!r} is not {self.model}'s ({checked}, synth.TEACHER_MODELS)"
            )
        return out


def teacher_licence(model: str) -> str | None:
    """The checked licence of an open-weight teacher (:data:`TEACHER_MODELS`), None when it is not listed."""
    low = model.strip().lower()
    if low in TEACHER_MODEL_IDS:
        return TEACHER_MODEL_IDS[low]
    for prefix, licence in TEACHER_MODELS.items():
        if low.startswith(prefix):
            return licence
    return None


def self_run_host(host: str, named: tuple[str, ...]) -> bool:
    """Whether ``host`` is one Owletly runs: named in ``named``, loopback / private / link-local, or a private network
    name (one label, or a :data:`PRIVATE_SUFFIXES` suffix). The teacher's server here; the speech servers in config."""
    if host in {h.strip().lower().rstrip(".") for h in named if h.strip()}:
        return True
    try:
        ip = ipaddress.ip_address(host)
    except ValueError:
        # the resolver reads one number or 0x-hex (134744072, 0x08080808) and dotted octal as an IPv4 address: such a
        # host is an address, never a compose service name (review 2026-12-25)
        try:
            ip = ipaddress.IPv4Address(socket.inet_aton(host))
        except OSError:
            return "." not in host or host.endswith(PRIVATE_SUFFIXES)
    # 0.0.0.0 and :: are "any address", not a host (0.0.0.0/8 counts as private to ipaddress)
    return not ip.is_unspecified and (ip.is_loopback or ip.is_private or ip.is_link_local)


async def distil(
    rows: list[dict[str, Any]], teacher: Teacher, *, provider: Any | None = None, concurrency: int = 4
) -> tuple[list[dict[str, Any]], Counter[str]]:
    """Each row's draft paraphrased by ``teacher`` under the production draft prompt; a paraphrase is kept only when
    production's checks pass it (:func:`vet_target`). ``provider`` replaces the HTTP client (tests)."""
    if problems := teacher.problems():
        raise ValueError("; ".join(problems))
    from .config import BackendSpec
    from .providers.llm import LLMError
    from .providers.openai_compat import OpenAICompatProvider

    llm = provider or OpenAICompatProvider(
        BackendSpec(
            id="selfhosted",
            kind="openai",
            base_url=teacher.url,
            model=teacher.model,
            timeout_s=60.0,
            max_tokens=320,
        )
    )
    sem = asyncio.Semaphore(max(1, concurrency))
    outcome: Counter[str] = Counter()

    async def one(row: dict[str, Any]) -> dict[str, Any] | None:
        user = build_user_prompt(
            row["intent"],
            row["language"],
            row["facts"],
            row["persona"],
            row["message"],
            row["draft"],
            prompt="draft",
        )
        async with sem:
            try:
                result = await llm.generate(system=system_prompt("draft"), user=user)
            except LLMError as exc:
                outcome[f"error:{exc.reason}"] += 1
                return None
        text = re.sub(r"[ \t]+", " ", result.text).strip()
        violations = vet_target(row, text)
        if not violations:
            leftover = pii_problems({**row, "target": text})
            violations = [f"pii:{p}" for p in leftover]
        if violations:
            for v in violations:
                outcome[f"rejected:{v.split(':', 1)[0]}"] += 1
            return None
        outcome["accepted"] += 1
        return {**row, "target": text, "teacher": {"model": teacher.model, "licence": teacher.licence}}

    try:
        done = await asyncio.gather(*(one(r) for r in rows))
    finally:
        closer = getattr(llm, "aclose", None)
        if closer is not None and provider is None:
            await closer()
    return [r for r in done if r is not None], outcome


# ======================================================================================= CLI =====
def _cmd_generate(args: argparse.Namespace) -> int:
    out = Path(args.out)
    gen = generate(args.rows, args.seed)
    write_jsonl(gen.rows, out)
    manifest = build_manifest(gen, out, seed=args.seed, requested=args.rows)
    manifest_path(out).write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    sys.stdout.write(
        f"{out}: {manifest['rows']} rows (seed {args.seed}), dropped {manifest['dropped']}, sha256 {manifest['sha256']}\n"
    )
    if manifest["rows"] < args.rows:
        sys.stderr.write(f"only {manifest['rows']} of {args.rows} distinct rows could be made\n")
        return 1
    return 0


def _cmd_check(args: argparse.Namespace) -> int:
    data = Path(args.file)
    rows = read_jsonl(data)
    problems, n = check_rows(rows, corpus=args.corpus)
    mpath = manifest_path(data)
    if not args.corpus:
        if mpath.is_file():
            problems += manifest_problems(data, json.loads(mpath.read_text(encoding="utf-8")))
        else:
            problems.append(f"no manifest {mpath.name} beside the data")
    for p in problems[:200]:
        sys.stdout.write(f"FAIL  {p}\n")
    sys.stdout.write(f"{data}: {n} rows, {len(problems)} problem(s)\n")
    return 1 if problems else 0


def _cmd_distil(args: argparse.Namespace) -> int:
    src, out = Path(args.file), Path(args.out)
    teacher = Teacher(args.teacher_url, args.teacher_model, args.teacher_licence, tuple(args.teacher_host))
    if problems := teacher.problems():
        sys.stderr.write("; ".join(problems) + "\n")
        return 2
    rows = read_jsonl(src)
    if args.limit:
        rows = rows[: args.limit]
    kept, outcome = asyncio.run(distil(rows, teacher, concurrency=args.concurrency))
    write_jsonl(kept, out)
    rng = random.Random(args.seed)
    sample = rng.sample(kept, min(args.sample, len(kept))) if kept else []
    write_jsonl(sample, out.with_name(out.name.removesuffix(".jsonl") + ".sample.jsonl"))
    gen = Generated(kept, Counter({k: v for k, v in outcome.items() if k != "accepted"}), held_out()[1])
    manifest = build_manifest(gen, out, seed=args.seed, requested=len(rows), kind="distilled")
    manifest["source_sha256"] = sha256_file(src)
    manifest["teacher"] = {
        "model": teacher.model,
        "licence": teacher.licence,
        "host": urlsplit(teacher.url).hostname,
    }
    manifest["review_sample"] = len(sample)
    manifest_path(out).write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    sys.stdout.write(f"{out}: {len(kept)} of {len(rows)} paraphrases kept; {dict(outcome)}\n")
    return 0


def main(argv: list[str] | None = None) -> int:
    p = argparse.ArgumentParser(description="the synthetic training corpus (kb/runbooks/ai-models.md §8.3)")
    sub = p.add_subparsers(dest="cmd", required=True)
    g = sub.add_parser("generate", help="make the synthetic rows and their manifest")
    g.add_argument("--seed", type=int, default=7)
    g.add_argument("--rows", type=int, default=DEFAULT_ROWS)
    g.add_argument("--out", default="out/synth/synth.jsonl")
    c = sub.add_parser("check", help="check a synthetic file (and its manifest) or the team corpus")
    c.add_argument("file")
    c.add_argument("--corpus", action="store_true", help="the team-written corpus: target, author, reviewer")
    d = sub.add_parser("distil", help="paraphrase the drafts with a self-hosted open-weight teacher")
    d.add_argument("file")
    d.add_argument("--teacher-url", required=True)
    d.add_argument("--teacher-model", required=True)
    d.add_argument("--teacher-licence", required=True)
    d.add_argument(
        "--teacher-host",
        action="append",
        default=[],
        help="a public host name of a training machine Owletly rents and runs the teacher on (repeatable): the "
        "operator's word that it is Owletly's; an API vendor or hosted inference service is refused all the same",
    )
    d.add_argument("--out", required=True)
    d.add_argument("--limit", type=int, default=None)
    d.add_argument("--concurrency", type=int, default=4)
    d.add_argument(
        "--sample", type=int, default=300, help="rows set aside for the team's review (§8.3 step 2)"
    )
    d.add_argument("--seed", type=int, default=7)
    args = p.parse_args(argv)
    if args.cmd == "generate":
        if not 1 <= args.rows <= MAX_ROWS:
            p.error(f"--rows must be in [1, {MAX_ROWS}]")
        return _cmd_generate(args)
    if args.cmd == "check":
        return _cmd_check(args)
    return _cmd_distil(args)


if __name__ == "__main__":
    raise SystemExit(main())
