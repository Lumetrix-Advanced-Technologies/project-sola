"""Bengali order-confirmation call scripts for owlERP Shield (``POST /v1/voice/script``).

The call always speaks in the SHOP's name (``order.shop_name``), never as Owletly (D-587).

The script is a small state machine the telephony orchestrator walks:

``greeting → identity_check → read_order → confirm_address → confirm_order → closing_*``

Every *ask* turn expects a yes/no answer by speech **or DTMF** (``1`` = হ্যাঁ, ``2`` = না,
``3`` = talk to an agent) and names the next turn for each answer plus ``no_input``; every closing
turn carries an ``outcome`` (confirmed | cancelled | address_change | wrong_person | agent |
no_response) that shield maps onto the order lifecycle (contract §7).

Display ``text`` uses Bangla numerals (``২টি``, ``১,৩১০ টাকা``); the SSML speaks quantities and
money as Bengali **words** (``দুইটি``, ``এক হাজার তিনশো দশ টাকা``) so any Bengali TTS reads them
naturally, and phone numbers through ``<say-as interpret-as="telephone">``. All order-supplied
strings are XML-escaped. Only facts present in the order are read out — nothing is computed or
invented (no total is read if the order has none).
"""

from __future__ import annotations

import re
from dataclasses import asdict, dataclass, field
from typing import Any
from xml.sax.saxutils import escape

from .entities import normalize_bd_phone
from .normalize import ascii_digits_to_bn, bn_digits_to_ascii
from .numerals import bengali_words, english_words, format_money, to_minor

DTMF = {"1": "yes", "2": "no", "3": "agent"}
SPEECH_KEYWORDS = {
    "yes": [
        "হ্যাঁ",
        "হ্যা",
        "জি",
        "জ্বি",
        "ঠিক আছে",
        "সঠিক",
        "কনফার্ম",
        "yes",
        "ji",
        "ha",
        "hae",
        "thik ache",
        "confirm",
    ],
    "no": ["না", "নাহ", "ভুল", "বাতিল", "no", "na", "vul", "bhul", "cancel"],
    "agent": ["প্রতিনিধি", "মানুষ", "এজেন্ট", "agent", "manush", "representative"],
}
_CTRL_RE = re.compile(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]")
_COLOR_BN = {
    "red": "লাল",
    "black": "কালো",
    "white": "সাদা",
    "blue": "নীল",
    "green": "সবুজ",
    "yellow": "হলুদ",
    "pink": "গোলাপি",
    "orange": "কমলা",
    "purple": "বেগুনি",
    "brown": "খয়েরি",
    "maroon": "মেরুন",
    "grey": "ধূসর",
    "gray": "ধূসর",
    "navy": "নেভি ব্লু",
    "golden": "সোনালি",
    "silver": "রুপালি",
}


@dataclass(slots=True)
class Turn:
    id: str
    kind: str  # "say" | "ask" | "end"
    text: str
    ssml: str
    expect: dict[str, Any] | None = None
    next: dict[str, str] = field(default_factory=dict)
    reprompt: str | None = None
    outcome: str | None = None

    def as_dict(self) -> dict[str, Any]:
        return asdict(self)


@dataclass(slots=True)
class VoiceScript:
    language: str
    xml_lang: str
    turns: list[Turn]
    ssml: str


def _clean(value: Any) -> str:
    if value is None or isinstance(value, bool):
        return ""
    return re.sub(r"\s+", " ", _CTRL_RE.sub(" ", str(value))).strip()


def _x(value: str) -> str:
    return escape(value, {'"': "&quot;"})


class _Seg:
    """Builds the same utterance twice: display text and SSML body."""

    def __init__(self) -> None:
        self.text: list[str] = []
        self.ssml: list[str] = []

    def say(self, text: str, ssml: str | None = None) -> _Seg:
        self.text.append(text)
        self.ssml.append(ssml if ssml is not None else _x(text))
        return self

    def pause(self, ms: int = 400) -> _Seg:
        self.ssml.append(f'<break time="{ms}ms"/>')
        return self

    def render(self, xml_lang: str) -> tuple[str, str]:
        text = re.sub(r"\s+", " ", " ".join(self.text)).strip()
        body = " ".join(self.ssml)
        return text, _speak(body, xml_lang)


def _speak(body: str, xml_lang: str) -> str:
    return (
        f'<speak version="1.1" xmlns="http://www.w3.org/2001/10/synthesis" xml:lang="{xml_lang}">'
        f"{body}</speak>"
    )


def _telephone(phone: str) -> tuple[str, str]:
    e164 = normalize_bd_phone(phone)
    if e164:
        local = "0" + e164[4:]
    else:
        # Non-mobile BD numbers (09612… hotlines, 02… landlines) are also read in local 0-format.
        local = re.sub(r"[^\d+]", "", bn_digits_to_ascii(phone))
        m = re.fullmatch(r"\+?880(\d{7,10})", local)
        if m:
            local = "0" + m.group(1).lstrip("0")
    return local, f'<say-as interpret-as="telephone">{_x(local)}</say-as>'


def _address_text(address: Any) -> str:
    if isinstance(address, dict):
        keys = ("line", "line1", "address", "area", "thana", "upazila", "city", "district")
        parts = [_clean(address.get(k)) for k in keys]
        return ", ".join(p for p in parts if p)
    return _clean(address)


def _money_minor(order: dict[str, Any], base: str) -> int | None:
    v = order.get(f"{base}_minor")
    if isinstance(v, int) and not isinstance(v, bool):
        return v
    return to_minor(order.get(base)) if base in order else None


class _Lang:
    def __init__(self, language: str) -> None:
        self.code = "en" if language == "en" else "bn"
        self.xml_lang = "en-IN" if self.code == "en" else "bn-BD"

    def qty(self, n: int) -> tuple[str, str]:
        if self.code == "en":
            return str(n), english_words(n)
        return f"{ascii_digits_to_bn(str(n))}টি", f"{bengali_words(n)}টি"

    def money(self, minor: int, currency: str) -> tuple[str, str]:
        display = format_money(minor, currency, self.code)
        taka, paisa = divmod(abs(minor), 100)
        cur = (currency or "BDT").upper()
        if self.code == "en":
            unit = "taka" if cur == "BDT" else cur
            spoken = f"{english_words(taka)} {unit}" + (f" and {english_words(paisa)} paisa" if paisa else "")
        else:
            unit = "টাকা" if cur == "BDT" else cur
            spoken = f"{bengali_words(taka)} {unit}" + (f" {bengali_words(paisa)} পয়সা" if paisa else "")
        return display, _x(spoken)


def _dtmf_hint(lang: _Lang, yes_label: str, no_label: str) -> tuple[str, str]:
    if lang.code == "en":
        text = f"Press 1 {yes_label}, press 2 {no_label}, or press 3 to speak to a representative."
    else:
        text = f"{yes_label} ১ চাপুন, {no_label} ২ চাপুন, আমাদের প্রতিনিধির সাথে কথা বলতে ৩ চাপুন।"
    return text, _x(text)


def _ask(
    turn_id: str,
    seg: _Seg,
    lang: _Lang,
    yes_label: str,
    no_label: str,
    nxt: dict[str, str],
    reprompt: str,
) -> Turn:
    hint_text, hint_ssml = _dtmf_hint(lang, yes_label, no_label)
    seg.pause(300).say(hint_text, hint_ssml)
    text, ssml = seg.render(lang.xml_lang)
    return Turn(
        id=turn_id,
        kind="ask",
        text=text,
        ssml=ssml,
        expect={
            "type": "yes_no",
            "dtmf": dict(DTMF),
            "speech": {k: list(v) for k, v in SPEECH_KEYWORDS.items()},
            "timeout_s": 6,
            "max_retries": 1,
        },
        next=nxt,
        reprompt=reprompt,
    )


def _end(turn_id: str, outcome: str, seg: _Seg, lang: _Lang) -> Turn:
    text, ssml = seg.render(lang.xml_lang)
    return Turn(id=turn_id, kind="end", text=text, ssml=ssml, outcome=outcome)


def build_call_script(order: dict[str, Any], language: str = "bn") -> VoiceScript:
    lang = _Lang(language)
    bn = lang.code == "bn"
    currency = _clean(order.get("currency")) or "BDT"
    shop = _clean(order.get("shop_name")) or ("আমাদের শপ" if bn else "our shop")
    name = _clean(order.get("customer_name"))
    phone_raw = _clean(order.get("customer_phone") or order.get("phone"))
    order_no = _clean(order.get("order_number") or order.get("number") or order.get("id"))
    address = _address_text(order.get("address"))
    support_raw = _clean(order.get("support_phone"))
    payment = _clean(order.get("payment_method")).lower()
    cod = payment in ("", "cod", "cash_on_delivery")  # BD default is cash on delivery
    reprompt = "দুঃখিত, আপনার উত্তর বুঝতে পারিনি।" if bn else "Sorry, I didn't catch that."

    turns: list[Turn] = []

    # 1. greeting (+ automated-call disclosure)
    greet = _clean(order.get("greeting")) or ("আসসালামু আলাইকুম।" if bn else "Hello.")
    seg = _Seg().say(greet).pause(300)
    if bn:
        seg.say(f"{shop} থেকে আপনার অর্ডার কনফার্ম করার জন্য এটি একটি স্বয়ংক্রিয় কল।")
    else:
        seg.say(f"This is an automated call from {shop} to confirm your order.")
    text, ssml = seg.render(lang.xml_lang)
    turns.append(Turn(id="greeting", kind="say", text=text, ssml=ssml, next={"default": "identity_check"}))

    # 2. identity check
    seg = _Seg()
    if name:
        seg.say(f"আমি কি {name}-এর সাথে কথা বলছি?" if bn else f"Am I speaking with {name}?")
    elif phone_raw:
        local, tel = _telephone(phone_raw)
        if bn:
            seg.say(
                f"আপনি কি {local} নম্বর থেকে একটি অর্ডার করেছেন?", f"আপনি কি {tel} নম্বর থেকে একটি অর্ডার করেছেন?"
            )
        else:
            seg.say(
                f"Did you place an order from the number {local}?",
                f"Did you place an order from the number {tel}?",
            )
    else:
        seg.say("আপনি কি আমাদের কাছে একটি অর্ডার করেছেন?" if bn else "Did you place an order with us?")
    after_identity = "read_order"
    turns.append(
        _ask(
            "identity_check",
            seg,
            lang,
            "হ্যাঁ হলে" if bn else "for yes",
            "না হলে" if bn else "for no",
            {
                "yes": after_identity,
                "no": "closing_wrong_person",
                "agent": "closing_agent",
                "no_input": "closing_no_response",
            },
            reprompt,
        )
    )

    # 3. read the order (items, quantities, delivery charge, total) — only facts present
    seg = _Seg()
    if order_no:
        if bn:
            seg.say(
                f"আপনার অর্ডার নম্বর {order_no}।",
                f'আপনার অর্ডার নম্বর <say-as interpret-as="characters">{_x(order_no)}</say-as>।',
            )
        else:
            seg.say(
                f"Your order number is {order_no}.",
                f'Your order number is <say-as interpret-as="characters">{_x(order_no)}</say-as>.',
            )
        seg.pause(300)
    item_texts: list[str] = []
    item_ssml: list[str] = []
    for item in order.get("items") or []:
        if not isinstance(item, dict):
            continue
        item_name = _clean(item.get("name") or item.get("product_name"))
        if not item_name:
            continue
        qty = item.get("quantity")
        q_text, q_ssml = (
            lang.qty(qty) if isinstance(qty, int) and not isinstance(qty, bool) and qty > 0 else ("", "")
        )
        variant: list[str] = []
        color = _clean(item.get("color"))
        if color:
            variant.append(_COLOR_BN.get(color.lower(), color) if bn else color)
        size = _clean(item.get("size"))
        if size:
            variant.append(f"সাইজ {size}" if bn else f"size {size}")
        v = f" ({', '.join(variant)})" if variant else ""
        item_texts.append(f"{q_text} {item_name}{v}".strip())
        item_ssml.append(f"{q_ssml} {_x(item_name)}{_x(v)}".strip())
    if item_texts:
        sep = "; "
        if bn:
            seg.say(
                "আপনি অর্ডার করেছেন: " + sep.join(item_texts) + "।",
                "আপনি অর্ডার করেছেন: " + ' <break time="250ms"/> '.join(item_ssml) + "।",
            )
        else:
            seg.say(
                "You ordered: " + sep.join(item_texts) + ".",
                "You ordered: " + ' <break time="250ms"/> '.join(item_ssml) + ".",
            )
    delivery = _money_minor(order, "delivery_charge")
    if delivery is not None:
        d_text, d_ssml = lang.money(delivery, currency)
        seg.pause(250).say(
            f"ডেলিভারি চার্জ {d_text}।" if bn else f"Delivery charge {d_text}.",
            f"ডেলিভারি চার্জ {d_ssml}।" if bn else f"Delivery charge {d_ssml}.",
        )
    cod_amount = _money_minor(order, "cod_amount")
    total = cod_amount if cod_amount is not None else _money_minor(order, "total")
    if total is not None:
        t_text, t_ssml = lang.money(total, currency)
        if bn:
            tail = ", ক্যাশ অন ডেলিভারি" if cod else ""
            seg.pause(250).say(f"সর্বমোট {t_text}{tail}।", f"সর্বমোট {t_ssml}{_x(tail)}।")
        else:
            tail = ", cash on delivery" if cod else ""
            seg.pause(250).say(f"Total {t_text}{tail}.", f"Total {t_ssml}{tail}.")
    if seg.text:
        text, ssml = seg.render(lang.xml_lang)
        turns.append(
            Turn(
                id="read_order",
                kind="say",
                text=text,
                ssml=ssml,
                next={"default": "confirm_address" if address else "confirm_order"},
            )
        )
    else:  # nothing to read: go straight on
        turns[1].next["yes"] = "confirm_address" if address else "confirm_order"

    # 4. confirm address
    if address:
        seg = _Seg().say(f"আপনার ডেলিভারি ঠিকানা: {address}।" if bn else f"Your delivery address is: {address}.")
        turns.append(
            _ask(
                "confirm_address",
                seg,
                lang,
                "ঠিকানা সঠিক হলে" if bn else "if the address is correct",
                "ভুল হলে" if bn else "if it is wrong",
                {
                    "yes": "confirm_order",
                    "no": "closing_address_change",
                    "agent": "closing_agent",
                    "no_input": "closing_no_response",
                },
                reprompt,
            )
        )

    # 5. confirm the order
    seg = _Seg().say("আপনি কি অর্ডারটি নিশ্চিত করছেন?" if bn else "Do you confirm this order?")
    turns.append(
        _ask(
            "confirm_order",
            seg,
            lang,
            "নিশ্চিত করতে" if bn else "to confirm",
            "বাতিল করতে" if bn else "to cancel",
            {
                "yes": "closing_confirmed",
                "no": "closing_cancelled",
                "agent": "closing_agent",
                "no_input": "closing_no_response",
            },
            reprompt,
        )
    )

    # 6. closings
    seg = _Seg().say(
        "ধন্যবাদ! আপনার অর্ডারটি নিশ্চিত করা হয়েছে, খুব শিগগিরই পাঠানো হবে।"
        if bn
        else "Thank you! Your order is confirmed and will be shipped soon."
    )
    if total is not None and cod:
        t_text, t_ssml = lang.money(total, currency)
        seg.say(
            f"পণ্য হাতে পেয়ে {t_text} পরিশোধ করবেন।" if bn else f"Please pay {t_text} when you receive it.",
            f"পণ্য হাতে পেয়ে {t_ssml} পরিশোধ করবেন।" if bn else f"Please pay {t_ssml} when you receive it.",
        )
    seg.say("ভালো থাকবেন।" if bn else "Have a nice day.")
    turns.append(_end("closing_confirmed", "confirmed", seg, lang))

    seg = _Seg().say(
        "ঠিক আছে, আপনার অর্ডারটি বাতিলের জন্য নোট করা হয়েছে। ধন্যবাদ, ভালো থাকবেন।"
        if bn
        else "Okay, we have noted that you want to cancel this order. Thank you, goodbye."
    )
    turns.append(_end("closing_cancelled", "cancelled", seg, lang))

    seg = _Seg().say(
        "ধন্যবাদ। ঠিকানা সংশোধনের জন্য আমাদের একজন প্রতিনিধি শিগগিরই আপনার সাথে যোগাযোগ করবেন।"
        if bn
        else "Thank you. A representative will contact you shortly to correct the address."
    )
    turns.append(_end("closing_address_change", "address_change", seg, lang))

    seg = _Seg().say("দুঃখিত, বিরক্ত করার জন্য ক্ষমা চাইছি। ভালো থাকবেন।" if bn else "Sorry for the trouble. Goodbye.")
    turns.append(_end("closing_wrong_person", "wrong_person", seg, lang))

    seg = _Seg().say(
        "আপনাকে আমাদের একজন প্রতিনিধির সাথে যুক্ত করা হচ্ছে, অনুগ্রহ করে লাইনে থাকুন।"
        if bn
        else "Connecting you to a representative, please stay on the line."
    )
    turns.append(_end("closing_agent", "agent", seg, lang))

    seg = _Seg().say(
        "আমরা আপনার উত্তর পাইনি। আমাদের একজন প্রতিনিধি পরে আবার যোগাযোগ করবেন।"
        if bn
        else "We did not receive a response. A representative will contact you later."
    )
    if support_raw:
        local, tel = _telephone(support_raw)
        seg.say(
            f"যেকোনো প্রয়োজনে কল করুন {local} নম্বরে।" if bn else f"For any help, call {local}.",
            f"যেকোনো প্রয়োজনে কল করুন {tel} নম্বরে।" if bn else f"For any help, call {tel}.",
        )
    turns.append(_end("closing_no_response", "no_response", seg, lang))

    # Happy-path preview document: every turn on the confirmed path, separated by marks.
    by_id = {t.id: t for t in turns}
    path: list[str] = []
    cur: str | None = "greeting"
    while cur and cur not in path:
        path.append(cur)
        t = by_id[cur]
        cur = t.next.get("default") or t.next.get("yes")
    inner = []
    for tid in path:
        body = re.sub(r"^<speak[^>]*>|</speak>$", "", by_id[tid].ssml)
        inner.append(f'<mark name="{tid}"/>{body}<break time="700ms"/>')
    return VoiceScript(lang.code, lang.xml_lang, turns, _speak("".join(inner), lang.xml_lang))
