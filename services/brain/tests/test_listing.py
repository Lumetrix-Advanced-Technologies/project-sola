"""AI listing writer: POST /v1/listing/write — limits per channel, English + Bangla, deterministic fallback and the
facts-only guardrail on LLM output."""

from __future__ import annotations

import json

from owletly_brain.listing import LIMITS, Draft, check_facts, clip, template_draft
from owletly_brain.providers.llm import LLMError

from .conftest import FakeLLM

PRODUCT = {
    "name": "Cotton Panjabi",
    "name_bn": "সুতি পাঞ্জাবি",
    "description": "<p>Hand-stitched cotton panjabi for Eid. Breathable fabric.</p>",
    "sku": "PJ-12",
    "brand": "Aarong",
    "category": "Men > Panjabi",
    "attributes": {"material": "Cotton", "color": "White", "supplier_offer": "x-1"},
    "variants": [
        {"label": "M", "attributes": {"size": "M"}},
        {"label": "L", "attributes": {"size": "L"}},
        {"label": "XL", "attributes": {"size": "XL"}},
    ],
}

ALL = ["shopify", "woocommerce", "daraz", "amazon", "meta_catalog", "google_merchant", "whop"]


def body(**kw):
    out = {"product": PRODUCT, "channels": ALL, "languages": ["en", "bn"]}
    out.update(kw)
    return out


def test_deterministic_drafts_for_every_channel_and_language(client) -> None:
    r = client.post("/v1/listing/write", json=body())
    assert r.status_code == 200, r.text
    res = r.json()
    assert res["provider"] == "template" and res["fallback_reason"] is None
    assert len(res["drafts"]) == len(ALL) * 2
    for d in res["drafts"]:
        lim = LIMITS[d["channel"]]
        assert 0 < len(d["title"]) <= lim.title
        assert len(d["bullets"]) <= lim.bullets and all(len(b) <= lim.bullet for b in d["bullets"])
        assert len(d["description"]) <= lim.description
        assert "<" not in d["description"]  # HTML is stripped from the facts
        assert "supplier_offer" not in d["attributes"]  # internal attributes never reach a channel
        assert d["category_hint"] == "Men > Panjabi"
    en = next(d for d in res["drafts"] if d["channel"] == "shopify" and d["language"] == "en")
    assert en["title"].startswith("Aarong Cotton Panjabi") and "White" in en["title"]
    assert "Material: Cotton" in en["bullets"] and "Available sizes: M, L, XL" in en["bullets"]
    bn = next(d for d in res["drafts"] if d["channel"] == "daraz" and d["language"] == "bn")
    assert "সুতি পাঞ্জাবি" in bn["title"] and "উপাদান: Cotton" in bn["bullets"]
    assert any(w.startswith("bn_translation_unavailable") for w in bn["warnings"])


def test_titles_respect_the_shortest_limits_and_channel_rules(client) -> None:
    long = dict(PRODUCT, name="SUPER " + "Premium handloom cotton panjabi with embroidery " * 6 + "!?")
    res = client.post("/v1/listing/write", json=body(product=long, languages=["en"])).json()
    by = {d["channel"]: d for d in res["drafts"]}
    assert len(by["google_merchant"]["title"]) <= 150 and len(by["daraz"]["title"]) <= 150
    assert len(by["whop"]["title"]) <= 100
    assert "!" not in by["amazon"]["title"] and "?" not in by["amazon"]["title"]
    assert "SUPER" not in by["google_merchant"]["title"]  # Google / Meta refuse all-caps words
    assert any(w.startswith("title_shortened") for w in by["google_merchant"]["warnings"])


def test_clip_cuts_at_a_word_boundary() -> None:
    assert clip("one two three four", 9) == "one two"
    assert clip("short", 10) == "short"


def test_validation_errors(client) -> None:
    r = client.post("/v1/listing/write", json=body(channels=["ebay"]))
    assert r.status_code == 400 and r.json()["code"] == "validation_failed"
    r = client.post("/v1/listing/write", json={"product": {"name": ""}, "channels": ["shopify"]})
    assert r.status_code == 400


def test_llm_mode_without_provider_is_501(client) -> None:
    r = client.post("/v1/listing/write", json=body(mode="llm"))
    assert r.status_code == 501 and r.json()["code"] == "provider_not_configured"


def _llm_reply(overrides: dict | None = None) -> str:
    overrides = overrides or {}
    drafts = []
    for ch in ["shopify", "amazon"]:
        for lang in ["en", "bn"]:
            d = {
                "channel": ch,
                "language": lang,
                "title": "Aarong White Cotton Panjabi" if lang == "en" else "আড়ং সাদা সুতি পাঞ্জাবি",
                "bullets": ["Breathable cotton fabric", "Hand-stitched for Eid"],
                "description": "A hand-stitched white cotton panjabi from Aarong, in sizes M, L and XL.",
                "category_hint": "Men > Panjabi",
            }
            d.update(overrides.get((ch, lang), {}))
            drafts.append(d)
    return "```json\n" + json.dumps({"drafts": drafts}, ensure_ascii=False) + "\n```"


def test_llm_drafts_pass_the_facts_guardrail(make_client) -> None:
    llm = FakeLLM(reply=_llm_reply())
    c = make_client(llm=llm)
    res = c.post("/v1/listing/write", json=body(channels=["shopify", "amazon"])).json()
    assert res["provider"] == "fake" and res["model"] == "fake-model-1" and res["fallback_reason"] is None
    assert {d["title"] for d in res["drafts"]} == {"Aarong White Cotton Panjabi", "আড়ং সাদা সুতি পাঞ্জাবি"}
    prompt = json.loads(llm.calls[0]["user"])
    assert prompt["limits"]["amazon"]["title"] == 200 and prompt["product"]["sku"] == "PJ-12"
    assert "Never mention prices" in llm.calls[0]["system"]


def test_llm_drafts_inventing_facts_fall_back_to_the_template(make_client) -> None:
    bad = {
        ("shopify", "en"): {"description": "Only ৳1,250! 100% silk, 2 year warranty."},
        ("amazon", "bn"): {"bullets": ["৫০০ টাকা ছাড়"]},
    }
    c = make_client(llm=FakeLLM(reply=_llm_reply(bad)))
    res = c.post("/v1/listing/write", json=body(channels=["shopify", "amazon"])).json()
    assert res["fallback_reason"] == "guardrail"
    v = " ".join(res["guardrail_violations"])
    assert "shopify/en:number_not_in_facts" in v and "amazon/bn:" in v
    by = {(d["channel"], d["language"]): d for d in res["drafts"]}
    assert "৳" not in by[("shopify", "en")]["description"]
    assert "ai_draft_rejected" in " ".join(by[("shopify", "en")]["warnings"])
    assert by[("shopify", "bn")]["title"] == "আড়ং সাদা সুতি পাঞ্জাবি"  # the clean AI drafts are kept


def test_llm_failure_or_garbage_falls_back(make_client) -> None:
    for llm, reason in [
        (FakeLLM(error=LLMError("rate_limited")), "llm_rate_limited"),
        (FakeLLM(reply="no json here"), "llm_unparseable"),
    ]:
        res = make_client(llm=llm).post("/v1/listing/write", json=body(channels=["daraz"])).json()
        assert res["provider"] == "template" and res["fallback_reason"] == reason
        assert len(res["drafts"]) == 2


def test_check_facts_rules() -> None:
    d = template_draft(PRODUCT, "shopify", "en")
    assert check_facts(PRODUCT, d) == []
    d2 = Draft(
        channel="shopify",
        language="en",
        title="Cotton Panjabi",
        description="Visit www.example.com or call now",
    )
    assert "link_or_contact" in check_facts(PRODUCT, d2)
    d3 = Draft(channel="shopify", language="en", title="Cotton Panjabi on SALE, free shipping")
    assert {"claim:sale", "claim:free shipping"} <= set(check_facts(PRODUCT, d3))
