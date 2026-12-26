"""Reading the facts a reply is built from (:mod:`owletly_brain.reply`; the schema is in its docstring): flat keys win
over the nested ``product`` / ``order`` objects, and the order statuses, missing details and colour names in each
language.
"""

from __future__ import annotations

from typing import Any

from .entities import normalize_bd_phone
from .numerals import format_money, to_minor

# ============================================================================== facts access ====
_COLOR_NAMES: dict[str, tuple[str, str]] = {
    "red": ("লাল", "lal"),
    "black": ("কালো", "kalo"),
    "white": ("সাদা", "sada"),
    "blue": ("নীল", "nil"),
    "green": ("সবুজ", "sobuj"),
    "yellow": ("হলুদ", "holud"),
    "pink": ("গোলাপি", "golapi"),
    "orange": ("কমলা", "komola"),
    "purple": ("বেগুনি", "beguni"),
    "brown": ("খয়েরি", "khoyeri"),
    "maroon": ("মেরুন", "merun"),
    "grey": ("ধূসর", "dhusor"),
    "gray": ("ধূসর", "dhusor"),
    "navy": ("নেভি ব্লু", "navy blue"),
    "golden": ("সোনালি", "sonali"),
    "silver": ("রুপালি", "rupali"),
}

_STATUS_TEXT: dict[str, dict[str, str]] = {
    "en": {
        "draft": "is being prepared",
        "pending_verification": "is being verified",
        "voice_confirming": "is waiting for your confirmation call",
        "advance_required": "needs an advance payment before dispatch",
        "ready_for_dispatch": "is packed and ready for dispatch",
        "dispatched": "has been handed to the courier",
        "delivered": "has been delivered",
        "refused": "was not accepted at delivery",
        "returned": "has been returned to us",
        "cancelled": "has been cancelled",
    },
    "bn": {
        "draft": "প্রস্তুত করা হচ্ছে",
        "pending_verification": "যাচাই করা হচ্ছে",
        "voice_confirming": "কনফার্মেশন কলের অপেক্ষায় আছে",
        "advance_required": "পাঠানোর আগে অগ্রিম পেমেন্ট প্রয়োজন",
        "ready_for_dispatch": "প্যাক করা হয়েছে, শিগগিরই কুরিয়ারে দেওয়া হবে",
        "dispatched": "কুরিয়ারে পাঠানো হয়েছে",
        "delivered": "ডেলিভারি সম্পন্ন হয়েছে",
        "refused": "ডেলিভারির সময় গ্রহণ করা হয়নি",
        "returned": "আমাদের কাছে ফেরত এসেছে",
        "cancelled": "বাতিল করা হয়েছে",
    },
    "banglish": {
        "draft": "prepare kora hocche",
        "pending_verification": "verify kora hocche",
        "voice_confirming": "confirmation call er opekkhay ache",
        "advance_required": "pathanor age advance payment lagbe",
        "ready_for_dispatch": "pack kora hoyeche, shigroi courier e deya hobe",
        "dispatched": "courier e pathano hoyeche",
        "delivered": "delivery hoye geche",
        "refused": "delivery er somoy receive kora hoyni",
        "returned": "amader kache ferot eseche",
        "cancelled": "cancel kora hoyeche",
    },
}

# An order is confirmed at ready_for_dispatch (D-796). Before it the customer's "yes" is received, not a confirmation:
# shield's checks may still cancel the order or require an advance (BUG-0821). Neither the confirm_order template nor
# the guardrail treats those statuses (nor a draft or a cancelled order) as confirmed.
_CONFIRMED_STATUSES = frozenset({"ready_for_dispatch", "dispatched", "shipped", "in_transit", "delivered"})
_NOT_CONFIRMED_STATUSES = frozenset(
    {"draft", "cancelled", "canceled", "pending_verification", "voice_confirming", "advance_required"}
)

_MISSING_TEXT: dict[str, dict[str, str]] = {
    "en": {
        "name": "name",
        "phone": "phone number",
        "address": "full delivery address (house, road, area, district)",
        "size": "size",
        "color": "colour",
        "quantity": "quantity",
    },
    "bn": {
        "name": "নাম",
        "phone": "মোবাইল নম্বর",
        "address": "সম্পূর্ণ ঠিকানা (বাসা, রোড, এলাকা, জেলা)",
        "size": "সাইজ",
        "color": "কালার",
        "quantity": "কয়টি লাগবে",
    },
    "banglish": {
        "name": "naam",
        "phone": "mobile number",
        "address": "full address (basa, road, area, district)",
        "size": "size",
        "color": "color",
        "quantity": "koyta lagbe",
    },
}
DEFAULT_MISSING = ("name", "phone", "address")


def _join(items: list[str], lang: str) -> str:
    items = [i for i in items if i]
    if len(items) <= 1:
        return "".join(items)
    conj = {"en": " and ", "bn": " ও ", "banglish": " ar "}[lang]
    return ", ".join(items[:-1]) + conj + items[-1]


def _s(value: Any) -> str | None:
    if value is None or isinstance(value, bool):
        return None
    if isinstance(value, int | float):
        return str(value)
    if isinstance(value, str) and value.strip():
        return value.strip()
    return None


class FactView:
    """Read-only accessor over the request's ``facts``."""

    def __init__(self, facts: dict[str, Any] | None) -> None:
        self.raw: dict[str, Any] = facts or {}
        product = self.raw.get("product") if isinstance(self.raw.get("product"), dict) else {}
        order = self.raw.get("order") if isinstance(self.raw.get("order"), dict) else {}
        self.product: dict[str, Any] = {**product, **self.raw}
        self.order: dict[str, Any] = {**order, **{k: v for k, v in self.raw.items() if k != "product"}}
        self.currency = str(
            self.raw.get("currency") or product.get("currency") or order.get("currency") or "BDT"
        )

    # -- generic ------------------------------------------------------------------------------
    def text(self, scope: dict[str, Any], *keys: str) -> str | None:
        for k in keys:
            v = _s(scope.get(k))
            if v:
                return v
        return None

    def money(self, scope: dict[str, Any], base: str) -> int | None:
        if (
            f"{base}_minor" in scope
            and isinstance(scope[f"{base}_minor"], int)
            and not isinstance(scope[f"{base}_minor"], bool)
        ):
            return scope[f"{base}_minor"]
        if base in scope:
            return to_minor(scope[base])
        return None

    def fmt(self, minor: int, lang: str) -> str:
        return format_money(minor, self.currency, lang)

    # -- product ------------------------------------------------------------------------------
    @property
    def product_name(self) -> str | None:
        return self.text(self.product, "product_name", "name", "title")

    @property
    def product_code(self) -> str | None:
        return self.text(self.product, "product_code", "code", "sku")

    def label(self, lang: str) -> str | None:
        name, code = self.product_name, self.product_code
        if name and code:
            return f"{name} ({code})"
        return name or code

    @property
    def in_stock(self) -> bool | None:
        for k in ("in_stock", "available"):
            v = self.product.get(k)
            if isinstance(v, bool):
                return v
        qty = self.stock_qty
        if qty is not None:
            return qty > 0
        return None

    @property
    def stock_qty(self) -> int | None:
        v = self.product.get("stock_qty")
        return v if isinstance(v, int) and not isinstance(v, bool) else None

    def str_list(self, key: str) -> list[str]:
        v = self.product.get(key)
        if isinstance(v, list):
            return [str(x).strip() for x in v if _s(x)]
        if isinstance(v, str) and v.strip():
            return [p.strip() for p in v.split(",") if p.strip()]
        return []

    def colors(self, lang: str) -> list[str]:
        out = []
        for c in self.str_list("colors"):
            names = _COLOR_NAMES.get(c.lower())
            if names and lang == "bn":
                out.append(names[0])
            elif names and lang == "banglish":
                out.append(names[1])
            else:
                out.append(c)
        return out

    # -- order --------------------------------------------------------------------------------
    @property
    def order_number(self) -> str | None:
        return self.text(self.order, "order_number", "number", "order_id", "id")

    @property
    def status(self) -> str | None:
        s = self.text(self.order, "status", "order_status")
        return s.lower() if s else None

    @property
    def missing(self) -> list[str] | None:
        v = self.raw.get("missing")
        if isinstance(v, list):
            return [str(x).lower() for x in v if str(x).lower() in _MISSING_TEXT["en"]]
        return None

    @property
    def phone_display(self) -> str | None:
        raw = self.text(self.raw, "phone", "customer_phone")
        if not raw:
            return None
        e164 = normalize_bd_phone(raw)
        return "0" + e164[4:] if e164 else raw

    def honorific(self, lang: str, persona: dict[str, Any]) -> str:
        explicit = _s(persona.get("honorific"))
        if explicit:
            return "" if explicit.lower() == "none" else explicit
        gender = (self.text(self.raw, "customer_gender") or "").lower()
        if lang == "bn":
            return {"female": "আপু", "male": "ভাইয়া"}.get(gender, "আপু/ভাইয়া")
        if lang == "banglish":
            return {"female": "apu", "male": "bhaiya"}.get(gender, "apu/bhaiya")
        return ""
