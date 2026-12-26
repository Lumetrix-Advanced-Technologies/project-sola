"""Reply quality checks and the draft prompt: what each model got past the validator in the scorecards, and the
deployed language policy (test_reply.py holds the templates, the guardrail and the providers)."""

from __future__ import annotations

import asyncio
from typing import Any

import pytest

from owletly_brain.config import Settings
from owletly_brain.guardrail import check_grounding
from owletly_brain.prompting import build_user_prompt
from owletly_brain.reply import generate_reply

from .conftest import FakeLLM


def run(coro: Any) -> Any:
    return asyncio.run(coro)


# ------------------------------------------ reply quality checks and the draft prompt (scorecard 2026-12-11) -----
PRICE_FACTS: dict[str, Any] = {
    "product": {"name": "Jamdani Saree", "code": "A12", "price_minor": 250000, "in_stock": True},
    "delivery_charge_inside_dhaka_minor": 6000,
    "checkout_url": "https://pay.example.test/c/abc",
}


def _reply(text: str, language: str = "banglish", intent: str = "price_inquiry", **kw: Any) -> Any:
    return run(
        generate_reply(
            intent=intent,
            language=language,
            facts=PRICE_FACTS,
            persona={"name": "Mitu", "shop_name": "Dhaka Threads"},
            message="apu dam koto?",
            llm=FakeLLM(reply=text),
            **kw,
        )
    )


def test_a_reply_that_drops_the_asked_price_is_not_sent() -> None:
    """BUG (scorecard 2026-12-11): a small model answered a price question with "Ji apu, order korben?" — nothing in it
    was ungrounded, so the guardrail let a reply without the price through."""
    r = _reply("Ji apu, order korben?")
    assert r.provider == "template" and "draft_fact_dropped:2500" in r.guardrail_violations
    assert "2,500" in r.text  # the customer gets the template, which states the price


def test_a_rephrasing_that_keeps_every_fact_is_used() -> None:
    r = _reply("Ji apu, Jamdani Saree er dam 2500 taka, Dhakar vitore delivery 60 taka. Order korben?")
    assert r.provider == "fake", r.guardrail_violations  # the product code A12 may be left out


def test_a_reply_in_the_wrong_register_is_not_sent() -> None:
    english = "The Jamdani Saree is 2,500 taka and delivery inside Dhaka is 60 taka. Would you like to order?"
    r = _reply(english, language="banglish")
    assert r.provider == "template" and r.guardrail_violations == ["wrong_language"]
    assert _reply(english, language="en").provider == "fake"


def test_the_draft_prompt_shows_the_model_no_facts() -> None:
    from owletly_brain.prompting import SYSTEM_PROMPT_DRAFT

    llm = FakeLLM(
        reply="Ji apu, Jamdani Saree er dam 2500 taka, Dhakar vitore delivery 60 taka. Order korben?"
    )
    r = run(
        generate_reply(
            intent="price_inquiry",
            language="banglish",
            facts=PRICE_FACTS,
            persona={"name": "Mitu"},
            message="dam koto?",
            llm=llm,
            prompt="draft",
        )
    )
    assert r.provider == "fake"
    call = llm.calls[0]
    assert call["system"] == SYSTEM_PROMPT_DRAFT and "<facts>" not in call["user"]
    assert "<customer_message>" not in call["user"] and "dam koto?" not in call["user"]  # no untrusted text
    assert "<safe_draft>" in call["user"] and "250000" not in call["user"]  # no raw fact values
    # the guardrail still checks the answer against the full facts
    bad = _reply(
        "Ji apu, Jamdani Saree er dam 2500 taka, delivery 60 taka. Ajke 10% discount!", prompt="draft"
    )
    assert bad.provider == "template" and "ungrounded_number:10" in bad.guardrail_violations


def test_reply_endpoint_uses_the_configured_prompt(make_client: Any) -> None:
    llm = FakeLLM(
        reply="Ji apu, Jamdani Saree er dam 2500 taka, Dhakar vitore delivery 60 taka. Order korben?"
    )
    c = make_client(Settings(llm_reply_prompt="draft", llm_languages=("banglish",)), llm=llm)
    body = {"intent": "price_inquiry", "language": "banglish", "facts": PRICE_FACTS, "message": "dam koto?"}
    r = c.post("/v1/reply", json=body).json()
    assert r["provider"] == "fake" and "<facts>" not in llm.calls[0]["user"]


# ------------------------------- what Qwen3.5-2B got past the validator (scorecard 2026-12-11, human review) -----
@pytest.mark.parametrize(
    ("text", "language"),
    [
        (
            "bhaiya, Khadi Panjabi ka price ৳1,150 hai. Order karna chahte hain?",
            "en",
        ),  # rp-008: Hindi to English
        (
            "acha thik ache dekhi, apu. Dhaka Threads ba koi order nahi?",
            "banglish",
        ),  # rp-048: Hindi in Banglish
        ("जी अपु, दाम 2500 टाका।", "bn"),  # Devanagari
    ],
)
def test_hindi_is_the_wrong_language(text: str, language: str) -> None:
    from owletly_brain.reply import language_matches

    assert language_matches(text, language) is False


@pytest.mark.parametrize(
    ("text", "language"),
    [
        ("দুঃখিত apu, ঠিক বুঝতে পারিনি। দাম, স্টক, ডেলিভারি বা অর্ডার নিয়ে জানতে চাইলে লিখুন।", "bn"),  # । is Bengali too
        ("Ji apu, eta ki stock e ache? Koi jaben?", "banglish"),  # ki / koi are Banglish
        ("Sorry apu, eta ekhon stock e nai.", "banglish"),
    ],
)
def test_bengali_and_banglish_are_not_mistaken_for_hindi(text: str, language: str) -> None:
    from owletly_brain.reply import language_matches

    assert language_matches(text, language) is True


def test_a_reply_that_parrots_the_customer_is_not_sent() -> None:
    """rp-021: "L size e ekta nibo" → the model answered "bhaiya, L size e ekta nibo? Order korben?"."""
    facts = {
        "product": {"name": "Khadi Panjabi", "price_minor": 115000, "sizes": ["L"]},
        "missing": ["phone"],
    }
    r = run(
        generate_reply(
            intent="order_intent",
            language="banglish",
            facts=facts,
            persona={},
            message="L size e ekta nibo",
            llm=FakeLLM(reply="bhaiya, L size e ekta nibo? Order korben?"),
        )
    )
    assert r.provider == "template" and "echoes_customer" in r.guardrail_violations


def test_repeating_what_the_draft_also_says_is_no_echo() -> None:
    """An address or a product name the customer typed is in the draft too: repeating it is the point."""
    address = "House 12, Road 5, Mirpur 10, Dhaka"
    r = run(
        generate_reply(
            intent="provide_address",
            language="en",
            facts={"address": address, "missing": []},
            persona={},
            message=address,
            llm=FakeLLM(reply=f"Thanks! We have noted your address ({address}). Shall I confirm the order?"),
        )
    )
    assert r.provider == "fake", r.guardrail_violations


def test_garbled_mixed_script_words_are_not_sent() -> None:
    """rp-019: "বhaiya, আমি আপনার জন্য … নিবলি" — a Bengali letter glued to a Latin one."""
    r = run(
        generate_reply(
            intent="smalltalk",
            language="bn",
            facts={},
            persona={},
            message="কেমন আছেন?",
            llm=FakeLLM(reply="বhaiya, ভালো আছি, ধন্যবাদ!"),
        )
    )
    assert r.provider == "template" and "garbled_text" in r.guardrail_violations
    ok = run(
        generate_reply(
            intent="smalltalk",
            language="bn",
            facts={},
            persona={"shop_name": "Dhaka Threads"},
            message="কেমন আছেন?",
            llm=FakeLLM(reply="ভালো আছি, Dhaka Threads-এ আপনাকে ধন্যবাদ!"),
        )
    )
    assert ok.provider == "fake", ok.guardrail_violations  # a hyphen joins the scripts, as the templates do


def test_restating_the_question_in_the_drafts_words_is_no_echo() -> None:
    """False positive found on Qwen3.5-0.8B's rp-008 (2026-12-11): "the price of the Khadi Panjabi is …" repeats five
    words of "price of the khadi panjabi? …" — all of them words the draft itself uses."""
    facts = {"product": {"name": "Khadi Panjabi", "code": "PJ-12", "price_minor": 115000}}
    r = run(
        generate_reply(
            intent="price_inquiry",
            language="en",
            facts=facts,
            persona={},
            message="price of the khadi panjabi? and delivery outside dhaka?",
            llm=FakeLLM(
                reply="Sure! The price of the Khadi Panjabi (PJ-12) is ৳1,150. Would you like to order?"
            ),
        )
    )
    assert r.provider == "fake", r.guardrail_violations


# ------------------------------------------------- what Gemma 4 E2B got past the validator (scorecard 2026-12-11) -----
@pytest.mark.parametrize(
    "text",
    [
        "Mitu apur, Jamdani Saree (A12) er dam 2,500 taka.",  # rp-006
        "Mitu apu, এমন অভিজ্ঞতার জন্য আমরা সত্যিই দুঃখিত।",  # rp-037
        "mitu bhaiya, order korben?",
    ],
)
def test_calling_the_customer_by_the_assistants_name_is_rejected(text: str) -> None:
    persona = {"name": "Mitu", "shop_name": "Dhaka Threads", "honorific": "apu"}
    facts = {"product": {"name": "Jamdani Saree", "price_minor": 250000}}
    assert "persona_name_misuse" in check_grounding(text, facts, persona).violations


def test_introducing_yourself_by_name_is_fine() -> None:
    persona = {"name": "Mitu", "shop_name": "Dhaka Threads"}
    assert check_grounding("হ্যালো apu! আমি Dhaka Threads-এর Mitu। কীভাবে সাহায্য করতে পারি?", {}, persona).ok
    assert check_grounding("Mitu bolchi, apu kivabe help korte pari?", {}, persona).ok
    # a customer who shares the name may be addressed by it
    assert check_grounding("Mitu apu, kivabe help korte pari?", {"customer_name": "Mitu Akter"}, persona).ok


def test_the_draft_prompt_does_not_prime_an_invented_name_placeholder() -> None:
    """Gemma 4 E2B wrote "Hello [CUSTOMER_NAME], …" when no name was known: the rule's own example primed it."""
    from owletly_brain.prompting import SYSTEM_PROMPT_DRAFT

    assert (
        "[CUSTOMER_NAME]" not in SYSTEM_PROMPT_DRAFT
        and "never call the customer by it" in SYSTEM_PROMPT_DRAFT
    )


@pytest.mark.parametrize(
    ("language", "line"),
    [
        ("bn", "Bengali script"),
        ("mixed", "Bengali script"),
        ("en", "in English"),
        ("banglish", "Latin letters"),
    ],
)
def test_the_prompt_ends_by_naming_the_register(language: str, line: str) -> None:
    prompt = build_user_prompt("price_inquiry", language, {}, {}, "dam koto?", "draft")
    assert line in prompt.splitlines()[-1]


def test_repeating_the_customers_own_address_is_no_echo() -> None:
    """Gemma's rp-025: the customer typed the address in Bengali, the draft carries the stored one in English; repeating
    the customer's own words back is fine (both are the same placeholder once masked)."""
    stored = "House 12, Road 5, Mirpur 10, Dhaka"
    typed = "বাসা ১২, রোড ৫, মিরপুর ১০, ঢাকা"
    r = run(
        generate_reply(
            intent="provide_address",
            language="bn",
            facts={"address": stored, "missing": []},
            persona={},
            message=typed,
            llm=FakeLLM(reply="ধন্যবাদ, আপনার ঠিকানা [ADDRESS_B] নোট করে নিয়েছি। অর্ডারটি কনফার্ম করে দেব?"),
        )
    )
    assert "echoes_customer" not in r.guardrail_violations


# ------------------------------------------- the deployed language policy and greetings (scorecard 2026-12-11) -----
def test_banglish_is_phrased_by_the_template_by_default(make_client: Any) -> None:
    """Gemma 4 E2B either copied the Banglish template or broke it ("Apni bujhte perechi"): Banglish stays on the
    template unless OWLETLY_BRAIN_LLM_LANGUAGES says otherwise; Bengali, English and mixed reach the model."""
    assert Settings().llm_languages == ("bn", "en", "mixed")
    llm = FakeLLM(
        reply="Ji apu, Jamdani Saree er dam 2500 taka, Dhakar vitore delivery 60 taka. Order korben?"
    )
    c = make_client(Settings(), llm=llm)
    body = {"intent": "price_inquiry", "language": "banglish", "facts": PRICE_FACTS, "message": "dam koto?"}
    r = c.post("/v1/reply", json=body).json()
    assert r["provider"] == "template" and r["fallback_reason"] is None and llm.calls == []
    english = FakeLLM(
        reply="The Jamdani Saree is 2,500 taka; delivery inside Dhaka is 60 taka. Would you like it?"
    )
    c2 = make_client(Settings(), llm=english)
    r2 = c2.post("/v1/reply", json={**body, "language": "en", "message": "price?"}).json()
    assert r2["provider"] == "fake", r2
    # mode=llm asks for the model whatever the language
    r3 = c.post("/v1/reply", json={**body, "mode": "llm"}).json()
    assert r3["provider"] == "fake" and len(llm.calls) == 1


def test_unknown_languages_in_the_setting_fail_fast(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("OWLETLY_BRAIN_LLM_LANGUAGES", "bn,hindi")
    with pytest.raises(ValueError, match="OWLETLY_BRAIN_LLM_LANGUAGES"):
        Settings.from_env()


def test_a_greeting_the_draft_did_not_choose_is_not_sent() -> None:
    """rp-007: the customer asked a price; Gemma opened with "নমস্কার ভাইয়া" — the model does not see the message and
    must not pick a religious greeting for the customer."""
    r = _reply("নমস্কার আপু, Jamdani Saree-এর দাম ২,৫০০ টাকা, ঢাকার ভেতরে ডেলিভারি ৬০ টাকা। অর্ডার করবেন?", language="bn")
    assert r.provider == "template" and "added_greeting" in r.guardrail_violations
    salam = run(
        generate_reply(
            intent="greeting",
            language="bn",
            facts={},
            persona={},
            message="আসসালামু আলাইকুম",
            llm=FakeLLM(reply="ওয়ালাইকুম আসসালাম! কীভাবে সাহায্য করতে পারি?"),
        )
    )
    assert salam.provider == "fake", salam.guardrail_violations  # the draft answered salam with salam


# --------------------------------------- what Qwen3.5-2B got past the validator with the draft prompt (2026-12-11) -----
@pytest.mark.parametrize(
    "text",
    [
        "Hi Rafi, thanks for reaching out! Price ৳990.",
        "Rafi, apnar order number din.",
        "হ্যালো Rafi, দাম ৯৯০ টাকা।",
    ],
)
def test_greeting_the_customer_with_the_assistants_name_is_rejected(text: str) -> None:
    persona = {"name": "Rafi", "shop_name": "Rong Fashion"}
    assert (
        "persona_name_misuse"
        in check_grounding(text, {"product": {"price_minor": 99000}}, persona).violations
    )


def test_naming_yourself_is_still_fine() -> None:
    persona = {"name": "Rafi", "shop_name": "Rong Fashion"}
    for text in (
        "Hello, I am Rafi from Rong Fashion.",
        "Rafi bolchi, kivabe help korte pari?",
        "Hi, I'm Rafi!",
    ):
        assert check_grounding(text, {}, persona).ok, text


def test_a_reply_that_loses_the_product_is_not_sent() -> None:
    facts = {"product": {"name": "Khadi Panjabi", "code": "PJ-12", "price_minor": 115000}}
    common = {"intent": "price_inquiry", "language": "bn", "facts": facts, "persona": {}, "message": "দাম কত?"}
    lost = run(generate_reply(**common, llm=FakeLLM(reply="হ্যালো, আপনার রঙের প্যানজিটি ১,১৫০ টাকা। অর্ডার করবেন?")))
    assert lost.provider == "template" and "product_not_named" in lost.guardrail_violations
    kept = run(generate_reply(**common, llm=FakeLLM(reply="খাদি পাঞ্জাবি (PJ-12)-এর দাম ১,১৫০ টাকা। অর্ডার করবেন?")))
    assert kept.provider == "fake", kept.guardrail_violations  # transliterated, the code kept
