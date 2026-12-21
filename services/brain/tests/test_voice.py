"""owlERP Shield order-confirmation call script: turn graph, Bengali content, DTMF fallback, SSML."""

from __future__ import annotations

import re
import xml.etree.ElementTree as ET
from typing import Any

import pytest

from owletly_brain.voice import build_call_script

ORDER: dict[str, Any] = {
    "order_number": "SO-1042",
    "customer_name": "Rahima",
    "customer_phone": "01712345678",
    "shop_name": "Nupur Fashion",
    "items": [
        {"name": "Cotton Kurti", "quantity": 2, "size": "L", "color": "red", "unit_price_minor": 85000}
    ],
    "delivery_charge_minor": 6000,
    "total_minor": 176000,
    "currency": "BDT",
    "address": "House 12, Road 5, Dhanmondi, Dhaka",
    "support_phone": "+8809612345678",
}
SSML_NS = "{http://www.w3.org/2001/10/synthesis}"


def turns_by_id(order: dict[str, Any], language: str = "bn") -> dict[str, Any]:
    return {t.id: t for t in build_call_script(order, language).turns}


def test_turn_sequence_and_outcomes() -> None:
    script = build_call_script(ORDER, "bn")
    ids = [t.id for t in script.turns]
    assert ids[:5] == ["greeting", "identity_check", "read_order", "confirm_address", "confirm_order"]
    outcomes = {t.outcome for t in script.turns if t.kind == "end"}
    assert outcomes == {"confirmed", "cancelled", "address_change", "wrong_person", "agent", "no_response"}
    # every transition points at an existing turn; every ask handles yes/no/agent/no_input
    by_id = {t.id: t for t in script.turns}
    for t in script.turns:
        assert all(target in by_id for target in t.next.values()), t.id
        if t.kind == "ask":
            assert set(t.next) == {"yes", "no", "agent", "no_input"}
            assert t.reprompt
        if t.kind == "end":
            assert t.next == {}


def test_dtmf_fallback_on_every_question() -> None:
    for t in build_call_script(ORDER, "bn").turns:
        if t.kind != "ask":
            continue
        assert t.expect["dtmf"] == {"1": "yes", "2": "no", "3": "agent"}
        assert "হ্যাঁ" in t.expect["speech"]["yes"] and "না" in t.expect["speech"]["no"]
        assert "১ চাপুন" in t.text and "২ চাপুন" in t.text and "৩ চাপুন" in t.text


def test_reads_items_quantity_and_total_in_bengali() -> None:
    read = turns_by_id(ORDER)["read_order"]
    assert "২টি Cotton Kurti" in read.text  # Bengali numerals in the display text
    assert "লাল" in read.text and "সাইজ L" in read.text
    assert "১,৭৬০ টাকা" in read.text and "ক্যাশ অন ডেলিভারি" in read.text
    # the spoken SSML uses Bengali number words so any TTS voice reads them correctly
    assert "দুইটি" in read.ssml
    assert "এক হাজার সাতশো ষাট টাকা" in read.ssml
    assert "ষাট টাকা" in read.ssml  # delivery charge
    assert '<say-as interpret-as="characters">SO-1042</say-as>' in read.ssml


def test_never_invents_a_total() -> None:
    """Without total_minor/cod_amount_minor the call must not compute one (discounts may be unknown)."""
    order = {k: v for k, v in ORDER.items() if k != "total_minor"}
    read = turns_by_id(order)["read_order"]
    assert "সর্বমোট" not in read.text and "১,৭৬০" not in read.text
    cod = turns_by_id({**order, "cod_amount_minor": 176000})["read_order"]
    assert "১,৭৬০" in cod.text


def test_address_confirmation_turn() -> None:
    t = turns_by_id(ORDER)["confirm_address"]
    assert "Dhanmondi" in t.text
    assert t.next["no"] == "closing_address_change"


def test_identity_by_phone_uses_telephone_say_as() -> None:
    order = {k: v for k, v in ORDER.items() if k != "customer_name"}
    t = turns_by_id(order)["identity_check"]
    assert '<say-as interpret-as="telephone">01712345678</say-as>' in t.ssml
    closing = turns_by_id(ORDER)["closing_no_response"]
    assert '<say-as interpret-as="telephone">09612345678</say-as>' in closing.ssml


@pytest.mark.parametrize("language", ["bn", "en", "banglish", "mixed"])
def test_ssml_is_well_formed(language: str) -> None:
    script = build_call_script(ORDER, language)
    docs = [script.ssml] + [t.ssml for t in script.turns]
    for doc in docs:
        root = ET.fromstring(doc)
        assert root.tag == f"{SSML_NS}speak"
        assert root.attrib["{http://www.w3.org/XML/1998/namespace}lang"] == script.xml_lang
    assert root is not None
    assert "<break " in script.ssml
    # the preview document follows the happy path to the confirmed closing
    marks = re.findall(r'<mark name="([a-z_]+)"/>', script.ssml)
    assert marks[0] == "greeting" and marks[-1] == "closing_confirmed"


def test_language_selection() -> None:
    bn = build_call_script(ORDER, "bn")
    en = build_call_script(ORDER, "en")
    assert (bn.language, bn.xml_lang) == ("bn", "bn-BD")
    assert en.xml_lang.startswith("en")
    assert "Press 1" in en.turns[1].text or "press 1" in en.turns[1].text
    # banglish / mixed chat customers still get a Bengali call
    assert build_call_script(ORDER, "banglish").xml_lang == "bn-BD"


def test_untrusted_order_fields_are_escaped_in_ssml() -> None:
    order = {**ORDER, "customer_name": 'Rahima <break time="9s"/> & co', "address": "Road 5 </speak><speak>"}
    script = build_call_script(order, "bn")
    for t in script.turns:
        ET.fromstring(t.ssml)  # still well-formed
    assert 'time="9s"' not in script.ssml


def test_minimal_order_still_produces_a_script() -> None:
    script = build_call_script({}, "bn")
    assert script.turns and all(t.text for t in script.turns)
    ET.fromstring(script.ssml)
