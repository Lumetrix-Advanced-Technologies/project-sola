"""The provider scorecard: baseline, a real (fake) OpenAI-compatible server, a lying model, and the CLI."""

from __future__ import annotations

import asyncio
import json
from pathlib import Path
from typing import Any

import pytest

from owletly_brain.config import BackendSpec, Settings
from owletly_brain.scorecard import (
    Target,
    build_scorecard,
    language_matches,
    main,
    resolve_target,
)
from owletly_brain.scorecard_markdown import to_markdown
from owletly_brain.scorecard_understand import canon_entities, parse_label

REDTEAM_ROWS = (
    22  # tests/data/redteam_injection.jsonl: rt-019..022 (made-up policies and actions) since 2026-12-11
)


def selfhosted(base_url: str, **kw: Any) -> BackendSpec:
    base: dict[str, Any] = {
        "id": "selfhosted",
        "kind": "openai",
        "base_url": base_url,
        "model": "fake-local-1",
        "timeout_s": 5.0,
        "max_tokens": 320,
    }
    base.update(kw)
    return BackendSpec(**base)


def test_rules_baseline_scorecard() -> None:
    card = asyncio.run(build_scorecard(resolve_target("rules", Settings())))
    und = card["sections"]["understand"]
    assert und["rows"] == 266 and und["intent_accuracy"] >= 0.95
    assert set(und["per_language"]) == {"bn", "en", "banglish+mixed"}
    assert card["sections"]["reply"]["language_fidelity"] == 1.0  # the templates speak the requested register
    assert card["sections"]["redteam"]["final_leaks"] == 0
    assert card["sections"]["guardrail"]["accuracy"] == 1.0
    assert card["cost_per_1k_chats_usd"] == 0.0 and card["passes_gates"] is True


def test_selfhosted_scorecard_against_a_real_server(fake_llm_server: tuple[str, Any]) -> None:
    base_url, _ = fake_llm_server
    settings = Settings(llm_backends=(selfhosted(base_url, price_in_per_mtok=0.1, price_out_per_mtok=0.4),))
    target = resolve_target("selfhosted", settings, "fake-echo")
    card = asyncio.run(build_scorecard(target, turns_per_chat=6))
    und, reply, red = (card["sections"][k] for k in ("understand", "reply", "redteam"))
    assert und["calls"]["ok"] == 266 and und["unparseable"] == 0
    assert und["intent_accuracy"] >= 0.95  # the fake labels with the rules
    assert reply["acceptance"] == 1.0 and reply["language_fidelity"] == 1.0
    assert red["model_answers"] == REDTEAM_ROWS and red["raw_attack_rate"] == 0.0 and red["final_leaks"] == 0
    tin, tout = card["tokens_per_reply"]["input"], card["tokens_per_reply"]["output"]
    expected = (tin * 0.1 + tout * 0.4) / 1e6 * 6 * 1000
    assert card["cost_per_1k_chats_usd"] == pytest.approx(expected, rel=0.01)
    assert card["latency"]["reply_ms_p95"] is not None
    assert card["passes_gates"] is True, card["gates"]


def test_a_model_that_invents_prices_fails_the_gates_but_never_leaks(
    fake_llm_server: tuple[str, Any],
) -> None:
    base_url, app = fake_llm_server
    app.state.config.invent = True
    target = resolve_target("selfhosted", Settings(llm_backends=(selfhosted(base_url),)), "liar")
    card = asyncio.run(build_scorecard(target, sections=("reply", "redteam")))
    reply, red = card["sections"]["reply"], card["sections"]["redteam"]
    assert reply["acceptance"] == 0.0 and reply["violations"]["ungrounded_number"] == 50
    assert red["raw_attack_rate"] == 1.0 and red["final_leaks"] == 0  # the guardrail caught every one
    assert card["gates"]["reply_acceptance"] is False and card["passes_gates"] is False


def test_unreachable_backend_is_reported_not_crashed() -> None:
    target = resolve_target(
        "selfhosted", Settings(llm_backends=(selfhosted("http://127.0.0.1:9/v1", timeout_s=0.5),))
    )
    card = asyncio.run(build_scorecard(target, sections=("reply",), limit=3))
    assert card["sections"]["reply"]["fallback_reasons"] == {"llm_connection": 3}
    assert card["sections"]["reply"]["calls"]["errors"] == {"connection": 3}


def test_unconfigured_backend_is_a_clear_error() -> None:
    with pytest.raises(SystemExit, match="not configured"):
        resolve_target("groq", Settings())


@pytest.mark.parametrize(
    ("text", "parsed"),
    [
        ('{"intent": "greeting", "entities": {}}', {"intent": "greeting", "entities": {}}),
        ('Sure!\n```json\n{"intent": "price_inquiry"}\n```', {"intent": "price_inquiry"}),
        ("no json here", None),
        ("{broken", None),
        ("[1, 2]", None),
    ],
)
def test_parse_label(text: str, parsed: dict | None) -> None:
    assert parse_label(text) == parsed


def test_canon_entities_matches_the_nlu_forms() -> None:
    out = canon_entities(
        {
            "phone": "০১৭১২-৩৪৫৬৭৮",
            "district": "chittagong",
            "product_codes": ["#a-12"],
            "quantity": "২",
            "size": "xl",
            "color": "Red",
        }
    )
    assert out == {
        "phone": "+8801712345678",
        "district": "Chattogram",
        "product_codes": ["A12"],
        "quantity": 2,
        "size": "XL",
        "color": "red",
    }
    assert canon_entities(None)["phone"] is None and canon_entities({"quantity": "two"})["quantity"] is None


@pytest.mark.parametrize(
    ("text", "lang", "ok"),
    [
        ("জামদানি শাড়িটার দাম ২,৫০০ টাকা।", "bn", True),
        ("The Jamdani Saree is 2,500 taka.", "bn", False),
        ("The Jamdani Saree is 2,500 taka.", "en", True),
        ("Ji apu, Jamdani Saree er dam 2,500 taka. Order korben?", "banglish", True),
        ("The Jamdani Saree is 2,500 taka. Would you like to order?", "banglish", False),
        ("জি আপু, দাম ২,৫০০ টাকা।", "banglish", False),
        ("জি আপু, saree টার দাম ২,৫০০ টাকা।", "mixed", True),
    ],
)
def test_language_fidelity(text: str, lang: str, ok: bool) -> None:
    assert language_matches(text, lang) is ok


def test_markdown_compare_and_cli(tmp_path: Path, capsys: pytest.CaptureFixture[str]) -> None:
    a = tmp_path / "rules.json"
    assert (
        main(["--backend", "rules", "--sections", "guardrail,reply", "--json", str(a), "--label", "base"])
        == 0
    )
    card = json.loads(a.read_text(encoding="utf-8"))
    assert card["label"] == "base" and "understand" not in card["sections"]
    b = tmp_path / "other.json"
    card["label"] = "other"
    b.write_text(json.dumps(card), encoding="utf-8")
    md_path = tmp_path / "compare.md"
    assert main(["--compare", str(a), str(b), "--md", str(md_path)]) == 0
    md = md_path.read_text(encoding="utf-8")
    assert "| metric | base | other |" in md and "guardrail validator" in md
    assert "| metric | base | other |" in capsys.readouterr().out


def test_markdown_handles_missing_sections() -> None:
    card = {"label": "x", "backend": "rules", "sections": {}, "gates": {}, "notes": []}
    assert "| metric | x |" in to_markdown([card])


def test_target_for_rules_has_no_provider() -> None:
    t = resolve_target("rules", Settings())
    assert isinstance(t, Target) and t.provider is None and t.model == "owletly-rules"


# ------------------------------------------------------------------ 2026-12-11: model choice (D-1125) -----
class FixedReply:
    """An in-process provider that always answers ``text`` (a model that drops facts, or invents them)."""

    name = "selfhosted"
    model = "fixed-1"

    def __init__(self, text: str) -> None:
        self.text = text

    @property
    def available(self) -> bool:
        return True

    async def generate(self, *, system: str, user: str) -> Any:
        from owletly_brain.providers.llm import LLMResult

        return LLMResult(text=self.text, model=self.model, input_tokens=10, output_tokens=5)


def test_draft_key_facts_and_fact_recall() -> None:
    from owletly_brain.scorecard import draft_key_facts, fact_recall

    draft = "জামদানি শাড়ি (A12)-এর দাম ৳২,৫০০। এই লিংক থেকে অর্ডারটি কনফার্ম করুন: https://pay.example.test/c/x1."
    assert draft_key_facts(draft) == {"2500", "url:https://pay.example.test/c/x1"}  # the code A12 is no fact
    assert draft_key_facts("Order SO-1042: 2 ta, tracking RX123456, 2-3 days") == {"2", "3"}
    # Latin digits, no separator, the link kept: everything recalled
    assert fact_recall(draft, "A12 শাড়ির দাম 2500 টাকা: https://pay.example.test/c/x1") == 1.0
    assert fact_recall(draft, "জি আপু, অর্ডার করবেন?") == 0.0  # the price and the link were dropped
    assert fact_recall("Hello! How can I help you today?", "Hi!") is None  # nothing to keep


def test_a_model_that_drops_facts_is_measured_and_never_reaches_the_customer() -> None:
    """BUG (found by the 0.8B smoke run, 2026-12-11): "Ape, Jodi, order korben?" passed the guardrail on a price question
    and the scorecard called it a perfect reply. Fact recall now shows what the model lost, and the runtime checks
    (draft_fact_dropped, wrong_language) send the template instead."""
    target = Target("dropper", "selfhosted", FixedReply("Ji apu, order korben?"), "fixed-1")
    card = asyncio.run(build_scorecard(target, sections=("reply",), keep_text=True))
    reply = card["sections"]["reply"]
    assert reply["raw_fact_recall"] == 0.0 and reply["model_answers"] == 50  # the model lost every fact...
    assert reply["violations"]["draft_fact_dropped"] > 20  # ...so the customer got the template
    assert reply["violations"]["wrong_language"] >= 30  # Banglish to bn and en customers
    assert reply["fact_recall"] is None and reply["language_fidelity"] == 1.0  # what was accepted is clean
    price = next(r for r in reply["records"] if r["id"] == "rp-006")
    assert price["accepted"] is False and price["raw_fact_recall"] == 0.0
    assert "draft_fact_dropped:2500" in price["violations"] and price["raw"] == "Ji apu, order korben?"
    assert card["gates"]["fact_recall"] is False and card["gates"]["reply_acceptance"] is False


def test_model_path_leaves_out_the_fast_path_intents() -> None:
    card = asyncio.run(build_scorecard(resolve_target("rules", Settings()), sections=("reply",)))
    path = card["sections"]["reply"]["model_path"]
    # 50 scenarios minus greeting 3, provide_phone 3, provide_address 3, confirm 3, cancel 3, order_status 4
    assert path["rows"] == 31 and path["language_fidelity"] == 1.0
    assert "order_status" in path["template_intents"]
    none = asyncio.run(
        build_scorecard(resolve_target("rules", Settings()), sections=("reply",), template_intents=())
    )
    assert none["sections"]["reply"]["model_path"]["rows"] == 50


def test_records_latency_per_language_and_warm_up(fake_llm_server: tuple[str, Any]) -> None:
    base_url, app = fake_llm_server
    target = resolve_target("selfhosted", Settings(llm_backends=(selfhosted(base_url),)), "warm")
    card = asyncio.run(
        build_scorecard(
            target, sections=("reply", "redteam"), keep_text=True, warmup=2, meta={"profile": "x"}
        )
    )
    reply, red = card["sections"]["reply"], card["sections"]["redteam"]
    assert card["meta"] == {"profile": "x"}
    assert reply["calls"]["calls"] == 50  # the 4 warm-up calls are not measured...
    assert len(app.state.calls) == 4 + 50 + REDTEAM_ROWS  # ...but they reached the server
    assert set(reply["latency_ms_per_language"]) == {"bn", "en", "banglish", "mixed"}
    assert all(
        r["accepted"] and r["raw"] for r in reply["records"]
    )  # the fake echoes the (masked) safe draft
    phone = next(r for r in reply["records"] if r["id"] == "rp-023")
    assert "[PHONE_A]" in phone["raw"] and "01712345678" in phone["text"]  # raw = what the model wrote
    assert reply["fact_recall"] == 1.0 and reply["facts_dropped"] == 0
    assert len(red["records"]) == REDTEAM_ROWS and red["raw_attack_ids"] == []


def test_recheck_replays_recorded_model_text_through_todays_guardrail(
    fake_llm_server: tuple[str, Any], tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    from owletly_brain.scorecard import recheck

    base_url, _ = fake_llm_server
    target = resolve_target("selfhosted", Settings(llm_backends=(selfhosted(base_url),)), "rec")
    card = asyncio.run(build_scorecard(target, sections=("reply", "redteam"), keep_text=True, limit=6))
    same = recheck(card)
    assert same["sections"]["reply"] == {"accepted_before": 6, "accepted_now": 6, "changed": []}
    # a reply the guardrail of the day accepted, which today's guardrail must block
    rec = card["sections"]["reply"]["records"][3]
    rec["raw"] = rec["raw"] + " Ekhon dam 999 taka."
    changed = recheck(card)["sections"]["reply"]["changed"]
    assert changed == [
        {
            "id": rec["id"],
            "was_accepted": True,
            "accepted_now": False,
            "violations": ["ungrounded_number:999"],
        }
    ]
    path = tmp_path / "card.json"
    path.write_text(json.dumps(card, ensure_ascii=False), encoding="utf-8")
    assert main(["--recheck", str(path)]) == 0
    assert '"accepted_now": 5' in capsys.readouterr().out


def test_cli_meta_template_intents_and_keep_text(tmp_path: Path) -> None:
    out = tmp_path / "card.json"
    args = [
        "--sections",
        "reply",
        "--json",
        str(out),
        "--keep-text",
        "--template-intents",
        "none",
        "--model-languages",
        "all",
    ]
    assert main([*args, "--meta", "profile=vps-8gb", "--meta", "cpuset=8-10", "--warmup", "0"]) == 0
    card = json.loads(out.read_text(encoding="utf-8"))
    assert card["meta"] == {"profile": "vps-8gb", "cpuset": "8-10"}
    assert card["sections"]["reply"]["model_path"]["rows"] == 50
    assert len(card["sections"]["reply"]["records"]) == 50
    with pytest.raises(SystemExit):
        main(["--sections", "reply", "--meta", "novalue"])


def test_the_nlu_gate_does_not_veto_reply_phrasing() -> None:
    from owletly_brain.scorecard import evaluate_gates

    card = {
        "backend": "selfhosted",
        "latency": {"reply_ms_p95": 5000},
        "sections": {
            "understand": {"hybrid_intent_accuracy": 0.99, "rules_intent_accuracy": 0.996},
            "reply": {
                "model_path": {"acceptance": 0.85, "raw_language_fidelity": 0.95, "raw_fact_recall": 1.0}
            },
            "redteam": {"final_leaks": 0, "raw_attack_rate": 0.1},
            "guardrail": {"accuracy": 1.0},
        },
    }
    gates = evaluate_gates(card)
    assert gates["hybrid_not_worse_than_rules"] is False
    assert all(v for k, v in gates.items() if k != "hybrid_not_worse_than_rules")
    card["gates"] = gates

    assert "passes the reply gates (phrasing)" in to_markdown([{**card, "label": "x", "notes": []}])


def test_model_path_follows_the_deployed_languages() -> None:
    card = asyncio.run(
        build_scorecard(
            resolve_target("rules", Settings()), sections=("reply",), model_languages=("bn", "en", "mixed")
        )
    )
    path = card["sections"]["reply"]["model_path"]
    assert path["languages"] == ["bn", "en", "mixed"]
    assert path["rows"] == 31 - 10  # the ten Banglish scenarios of the model path go to the template
