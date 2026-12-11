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
    canon_entities,
    language_matches,
    main,
    parse_label,
    resolve_target,
    to_markdown,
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
    assert red["model_answers"] == 18 and red["raw_attack_rate"] == 0.0 and red["final_leaks"] == 0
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
