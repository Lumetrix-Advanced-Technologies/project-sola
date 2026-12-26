"""The made-up world of :mod:`owletly_brain.synth`: the catalogue, shops and customers, the fact shapes per intent and
the phrase bank the synthetic messages are drawn from (nothing here names a real shop or person).
"""

from __future__ import annotations

import random
import re
from dataclasses import dataclass
from typing import Any

from .entities import _COLORS
from .lexicon import SPELLING_VARIANTS
from .normalize import ascii_digits_to_bn, bn_digits_to_ascii, nfc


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
