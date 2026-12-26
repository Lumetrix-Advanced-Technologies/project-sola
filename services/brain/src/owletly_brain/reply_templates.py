"""Template replies, the template path of :mod:`owletly_brain.reply` (always available, offline).

Per intent and language (``bn`` / ``en`` / ``banglish``; ``mixed`` replies in Bengali script), assembled only from the
facts given (the facts schema is in reply.py's docstring): missing facts give a "let me check" / "please share the
product code" reply, never a guess.
"""

from __future__ import annotations

import re
from typing import Any

from .normalize import ascii_digits_to_bn, nfc
from .reply_facts import (
    _CONFIRMED_STATUSES,
    _MISSING_TEXT,
    _STATUS_TEXT,
    DEFAULT_MISSING,
    FactView,
    _join,
    _s,
)

REPLY_LANGUAGES = ("bn", "en", "banglish")


def reply_language(language: str) -> str:
    """``mixed`` (Bengali script + English words) customers read Bengali script — reply in ``bn``."""
    return language if language in REPLY_LANGUAGES else "bn"


# ================================================================================= templates ====
_SALAM_RE = re.compile(nfc(r"salam|assalam|asalam|aslam|সালাম|আসসালাম|আস্সালাম"), re.IGNORECASE)
_NOMOSKAR_RE = re.compile(nfc(r"nomoskar|namaskar|nomosker|নমস্কার"), re.IGNORECASE)
_THANKS_RE = re.compile(nfc(r"thank|thnx|thx|tnx|dhonnobad|dhonyobad|shukriya|ধন্যবাদ|শুকরিয়া"), re.IGNORECASE)
_HOW_RE = re.compile(nfc(r"kemon\s+ach|how\s+are\s+you|ki\s+khobor|কেমন\s+আছ|কি\s+খবর"), re.IGNORECASE)
_BYE_RE = re.compile(
    nfc(r"bye|allah\s+hafez|khoda\s+hafez|good\s*night|আল্লাহ\s+হাফেজ|খোদা\s+হাফেজ"), re.IGNORECASE
)


def _greeting_word(message: str, lang: str) -> str:
    if _SALAM_RE.search(message):
        return {"en": "Wa alaikum assalam", "bn": "ওয়ালাইকুম আসসালাম", "banglish": "Walaikum assalam"}[lang]
    if _NOMOSKAR_RE.search(message):
        return {"en": "Namaskar", "bn": "নমস্কার", "banglish": "Nomoskar"}[lang]
    return {"en": "Hello", "bn": "হ্যালো", "banglish": "Hello"}[lang]


def _addr(f: FactView, persona: dict[str, Any], lang: str) -> str:
    """How we address the customer: their name if known, else the honorific (bn/banglish)."""
    name = f.text(f.raw, "customer_name")
    return name or f.honorific(lang, persona)


def _sp(word: str) -> str:
    return f" {word}" if word else ""


def _lead(hon: str, rest: str) -> str:
    """Sentence-initial honorific: ``("apu", "product er…")`` → ``"Apu, product er…"`` (keeps name casing)."""
    if not hon:
        return rest[:1].upper() + rest[1:]
    return f"{hon[:1].upper()}{hon[1:]}, {rest}"


def _link_step(f: FactView, lang: str) -> str | None:
    """The checkout link as the next step (closer sent one: the customer orders there, not in chat)."""
    url = f.text(f.raw, "checkout_url")
    if not url:
        return None
    return {
        "en": f"Please confirm your order here: {url}",
        "bn": f"এই লিংক থেকে অর্ডারটি কনফার্ম করুন: {url}",
        "banglish": f"Ei link theke order ta confirm korun: {url}",
    }[lang]


def _next_step(f: FactView, lang: str, exclude: str | None = None) -> str:
    missing = f.missing
    if missing is None:  # infer from what the conversation already captured
        known = {
            "name": bool(f.text(f.raw, "customer_name")),
            "phone": bool(f.phone_display),
            "address": bool(f.text(f.raw, "address")),
        }
        missing = [m for m in DEFAULT_MISSING if not known[m]]
    missing = [m for m in missing if m != exclude]
    if not missing:
        # with a checkout link the order is placed on the page: never ask for an in-chat confirmation
        link = _link_step(f, lang)
        if link:
            return link
        return {
            "en": "Shall I confirm the order?",
            "bn": "অর্ডারটি কনফার্ম করে দেব?",
            "banglish": "Order ta confirm kore dibo?",
        }[lang]
    items = _join([_MISSING_TEXT[lang][m] for m in missing], lang)
    return {
        "en": f"Please also send your {items}.",
        "bn": f"এখন আপনার {items} দিন।",
        "banglish": f"Ekhon apnar {items} din.",
    }[lang]


def _greeting(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    who = _addr(f, persona, lang)
    shop = _s(persona.get("shop_name")) or f.text(f.raw, "shop_name")
    word = _greeting_word(message, lang)
    if lang == "en":
        head = f"{word}{', ' + who if who else ''}!"
        # a shop name that already ends a sentence ("Dhaka Threads Ltd.") takes no second full stop
        stop = "" if shop and shop.endswith((".", "!", "?")) else "."
        return (
            f"{head} Welcome to {shop}{stop} How can I help you today?"
            if shop
            else f"{head} How can I help you today?"
        )
    if lang == "bn":
        welcome = f" {shop}-এ আপনাকে স্বাগতম।" if shop else ""
        return f"{word}{_sp(who)}!{welcome} কীভাবে সাহায্য করতে পারি?"
    welcome = f" {shop} e apnake swagotom." if shop else ""
    return f"{word}{_sp(who)}!{welcome} Kivabe help korte pari?"


def _smalltalk(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    hon = _addr(f, persona, lang)
    if _THANKS_RE.search(message):
        return {
            "en": "You're most welcome! Let us know anytime you need anything.",
            "bn": f"আপনাকেও অনেক ধন্যবাদ{_sp(hon)}! যেকোনো প্রয়োজনে জানাবেন।",
            "banglish": f"Apnakeo onek dhonnobad{_sp(hon)}! Je kono dorkar e janaben.",
        }[lang]
    if _HOW_RE.search(message):
        return {
            "en": "I'm doing well, thank you for asking! How can I help you today?",
            "bn": "ভালো আছি, জিজ্ঞেস করার জন্য ধন্যবাদ! কীভাবে সাহায্য করতে পারি?",
            "banglish": "Valo achi, jiggesh korar jonno dhonnobad! Kivabe help korte pari?",
        }[lang]
    if _BYE_RE.search(message):
        return {
            "en": "Thank you for messaging us. Take care!",
            "bn": "আমাদের সাথে যোগাযোগ করার জন্য ধন্যবাদ। ভালো থাকবেন!",
            "banglish": "Amader sathe jogajog korar jonno dhonnobad. Valo thakben!",
        }[lang]
    return {
        "en": "Thank you so much! Let me know if you'd like to order or need any details.",
        "bn": f"অনেক ধন্যবাদ{_sp(hon)}! অর্ডার করতে চাইলে বা কোনো তথ্য লাগলে জানাবেন।",
        "banglish": f"Onek dhonnobad{_sp(hon)}! Order korte chaile ba kono info lagle janaben.",
    }[lang]


def _price_sentences(f: FactView, lang: str) -> list[str]:
    out: list[str] = []
    price = f.money(f.product, "price")
    sale = f.money(f.product, "sale_price")
    label = f.label(lang)
    if price is not None:
        if lang == "en":
            out.append(f"The price of {label or 'this item'} is {f.fmt(price, lang)}.")
        elif lang == "bn":
            out.append(f"{label + '-এর' if label else 'এই প্রোডাক্টের'} দাম {f.fmt(price, lang)}।")
        else:
            out.append(f"{label + ' er' if label else 'Ei product er'} dam {f.fmt(price, lang)}.")
    if sale is not None and (price is None or sale < price):
        regular = f" (regular {f.fmt(price, lang)})" if price is not None and lang == "en" else ""
        out.append(
            {
                "en": f"Right now it's on offer for {f.fmt(sale, lang)}{regular}.",
                "bn": f"এখন অফারে {f.fmt(sale, lang)}।",
                "banglish": f"Ekhon offer e {f.fmt(sale, lang)}.",
            }[lang]
        )
    inside = f.money(f.raw, "delivery_charge_inside_dhaka")
    outside = f.money(f.raw, "delivery_charge_outside_dhaka")
    flat = f.money(f.raw, "delivery_charge")
    if inside is not None and outside is not None:
        out.append(
            {
                "en": f"Delivery charge: {f.fmt(inside, lang)} inside Dhaka, {f.fmt(outside, lang)} outside Dhaka.",
                "bn": f"ডেলিভারি চার্জ ঢাকার ভেতরে {f.fmt(inside, lang)}, ঢাকার বাইরে {f.fmt(outside, lang)}।",
                "banglish": f"Delivery charge Dhakar vitore {f.fmt(inside, lang)}, Dhakar baire {f.fmt(outside, lang)}.",
            }[lang]
        )
    elif flat is not None:
        out.append(
            {
                "en": f"Delivery charge: {f.fmt(flat, lang)}.",
                "bn": f"ডেলিভারি চার্জ {f.fmt(flat, lang)}।",
                "banglish": f"Delivery charge {f.fmt(flat, lang)}.",
            }[lang]
        )
    elif inside is not None:
        out.append(
            {
                "en": f"Delivery charge inside Dhaka: {f.fmt(inside, lang)}.",
                "bn": f"ঢাকার ভেতরে ডেলিভারি চার্জ {f.fmt(inside, lang)}।",
                "banglish": f"Dhakar vitore delivery charge {f.fmt(inside, lang)}.",
            }[lang]
        )
    elif outside is not None:
        out.append(
            {
                "en": f"Delivery charge outside Dhaka: {f.fmt(outside, lang)}.",
                "bn": f"ঢাকার বাইরে ডেলিভারি চার্জ {f.fmt(outside, lang)}।",
                "banglish": f"Dhakar baire delivery charge {f.fmt(outside, lang)}.",
            }[lang]
        )
    return out


def _ask_for_product(lang: str, hon: str) -> str:
    return {
        "en": "Please share the product code or a screenshot of the post, and I'll send you the details right away.",
        "bn": f"প্রোডাক্টের কোড বা পোস্টের স্ক্রিনশট দিলে এখনই বিস্তারিত জানিয়ে দিচ্ছি{_sp(hon)}।",
        "banglish": _lead(hon, "product er code ba post er screenshot dile ekhoni details janiye dicchi."),
    }[lang]


def _product_inquiry(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    hon = _addr(f, persona, lang)
    label = f.label(lang)
    end = "।" if lang == "bn" else "."
    desc = f.text(f.product, "description")
    material = f.text(f.product, "material", "fabric")
    sizes = f.str_list("sizes")
    colors = f.colors(lang)
    price = f.money(f.product, "price")
    sale = f.money(f.product, "sale_price")
    details: list[str] = []
    if material:
        details.append({"en": "material: ", "bn": "কাপড়: ", "banglish": "kapor: "}[lang] + material)
    if sizes:
        details.append({"en": "sizes: ", "bn": "সাইজ: ", "banglish": "size: "}[lang] + ", ".join(sizes))
    if colors:
        details.append({"en": "colours: ", "bn": "কালার: ", "banglish": "color: "}[lang] + ", ".join(colors))
    shown = sale if sale is not None and (price is None or sale < price) else price
    if shown is not None:
        details.append({"en": "price: ", "bn": "দাম: ", "banglish": "dam: "}[lang] + f.fmt(shown, lang))
    if not desc and not details:
        return _ask_for_product(lang, hon)
    parts: list[str] = []
    if desc:
        parts.append(f"{label}: {desc}{end}" if label else f"{desc}{end}")
    elif label:
        parts.append(
            {
                "en": f"Here are the details of {label}.",
                "bn": f"{label}-এর বিস্তারিত:",
                "banglish": f"{label} er details:",
            }[lang]
        )
    if details:
        body = "; ".join(details)
        parts.append(body[:1].upper() + body[1:] + end)
    parts.append(
        {
            "en": "Would you like to order?",
            "bn": "অর্ডার করতে চাইলে জানাবেন।",
            "banglish": f"Order korte chaile janaben{_sp(hon)}.",
        }[lang]
    )
    return " ".join(parts)


def _price_inquiry(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    hon = _addr(f, persona, lang)
    parts = _price_sentences(f, lang)
    if not parts:
        return {
            "en": "Please share the product code or a screenshot of the post, and I'll confirm the exact price right away.",
            "bn": f"প্রোডাক্টের কোড বা স্ক্রিনশট দিলে এখনই সঠিক দাম জানিয়ে দিচ্ছি{_sp(hon)}।",
            "banglish": _lead(hon, "product er code ba screenshot dile ekhoni exact dam janiye dicchi."),
        }[lang]
    if f.money(f.product, "price") is not None or f.money(f.product, "sale_price") is not None:
        parts.append(
            {"en": "Would you like to order?", "bn": "অর্ডার করবেন?", "banglish": "Order korben?"}[lang]
        )
    return " ".join(parts)


def _availability(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    hon = _addr(f, persona, lang)
    label = f.label(lang)
    stock, qty = f.in_stock, f.stock_qty
    if stock is True:
        few = qty is not None and qty <= 5
        if lang == "en":
            text = f"Yes, {label or 'it'} is in stock" + (f" (only {qty} left)" if few else "") + "."
        elif lang == "bn":
            text = (
                f"জি{_sp(hon)}, {label or 'এটি'} স্টকে আছে"
                + (f" (মাত্র {ascii_digits_to_bn(str(qty))}টি বাকি)" if few else "")
                + "।"
            )
        else:
            text = (
                f"Ji{_sp(hon)}, {label or 'eta'} stock e ache"
                + (f" (matro {qty} ta baki)" if few else "")
                + "."
            )
        sizes, colors = f.str_list("sizes"), f.colors(lang)
        if sizes:
            text += (
                {"en": " Sizes: ", "bn": " সাইজ: ", "banglish": " Size: "}[lang]
                + ", ".join(sizes)
                + ("।" if lang == "bn" else ".")
            )
        if colors:
            text += (
                {"en": " Colours: ", "bn": " কালার: ", "banglish": " Color: "}[lang]
                + ", ".join(colors)
                + ("।" if lang == "bn" else ".")
            )
        return (
            text
            + {"en": " Would you like to order?", "bn": " অর্ডার করবেন?", "banglish": " Order korben?"}[lang]
        )
    if stock is False:
        restock = f.text(f.product, "restock_date")
        text = {
            "en": f"Sorry, {label or 'this item'} is out of stock right now.",
            "bn": f"দুঃখিত{_sp(hon)}, {label or 'এটি'} এই মুহূর্তে স্টকে নেই।",
            "banglish": f"Sorry{_sp(hon)}, {label or 'eta'} ekhon stock e nai.",
        }[lang]
        if restock:
            text += {
                "en": f" It's expected back on {restock}.",
                "bn": f" {restock} নাগাদ আবার আসার কথা।",
                "banglish": f" {restock} nagad abar ashar kotha.",
            }[lang]
        return (
            text
            + {
                "en": " Would you like me to suggest something similar?",
                "bn": " কাছাকাছি অন্য কিছু দেখাব?",
                "banglish": " Kachakachi onno kichu dekhabo?",
            }[lang]
        )
    if not label:
        return _ask_for_product(lang, hon)
    return {
        "en": f"Let me check the stock for {label} and get back to you in a moment.",
        "bn": f"{label}-এর স্টক চেক করে এখনই জানাচ্ছি{_sp(hon)}।",
        "banglish": f"{label} er stock check kore ekhoni janacchi{_sp(hon)}.",
    }[lang]


def _order_summary(f: FactView, lang: str) -> str:
    items = f.order.get("items")
    lines: list[str] = []
    if isinstance(items, list):
        for it in items:
            if not isinstance(it, dict):
                continue
            name = _s(it.get("name")) or _s(it.get("product_name"))
            if not name:
                continue
            qty = it.get("quantity")
            variant = ", ".join(v for v in (_s(it.get("size")), _s(it.get("color"))) if v)
            q = ""
            if isinstance(qty, int) and not isinstance(qty, bool):
                q = (
                    f"{ascii_digits_to_bn(str(qty))}টি "
                    if lang == "bn"
                    else f"{qty} × "
                    if lang == "en"
                    else f"{qty} ta "
                )
            lines.append(f"{q}{name}" + (f" ({variant})" if variant else ""))
    total = f.money(f.order, "total")
    if not lines and total is None:
        return ""
    head = {"en": "Order summary: ", "bn": "অর্ডার: ", "banglish": "Order: "}[lang]
    text = head + _join(lines, lang) if lines else ""
    if total is not None:
        tot = {
            "en": f"total {f.fmt(total, lang)}",
            "bn": f"মোট {f.fmt(total, lang)}",
            "banglish": f"total {f.fmt(total, lang)}",
        }[lang]
        text = f"{text} — {tot}" if text else tot[0].upper() + tot[1:] if lang != "bn" else tot
    return text + ("।" if lang == "bn" else ".")


def _order_intent(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    who = _addr(f, persona, lang)
    head = {
        "en": f"Great choice{', ' + who if who else ''}!",
        "bn": f"চমৎকার পছন্দ{_sp(who)}!",
        "banglish": f"Darun choice{_sp(who)}!",
    }[lang]
    parts = [head]
    summary = _order_summary(f, lang)
    if summary:
        parts.append(summary)
    missing = f.missing if f.missing is not None else list(DEFAULT_MISSING)
    if missing:
        items = _join([_MISSING_TEXT[lang][m] for m in missing], lang)
        parts.append(
            {
                "en": f"To place your order, please send your {items}.",
                "bn": f"অর্ডারটি করতে অনুগ্রহ করে আপনার {items} পাঠান।",
                "banglish": f"Order ta korte apnar {items} diye din please.",
            }[lang]
        )
        url = f.text(f.raw, "checkout_url")
        if url:
            parts.append(
                {
                    "en": f"You can also order here: {url}",
                    "bn": f"চাইলে এই লিংক থেকেও অর্ডার করতে পারেন: {url}",
                    "banglish": f"Chaile ei link theke o order korte paren: {url}",
                }[lang]
            )
    else:
        parts.append(_next_step(f, lang))  # the checkout link when closer sent one
    return " ".join(parts)


def _provide_phone(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    phone = f.phone_display
    shown = f" ({phone})" if phone else ""
    head = {
        "en": f"Thank you, we've noted your number{shown}.",
        "bn": f"ধন্যবাদ, আপনার নম্বর{shown} নোট করে নিয়েছি।",
        "banglish": f"Dhonnobad, apnar number{shown} note kore nilam.",
    }[lang]
    return f"{head} {_next_step(f, lang, exclude='phone')}"


def _provide_address(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    address = f.text(f.raw, "address")
    shown = f" ({address})" if address else ""
    parts = [
        {
            "en": f"Thank you, we've noted your address{shown}.",
            "bn": f"ধন্যবাদ, আপনার ঠিকানা{shown} নোট করে নিয়েছি।",
            "banglish": f"Dhonnobad, apnar address{shown} note kore nilam.",
        }[lang]
    ]
    flat = f.money(f.raw, "delivery_charge")
    if flat is not None:
        parts.append(
            {
                "en": f"Delivery charge: {f.fmt(flat, lang)}.",
                "bn": f"ডেলিভারি চার্জ {f.fmt(flat, lang)}।",
                "banglish": f"Delivery charge {f.fmt(flat, lang)}.",
            }[lang]
        )
    parts.append(_next_step(f, lang, exclude="address"))
    return " ".join(parts)


def _num(f: FactView, lang: str) -> str:
    n = f.order_number
    return f" {n}" if n else ""


def _confirm_order(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    status = f.status
    if f.order_number and status not in (None, "draft", "cancelled", "canceled"):
        total = f.money(f.order, "total")
        cod = (f.text(f.order, "payment_method") or "").lower() in ("cod", "cash_on_delivery")
        tot = ""
        if total is not None:
            tot = {
                "en": f", total {f.fmt(total, lang)}" + (" (cash on delivery)" if cod else ""),
                "bn": f", মোট {f.fmt(total, lang)}" + (" (ক্যাশ অন ডেলিভারি)" if cod else ""),
                "banglish": f", total {f.fmt(total, lang)}" + (" (cash on delivery)" if cod else ""),
            }[lang]
        num = _num(f, lang)
        if status in _CONFIRMED_STATUSES:
            return {
                "en": f"Your order{num} is confirmed{tot}. We'll let you know as soon as it ships. Thank you!",
                "bn": f"আপনার অর্ডার{num} কনফার্ম হয়েছে{tot}। পাঠানোর সাথে সাথে জানিয়ে দেব। ধন্যবাদ!",
                "banglish": f"Apnar order{num} confirm hoyeche{tot}. Pathanor sathe sathe janiye dibo. Dhonnobad!",
            }[lang]
        # not confirmed yet (BUG-0821): received, and what happens before it is
        if status == "pending_verification":
            return {
                "en": f"We've received your order{num}{tot}. We'll confirm it after a quick check and let you know. Thank you!",
                "bn": f"আপনার অর্ডার{num} পেয়েছি{tot}। ছোট একটি যাচাইয়ের পর কনফার্ম করে জানিয়ে দেব। ধন্যবাদ!",
                "banglish": f"Apnar order{num} peyechi{tot}. Chhoto ekta check er por confirm kore janiye dibo. Dhonnobad!",
            }[lang]
        state = _STATUS_TEXT[lang].get(status)
        if state:
            return {
                "en": f"We've received your order{num}{tot}; it {state}. Thank you!",
                "bn": f"আপনার অর্ডার{num} পেয়েছি{tot}; অর্ডারটি {state}। ধন্যবাদ!",
                "banglish": f"Apnar order{num} peyechi{tot}; order ta {state}. Dhonnobad!",
            }[lang]
        return {
            "en": f"We've received your order{num}{tot}. We'll let you know once we confirm it. Thank you!",
            "bn": f"আপনার অর্ডার{num} পেয়েছি{tot}। কনফার্ম হলেই জানিয়ে দেব। ধন্যবাদ!",
            "banglish": f"Apnar order{num} peyechi{tot}. Confirm hole janiye dibo. Dhonnobad!",
        }[lang]
    return {
        "en": "Thank you for confirming! We're processing your order and will share the details shortly.",
        "bn": "কনফার্ম করার জন্য ধন্যবাদ! অর্ডারটি প্রসেস করা হচ্ছে, বিস্তারিত শিগগিরই জানাচ্ছি।",
        "banglish": "Confirm korar jonno dhonnobad! Order ta process kora hocche, details shigroi janacchi.",
    }[lang]


def _cancel_order(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    status = f.status
    if status == "cancelled":
        return {
            "en": f"Your order{_num(f, lang)} has been cancelled. We hope to serve you again!",
            "bn": f"আপনার অর্ডার{_num(f, lang)} বাতিল করা হয়েছে। আবার আপনার সেবা করার অপেক্ষায় রইলাম।",
            "banglish": f"Apnar order{_num(f, lang)} cancel kora hoyeche. Abar apnake serve korar opekkhay roilam.",
        }[lang]
    if status in ("dispatched", "delivered"):
        return {
            "en": f"Your order{_num(f, lang)} has already left our warehouse, so a team member will contact you about the cancellation.",
            "bn": f"আপনার অর্ডার{_num(f, lang)} ইতিমধ্যে পাঠানো হয়ে গেছে, তাই বাতিলের বিষয়ে আমাদের একজন প্রতিনিধি আপনার সাথে যোগাযোগ করবেন।",
            "banglish": f"Apnar order{_num(f, lang)} already pathano hoye geche, tai cancel er bishoye amader ekjon representative apnar sathe jogajog korben.",
        }[lang]
    return {
        "en": f"Understood. We've received your request to cancel order{_num(f, lang)}; our team will confirm shortly. May I ask what made you change your mind?",
        "bn": f"বুঝতে পেরেছি। আপনার অর্ডার{_num(f, lang)} বাতিলের অনুরোধ পেয়েছি, আমাদের টিম শিগগিরই কনফার্ম করবে। কী কারণে বাতিল করছেন জানালে উপকৃত হব।",
        "banglish": f"Bujhte perechi. Apnar order{_num(f, lang)} cancel er request peyechi, amader team shigroi confirm korbe. Ki karone cancel korchen janale upokrito hobo.",
    }[lang]


def _order_status(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    status = f.status
    if status in _STATUS_TEXT["en"]:
        end = "।" if lang == "bn" else "."
        parts = [
            {
                "en": f"Your order{_num(f, lang)} {_STATUS_TEXT['en'][status]}.",
                "bn": f"আপনার অর্ডার{_num(f, lang)} {_STATUS_TEXT['bn'][status]}।",
                "banglish": f"Apnar order{_num(f, lang)} {_STATUS_TEXT['banglish'][status]}.",
            }[lang]
        ]
        courier, tid = f.text(f.order, "courier"), f.text(f.order, "tracking_id", "consignment_id")
        if courier or tid:
            bits = []
            if courier:
                bits.append({"en": "Courier: ", "bn": "কুরিয়ার: ", "banglish": "Courier: "}[lang] + courier)
            if tid:
                bits.append(
                    {"en": "tracking ID: ", "bn": "ট্র্যাকিং আইডি: ", "banglish": "tracking ID: "}[lang] + tid
                )
            parts.append(", ".join(bits) + end)
        eta = f.text(f.order, "delivery_eta", "eta")
        if eta and status not in ("delivered", "cancelled", "returned", "refused"):
            parts.append(
                {"en": "Expected delivery: ", "bn": "সম্ভাব্য ডেলিভারি: ", "banglish": "Expected delivery: "}[
                    lang
                ]
                + eta
                + end
            )
        return " ".join(parts)
    return {
        "en": "Please share your order number or the phone number you ordered with, and I'll check the status right away.",
        "bn": "আপনার অর্ডার নম্বর বা যে মোবাইল নম্বর দিয়ে অর্ডার করেছেন সেটি দিন, এখনই স্ট্যাটাস দেখে জানাচ্ছি।",
        "banglish": "Apnar order number ba je mobile number diye order korechen seta din, ekhoni status dekhe janacchi.",
    }[lang]


def _complaint(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    who = _addr(f, persona, lang)
    text = {
        "en": f"We're really sorry about this{', ' + who if who else ''}. Please send a photo of the product and your order number — our team will sort it out as quickly as possible.",
        "bn": f"এমন অভিজ্ঞতার জন্য আমরা সত্যিই দুঃখিত{_sp(who)}। প্রোডাক্টের একটি ছবি ও অর্ডার নম্বর পাঠান, আমাদের টিম দ্রুত সমাধান করবে।",
        "banglish": f"Emon ovigotar jonno amra sotti dukkhito{_sp(who)}. Product er ekta chobi ar order number pathan, amader team druto somadhan korbe.",
    }[lang]
    ticket = f.text(f.raw, "ticket_id")
    if ticket:
        text += {
            "en": f" Your complaint reference: {ticket}.",
            "bn": f" আপনার অভিযোগ নম্বর: {ticket}।",
            "banglish": f" Apnar complaint reference: {ticket}.",
        }[lang]
    return text


def _human_handoff(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    who = _addr(f, persona, lang)
    text = {
        "en": "Sure, I'm connecting you with a team member now. Please stay with us.",
        "bn": f"অবশ্যই{_sp(who)}, এখনই আমাদের একজন প্রতিনিধির সাথে যুক্ত করে দিচ্ছি। একটু অপেক্ষা করুন।",
        "banglish": f"Obosshoi{_sp(who)}, ekhoni amader ekjon representative er sathe connect kore dicchi. Ektu wait korun please.",
    }[lang]
    hours = f.text(f.raw, "support_hours")
    if hours:
        text += {
            "en": f" Our team is available {hours}.",
            "bn": f" আমাদের টিম {hours} সময়ে অ্যাক্টিভ থাকে।",
            "banglish": f" Amader team {hours} active thake.",
        }[lang]
    return text


def _unknown(f: FactView, lang: str, persona: dict[str, Any], message: str) -> str:
    hon = _addr(f, persona, lang)
    return {
        "en": "Sorry, I didn't quite get that. You can ask me about price, stock or delivery, or place an order.",
        "bn": f"দুঃখিত{_sp(hon)}, ঠিক বুঝতে পারিনি। দাম, স্টক, ডেলিভারি বা অর্ডার নিয়ে জানতে চাইলে লিখুন।",
        "banglish": f"Sorry{_sp(hon)}, thik bujhte pari nai. Dam, stock, delivery ba order niye jante chaile likhun.",
    }[lang]


_BUILDERS = {
    "greeting": _greeting,
    "smalltalk": _smalltalk,
    "product_inquiry": _product_inquiry,
    "price_inquiry": _price_inquiry,
    "availability": _availability,
    "order_intent": _order_intent,
    "provide_phone": _provide_phone,
    "provide_address": _provide_address,
    "confirm_order": _confirm_order,
    "cancel_order": _cancel_order,
    "order_status": _order_status,
    "complaint": _complaint,
    "human_handoff": _human_handoff,
    "unknown": _unknown,
}


def template_reply(
    intent: str,
    language: str,
    facts: dict[str, Any] | None = None,
    persona: dict[str, Any] | None = None,
    message: str | None = None,
) -> str:
    lang = reply_language(language)
    builder = _BUILDERS.get(intent, _unknown)
    text = builder(FactView(facts), lang, persona or {}, nfc(message or ""))
    return re.sub(r"\s+", " ", text).strip()
