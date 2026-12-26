"""Personal data never reaches an AI backend (review 2026-12-08; security.md §8.3, privacy policy §6.2).

The shopper's name, phone numbers and exact address are replaced by placeholders in the facts, the customer message and
the safe draft before ANY backend of the chain sees the prompt, and put back into the model's answer before the fact
guardrail checks it.
"""

from __future__ import annotations

import asyncio
from typing import Any

from owletly_brain.prompting import mask_personal_data
from owletly_brain.reply import generate_reply

from .conftest import FakeLLM

FACTS: dict[str, Any] = {
    "customer_name": "Rahima Akter",
    "phone": "+8801712345678",
    "address": "House 12, Road 5, Dhanmondi, Dhaka",
    "order": {
        "items": [{"name": "Cotton Kurti", "quantity": 1}],
        "total_minor": 91000,
        "payment_method": "cod",
    },
    "missing": [],
}
SECRETS = (
    "Rahima",
    "Akter",
    "1712345678",
    "01712345678",
    "House 12",
    "Road 5",
    "Dhanmondi",
    "01819000111",
    "1819000111",
)


def run(coro: Any) -> Any:
    return asyncio.run(coro)


def test_no_name_phone_or_address_reaches_the_model() -> None:
    # a faithful rephrasing keeps the draft's facts (1 Cotton Kurti, total 910): draft_fact_dropped, 2026-12-11
    llm = FakeLLM(
        reply="Thank you [CUSTOMER_NAME]! Your 1 Cotton Kurti, total 910 taka: we will call [PHONE_A] "
        "and deliver to [ADDRESS_A]."
    )
    message = "amar nam Rahima Akter, phone 01712345678, ar bikolpo ০১৮১৯-০০০১১১. Thikana: House 12, Road 5, Dhanmondi, Dhaka"
    result = run(
        generate_reply(
            intent="order_intent",
            language="en",
            facts=FACTS,
            persona={"name": "Nupur"},
            message=message,
            llm=llm,
            prompt="facts",  # the prompt that carries the facts and the message (the draft prompt carries neither)
        )
    )
    assert llm.calls, "the model was not asked"
    prompt = llm.calls[0]["system"] + llm.calls[0]["user"]
    for secret in SECRETS:
        assert secret not in prompt, f"{secret!r} reached the model"
    assert "[CUSTOMER_NAME]" in prompt and "[PHONE_A]" in prompt and "[ADDRESS_A]" in prompt
    # the answer gets the real values back, and the guardrail accepts them (they are facts)
    assert result.provider == "fake", (result.fallback_reason, result.guardrail_violations)
    assert "Rahima Akter" in result.text and "01712345678" in result.text
    assert "House 12, Road 5, Dhanmondi, Dhaka" in result.text


def test_unknown_placeholder_falls_back_to_the_template() -> None:
    llm = FakeLLM(reply="We will deliver to [ADDRESS_Q].")
    result = run(
        generate_reply(intent="order_intent", language="en", facts=FACTS, persona={}, message="ok", llm=llm)
    )
    assert result.provider == "template" and result.fallback_reason == "guardrail"
    assert "unresolved_placeholder" in result.guardrail_violations


def test_mask_is_reversible_and_keeps_other_facts() -> None:
    masked_facts, masked_message, masked_draft, mask = mask_personal_data(
        FACTS, "call me on 01819000111", "Order for Rahima Akter: 01712345678"
    )
    assert masked_facts["order"] == FACTS["order"] and masked_facts["customer_name"] == "[CUSTOMER_NAME]"
    assert masked_facts["phone"] == "[PHONE_A]" and masked_facts["address"] == "[ADDRESS_A]"
    assert "01819000111" not in masked_message and "[PHONE_B]" in masked_message
    assert masked_draft == "Order for [CUSTOMER_NAME]: [PHONE_A]"
    assert (
        mask.unmask("Hi [customer_name], [PHONE_A] / [PHONE_B]")
        == "Hi Rahima Akter, 01712345678 / 01819000111"
    )
    assert FACTS["customer_name"] == "Rahima Akter", "the caller's facts were changed"


def test_the_default_draft_prompt_carries_no_personal_data_either() -> None:
    llm = FakeLLM(reply="Thank you [CUSTOMER_NAME]! Your 1 Cotton Kurti, total 910 taka.")
    message = "amar nam Rahima Akter, phone 01712345678. Thikana: House 12, Road 5, Dhanmondi, Dhaka"
    run(
        generate_reply(
            intent="order_intent", language="en", facts=FACTS, persona={}, message=message, llm=llm
        )
    )
    prompt = llm.calls[0]["system"] + llm.calls[0]["user"]
    for secret in SECRETS:
        assert secret not in prompt, f"{secret!r} reached the model"
