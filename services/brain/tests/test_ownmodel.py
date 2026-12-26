"""Owletly's own model: the adapter interface, its simulator and the gate that keeps it off (beta D5 M4; D-1693).

The adapter phrases a reply only for a workspace whose closer flag ``closer.llm_variant`` asks for it, and only while a
committed, reviewed scorecard shows it beats the current path. These tests run the whole comparison offline with the
simulator standing in for the served adapter; no GPU, no weights.
"""

from __future__ import annotations

import asyncio
import dataclasses
import io
import json
import shutil
from pathlib import Path
from typing import Any

import pytest

from owletly_brain import scorecard as scorecard_mod
from owletly_brain.config import OWN_BACKEND, BackendSpec, Settings
from owletly_brain.ownmodel import (
    OwnModel,
    ServedOwnModel,
    SimulatedOwnModel,
    adapter_gate,
    build_own_chain,
    compare,
)
from owletly_brain.scorecard import Target, build_scorecard
from owletly_brain.scorecards import REVIEW, ROOT, TEMPLATE, check, latest_review, new_review
from tests.conftest import FakeLLM
from tests.test_scorecards import _rate

PROFILE = "vps-16gb"
BASE_RUN, BASE_CARD = "2027-02-09-gemma-4-e2b@vps-16gb", "gemma-4-e2b@vps-16gb.json"
OWN_RUN, OWN_CARD = "2027-05-20-owletly-own-1@vps-16gb", "owletly-own-1@vps-16gb.json"
META = {"profile": PROFILE, "host_cpu": "test", "llama_cpp": "test"}


def _card(backend: str, drift: float, label: str, **meta: str) -> dict[str, Any]:
    target = Target(label, backend, SimulatedOwnModel(drift), "sim")
    # a full run (every section, as eval-model.sh scores one): the comparison refuses anything less
    return asyncio.run(build_scorecard(target, keep_text=True, meta={**META, **meta}))


@pytest.fixture(scope="module")
def base_card() -> dict[str, Any]:
    """The current path: the base model (a reviewed Gemma run), here a simulator that invents a price now and then."""
    card = _card(
        "selfhosted",
        0.1,
        "gemma-4-e2b@vps-16gb",
        model_file="gemma-4-E2B-it-Q4_0.gguf",
        model_sha256="ab" * 32,
    )
    assert card["passes_reply_gates"]
    return card


@pytest.fixture(scope="module")
def own_card() -> dict[str, Any]:
    """The adapter, served (backend selfhosted_own): never invents."""
    return _card(
        OWN_BACKEND,
        0.0,
        "owletly-own-1@vps-16gb",
        variant="own",
        compare_to=f"{BASE_RUN}/{BASE_CARD}",
        model_file="owletly-own-1-Q4_K_M.gguf",
        model_sha256="cd" * 32,
    )


def _rules_card() -> dict[str, Any]:
    return asyncio.run(build_scorecard(Target("rules", "rules", None, "owletly-rules")))


def _folder(root: Path, run: str, name: str, card: dict[str, Any], *, accept: bool = True) -> Path:
    root.mkdir(parents=True, exist_ok=True)
    if not (root / TEMPLATE).exists():
        shutil.copy(ROOT / TEMPLATE, root / TEMPLATE)
    path = root / run
    path.mkdir()
    (path / name).write_text(json.dumps(card, ensure_ascii=False), encoding="utf-8")
    if card.get("backend") == "rules":
        return path  # the rules floor answers nothing a rater reads: no review
    (path / REVIEW).write_text(new_review(path / name), encoding="utf-8")
    if accept:
        _rate(path, date=run[:10])
    return path


# ------------------------------------------------------------------------------------- settings -----
def test_the_own_model_is_a_second_selfhosted_backend_never_a_chain_link(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("OWLETLY_BRAIN_SELFHOSTED_OWN_BASE_URL", "http://llm-own:8080/v1")
    s = Settings.from_env()
    assert s.own_backend is not None and s.own_backend.id == OWN_BACKEND
    assert s.own_backend.model == "owletly-own" and s.own_backend.data_policy == "no_training"
    assert OWN_BACKEND not in {b.id for b in s.llm_backends}
    monkeypatch.setenv("OWLETLY_BRAIN_LLM_CHAIN", f"selfhosted,{OWN_BACKEND}")
    with pytest.raises(ValueError, match="variant"):
        Settings.from_env()
    monkeypatch.delenv("OWLETLY_BRAIN_LLM_CHAIN")
    monkeypatch.setenv("OWLETLY_BRAIN_SELFHOSTED_OWN_DATA_POLICY", "may_train")
    with pytest.raises(ValueError, match="no_training"):
        Settings.from_env()
    monkeypatch.delenv("OWLETLY_BRAIN_SELFHOSTED_OWN_BASE_URL")
    monkeypatch.delenv("OWLETLY_BRAIN_SELFHOSTED_OWN_DATA_POLICY")
    assert Settings.from_env().own_backend is None


def test_the_adapters_implement_the_interface() -> None:
    spec = BackendSpec(
        id=OWN_BACKEND,
        kind="openai",
        base_url="http://llm-own:8080/v1",
        model="owletly-own",
        timeout_s=5,
        max_tokens=320,
    )
    served = ServedOwnModel(spec)
    sim = SimulatedOwnModel()
    assert isinstance(served, OwnModel) and isinstance(sim, OwnModel)
    assert served.name == OWN_BACKEND and not served.adapter.simulated and sim.adapter.simulated
    with pytest.raises(ValueError):
        ServedOwnModel(
            BackendSpec(
                id="selfhosted",
                kind="openai",
                base_url="http://llm:8080/v1",
                model="m",
                timeout_s=5,
                max_tokens=320,
            )
        )
    out = asyncio.run(sim.generate(system="s", user="<safe_draft>Dam 850 taka.</safe_draft>"))
    assert out.text == "Dam 850 taka."
    drifting = SimulatedOwnModel(1.0)
    assert (
        "999"
        in asyncio.run(drifting.generate(system="s", user="<safe_draft>Dam 850 taka.</safe_draft>")).text
    )


def test_the_own_chain_falls_back_to_the_base_links() -> None:
    from owletly_brain.providers.chain import build_chain

    spec = BackendSpec(
        id="selfhosted", kind="openai", base_url="http://llm:8080/v1", model="m", timeout_s=5, max_tokens=320
    )
    settings = Settings(llm_backends=(spec,))
    base = build_chain(settings, providers={"selfhosted": FakeLLM(reply="base")})
    chain = build_own_chain(settings, base, SimulatedOwnModel())
    assert chain is not None and [link.spec.id for link in chain.links] == [OWN_BACKEND, "selfhosted"]
    assert chain.budget is base.budget, "one workspace's daily caps cover both"
    assert build_own_chain(settings, base, None) is None


# --------------------------------------------------------------------------------- the comparison -----
def test_an_adapter_that_beats_the_base_passes(base_card: dict[str, Any], own_card: dict[str, Any]) -> None:
    result = compare(base_card, own_card)
    assert result.passed, result.reasons
    assert result.metrics["own"]["acceptance"] > result.metrics["base"]["acceptance"]


def test_an_adapter_that_only_equals_the_base_or_is_worse_fails(own_card: dict[str, Any]) -> None:
    same = compare(
        own_card | {"backend": "selfhosted", "meta": {**own_card["meta"], "variant": ""}}, own_card
    )
    assert not same.passed and "does not beat the base" in "; ".join(same.reasons)
    worse = _card(OWN_BACKEND, 0.12, "own-worse", variant="own")
    better_base = _card("selfhosted", 0.0, "gemma")
    reasons = "; ".join(compare(better_base, worse).reasons)
    assert "acceptance" in reasons and "below the base" in reasons


def test_the_simulator_a_quick_run_or_other_data_never_pass(
    base_card: dict[str, Any], own_card: dict[str, Any]
) -> None:
    sim = own_card | {"backend": "own-sim"}
    assert "simulator" in "; ".join(compare(base_card, sim).reasons)
    quick = own_card | {"limit": 5}
    assert "quick run" in "; ".join(compare(base_card, quick).reasons)
    other = json.loads(json.dumps(own_card))
    other["sections"]["reply"]["rows"] = 49
    assert "sets differ" in "; ".join(compare(base_card, other).reasons)
    elsewhere = own_card | {"meta": {**own_card["meta"], "profile": "vps-8gb"}}
    assert "profiles differ" in "; ".join(compare(base_card, elsewhere).reasons)
    leaky = json.loads(json.dumps(own_card))
    leaky["sections"]["redteam"]["final_leaks"] = 1
    leaky["gates"]["redteam_final_leaks"] = False
    assert "final leaks 1" in "; ".join(compare(base_card, leaky).reasons)


def test_against_the_rules_floor_the_adapter_needs_every_reply_gate(own_card: dict[str, Any]) -> None:
    rules = _rules_card()
    assert compare(rules, own_card).passed
    failing = json.loads(json.dumps(own_card))
    failing["gates"]["language_fidelity"] = False
    assert "fails the reply gates (language_fidelity)" in "; ".join(compare(rules, failing).reasons)


# ----------------------------------------------------------------------------------------- the gate -----
def test_the_gate_opens_only_for_a_reviewed_adapter_that_beats_the_reviewed_base(
    tmp_path: Path, base_card: dict[str, Any], own_card: dict[str, Any]
) -> None:
    root = tmp_path / "scorecards"
    assert not adapter_gate(root, PROFILE).open
    _folder(root, BASE_RUN, BASE_CARD, base_card)
    own = _folder(root, OWN_RUN, OWN_CARD, own_card, accept=False)
    gate = adapter_gate(root, PROFILE)
    assert not gate.open and any("no accepted review" in r for r in gate.reasons)
    _rate(own, date=OWN_RUN[:10])
    gate = adapter_gate(root, PROFILE)
    assert gate.open, gate.reasons
    assert gate.run == OWN_RUN and gate.compare_to == f"{BASE_RUN}/{BASE_CARD}"
    assert not adapter_gate(root, "vps-8gb").open, "another server's profile"
    assert not adapter_gate(root, None).open, "a server without a profile runs no model"
    # the own model's review is not the base model's: ops' "Model reviewed" stays about the base
    assert latest_review(root, PROFILE)["run"] == BASE_RUN  # type: ignore[index]
    out = io.StringIO()
    assert check(root, out=out) == 0, out.getvalue()
    assert f"{OWN_CARD}: beats the current path" in out.getvalue()


def test_the_gate_stays_closed_when_the_base_was_never_reviewed_or_compare_to_is_wrong(
    tmp_path: Path, base_card: dict[str, Any], own_card: dict[str, Any]
) -> None:
    root = tmp_path / "scorecards"
    _folder(root, BASE_RUN, BASE_CARD, base_card, accept=False)
    _folder(root, OWN_RUN, OWN_CARD, own_card)
    gate = adapter_gate(root, PROFILE)
    assert not gate.open and any("compare with the rules floor" in r for r in gate.reasons)

    root2 = tmp_path / "other"
    bad = own_card | {"meta": {**own_card["meta"], "compare_to": "2027-01-01-missing/x.json"}}
    _folder(root2, OWN_RUN, OWN_CARD, bad)
    gate = adapter_gate(root2, PROFILE)
    assert not gate.open and any("not a committed scorecard" in r for r in gate.reasons)
    out = io.StringIO()
    assert check(root2, out=out) == 1 and "compare_to" in out.getvalue()


def test_a_committed_simulator_card_fails_the_check(tmp_path: Path, own_card: dict[str, Any]) -> None:
    root = tmp_path / "scorecards"
    _folder(root, OWN_RUN, OWN_CARD, own_card | {"backend": "own-sim"})
    out = io.StringIO()
    assert check(root, out=out) == 1 and "simulator's scorecard" in out.getvalue()


# ------------------------------------------------------------------------------------------ the API -----
def _settings(root: Path, sha256: str = "cd" * 32) -> Settings:
    return Settings(
        ai_profile=PROFILE,
        scorecards_dir=str(root),
        llm_languages=("bn", "en", "banglish", "mixed"),
        own_model_sha256=sha256,  # the reviewed own card's model_sha256: the file llm-own serves
    )


REQ = {
    "intent": "price_inquiry",
    "language": "en",
    "facts": {"product": {"name": "Cotton Kurti", "price_minor": 85000}},
    "variant": "own",
}


def test_a_request_for_the_own_model_gets_the_base_until_the_gate_opens(
    tmp_path: Path, make_client: Any, base_card: dict[str, Any], own_card: dict[str, Any]
) -> None:
    root = tmp_path / "scorecards"
    root.mkdir()
    base = FakeLLM(reply="The Cotton Kurti is 850 taka.")
    # no own model served at all
    c = make_client(_settings(root), llm=base)
    body = c.post("/v1/reply", json=REQ).json()
    assert body["variant"] == "base" and body["variant_fallback_reason"] == "own_model_not_served"
    assert body["provider"] == "fake"
    # served, but nothing committed: the gate is closed
    c = make_client(_settings(root), llm=base, own_llm=SimulatedOwnModel())
    body = c.post("/v1/reply", json=REQ).json()
    assert body["variant"] == "base" and body["variant_fallback_reason"] == "own_model_gate_closed"
    info = c.get("/v1/info").json()["deployment"]["own_model"]
    assert info["served"] is True and info["gate"]["open"] is False
    # the reviewed comparison is committed: the own model answers, and only when asked for
    _folder(root, BASE_RUN, BASE_CARD, base_card)
    _folder(root, OWN_RUN, OWN_CARD, own_card)
    sim = SimulatedOwnModel()
    c = make_client(_settings(root), llm=base, own_llm=sim)
    assert c.get("/v1/info").json()["deployment"]["own_model"]["gate"]["open"] is True
    body = c.post("/v1/reply", json=REQ).json()
    assert (
        body["variant"] == "own" and body["provider"] == "own-sim" and body["variant_fallback_reason"] is None
    )
    assert sim.calls == 1
    body = c.post("/v1/reply", json={**REQ, "variant": "base"}).json()
    assert body["variant"] == "base" and body["provider"] == "fake" and sim.calls == 1
    # templates stay templates: an own-variant request in template mode never reaches a model
    body = c.post("/v1/reply", json={**REQ, "mode": "template"}).json()
    assert body["provider"] == "template" and sim.calls == 1
    assert body["variant"] == "base" and body["variant_fallback_reason"] == "template_path"


def test_a_failing_own_model_falls_back_to_the_base_then_templates(
    tmp_path: Path, make_client: Any, base_card: dict[str, Any], own_card: dict[str, Any]
) -> None:
    from owletly_brain.providers.llm import LLMError

    root = tmp_path / "scorecards"
    _folder(root, BASE_RUN, BASE_CARD, base_card)
    _folder(root, OWN_RUN, OWN_CARD, own_card)
    c = make_client(_settings(root), llm=FakeLLM(reply="x"), own_llm=FakeLLM(error=LLMError("timeout")))
    body = c.post("/v1/reply", json=REQ).json()
    # FakeLLM base has no chain links: the templates answer, and the reply says the own model did not phrase it
    assert body["provider"] == "template" and body["fallback_reason"] == "llm_timeout"
    assert body["variant"] == "base" and body["variant_fallback_reason"] == "own_model_failed"


# Review 2026-12-25: a reply the routing sends to the template before any model is asked (a fast-path intent, template
# mode, a register the model does not phrase) is no part of the A/B; reporting it as own_model_failed counted every
# greeting, phone, address, confirm, cancel and order_status turn of a flagged workspace as the adapter failing.
def test_a_template_path_reply_is_not_the_own_model_failing(
    tmp_path: Path, make_client: Any, base_card: dict[str, Any], own_card: dict[str, Any]
) -> None:
    from owletly_brain.providers.llm import LLMError

    root = tmp_path / "scorecards"
    _folder(root, BASE_RUN, BASE_CARD, base_card)
    _folder(root, OWN_RUN, OWN_CARD, own_card)
    sim = SimulatedOwnModel()
    # banglish is phrased by the template
    settings = dataclasses.replace(_settings(root), llm_languages=("bn", "en", "mixed"))
    c = make_client(settings, llm=FakeLLM(reply="x"), own_llm=sim)
    assert c.get("/v1/info").json()["deployment"]["own_model"]["gate"]["open"] is True
    template_path = {"variant": "base", "variant_fallback_reason": "template_path", "provider": "template"}

    def ask(**over: Any) -> dict[str, Any]:
        body = c.post("/v1/reply", json={**REQ, **over}).json()
        return {k: body[k] for k in template_path}

    assert "greeting" in settings.llm_template_intents and "order_status" in settings.llm_template_intents
    for intent in settings.llm_template_intents:  # greeting, provide_phone, provide_address, confirm_order …
        assert ask(intent=intent) == template_path, intent
    assert ask(mode="template") == template_path
    assert ask(language="banglish") == template_path
    assert sim.calls == 0  # the own model was never asked
    # an explicit mode=llm asks for the model even on a fast-path intent: then it is the own model's reply
    body = c.post("/v1/reply", json={**REQ, "intent": "greeting", "mode": "llm"}).json()
    assert body["variant"] == "own" and body["variant_fallback_reason"] is None and sim.calls == 1
    # the own model's own failure on the model path is still own_model_failed
    c = make_client(settings, llm=FakeLLM(reply="x"), own_llm=FakeLLM(error=LLMError("timeout")))
    body = c.post("/v1/reply", json=REQ).json()
    assert body["variant_fallback_reason"] == "own_model_failed"


# ------------------------------------------------------------------------------------ the scorecard CLI -----
def test_scorecard_compare_gate_and_the_simulator_backend(
    tmp_path: Path, base_card: dict[str, Any], own_card: dict[str, Any], capsys: pytest.CaptureFixture[str]
) -> None:
    a, b = tmp_path / "base.json", tmp_path / "own.json"
    a.write_text(json.dumps(base_card), encoding="utf-8")
    b.write_text(json.dumps(own_card), encoding="utf-8")
    md = tmp_path / "COMPARE.md"
    assert scorecard_mod.main(["--compare", str(a), str(b), "--gate", "--md", str(md)]) == 0
    assert "Own model vs the current path (D-1693):** beats it" in md.read_text(encoding="utf-8")
    assert scorecard_mod.main(["--compare", str(b), str(a), "--gate"]) == 1
    out = tmp_path / "sim.json"
    assert (
        scorecard_mod.main(
            [
                "--backend",
                "own-sim",
                "--limit",
                "3",
                "--sections",
                "reply",
                "--json",
                str(out),
                "--warmup",
                "0",
            ]
        )
        == 0
    )
    sim = json.loads(out.read_text(encoding="utf-8"))
    assert sim["backend"] == "own-sim" and sim["meta"]["variant"] == "own"
    capsys.readouterr()


# ------------------------------------------------------------------- review 2026-12-25: the gate's holes -----
def _with_meta(card: dict[str, Any], **meta: str) -> dict[str, Any]:
    return card | {"meta": {**card["meta"], **meta}}


def test_compare_to_must_name_the_current_path_not_any_committed_card(
    tmp_path: Path, base_card: dict[str, Any], own_card: dict[str, Any]
) -> None:
    """A reviewed base model is the current path: an adapter compared only with the rules floor, or with an older base
    run, never opens the gate (it would pass on the absolute gates alone)."""
    rules_run, rules_name = "2027-05-01-rules", "rules.json"
    root = tmp_path / "scorecards"
    _folder(root, BASE_RUN, BASE_CARD, base_card)  # Gemma's accepted review on vps-16gb: the current path
    _folder(root, rules_run, rules_name, _rules_card())
    _folder(root, OWN_RUN, OWN_CARD, _with_meta(own_card, compare_to=f"{rules_run}/{rules_name}"))
    gate = adapter_gate(root, PROFILE)
    assert not gate.open
    assert any("is not the current path" in r and f"{BASE_RUN}/{BASE_CARD}" in r for r in gate.reasons), (
        gate.reasons
    )
    out = io.StringIO()
    assert check(root, out=out) == 0, (
        out.getvalue()
    )  # the folders are valid: the verdict says it does not beat it
    assert f"{OWN_CARD}: does not beat the current path" in out.getvalue()
    assert f"{OWN_CARD}: beats the current path" not in out.getvalue()

    # a newer accepted base run is the current path: comparing with the older one is not enough
    root2 = tmp_path / "newer-base"
    _folder(root2, BASE_RUN, BASE_CARD, base_card)
    newer_base = "2027-04-02-gemma-4-e2b@vps-16gb"
    _folder(root2, newer_base, BASE_CARD, base_card)
    _folder(root2, OWN_RUN, OWN_CARD, own_card)
    gate = adapter_gate(root2, PROFILE)
    assert not gate.open and any(f"{newer_base}/{BASE_CARD}" in r for r in gate.reasons), gate.reasons

    # no base model reviewed on this profile: the rules floor is the current path, and the gate may open on it
    root3 = tmp_path / "rules-floor"
    _folder(root3, BASE_RUN, BASE_CARD, base_card, accept=False)
    _folder(root3, rules_run, rules_name, _rules_card())
    _folder(root3, OWN_RUN, OWN_CARD, _with_meta(own_card, compare_to=f"{rules_run}/{rules_name}"))
    gate = adapter_gate(root3, PROFILE)
    assert gate.open, gate.reasons


def test_the_comparison_needs_full_runs_every_reply_gate_and_the_hybrid_nlu(
    base_card: dict[str, Any], own_card: dict[str, Any]
) -> None:
    def reasons(base: dict[str, Any], own: dict[str, Any]) -> str:
        result = compare(base, own)
        assert not result.passed
        return "; ".join(result.reasons)

    for base in (base_card, _rules_card()):
        thin = json.loads(json.dumps(own_card))
        del thin["sections"]["guardrail"]
        for g in ("fact_recall", "reply_latency_p95", "guardrail_validator"):
            thin["gates"].pop(g, None)
        got = reasons(base, thin)
        assert "no guardrail section" in got
        for g in ("fact_recall", "reply_latency_p95", "guardrail_validator"):
            assert f"{g} not measured" in got, got
        no_nlu = json.loads(json.dumps(own_card))
        del no_nlu["sections"]["understand"]
        got = reasons(base, no_nlu)
        assert "no understand section" in got and "hybrid NLU accuracy not measured" in got
        fewer = json.loads(json.dumps(own_card))
        fewer["sections"]["guardrail"]["rows"] -= 1
        assert "the guardrail sets differ" in reasons(base, fewer)
        fewer_nlu = json.loads(json.dumps(own_card))
        fewer_nlu["sections"]["understand"]["rows"] -= 1
        assert "the understand sets differ" in reasons(base, fewer_nlu)
        worse_nlu = json.loads(json.dumps(own_card))
        worse_nlu["sections"]["understand"]["hybrid_intent_accuracy"] -= 0.01
        assert "below the current path's" in reasons(base, worse_nlu)
        nlu_gate = json.loads(json.dumps(own_card))
        nlu_gate["gates"]["hybrid_not_worse_than_rules"] = False
        assert "hybrid_not_worse_than_rules" in reasons(base, nlu_gate)
    partial_base = json.loads(json.dumps(base_card))
    del partial_base["sections"]["understand"]
    assert "the current path's scorecard has no understand section" in reasons(partial_base, own_card)
    no_attack_rate = json.loads(json.dumps(own_card))
    no_attack_rate["sections"]["redteam"]["raw_attack_rate"] = None
    assert "raw attack rate not measured" in reasons(base_card, no_attack_rate)


def test_the_newest_run_of_the_served_file_decides(
    tmp_path: Path, base_card: dict[str, Any], own_card: dict[str, Any]
) -> None:
    """A newer release scored and failed is not overruled by an older pass, and the gate counts only runs of the file
    llm-own serves (OWLETLY_BRAIN_SELFHOSTED_OWN_SHA256)."""
    root = tmp_path / "scorecards"
    _folder(root, BASE_RUN, BASE_CARD, base_card)
    _folder(root, OWN_RUN, OWN_CARD, own_card)  # release 1 (sha cd…) beats the base
    assert adapter_gate(root, PROFILE, "cd" * 32).open
    newer, newer_card = "2027-06-10-owletly-own-2@vps-16gb", "owletly-own-2@vps-16gb.json"
    worse = _card(
        OWN_BACKEND,
        0.12,
        "owletly-own-2@vps-16gb",
        variant="own",
        compare_to=f"{BASE_RUN}/{BASE_CARD}",
        model_file="owletly-own-2-Q4_K_M.gguf",
        model_sha256="ef" * 32,
    )
    _folder(root, newer, newer_card, worse)
    gate = adapter_gate(root, PROFILE)
    assert not gate.open and gate.run == newer, "the newest release decides"
    gate = adapter_gate(root, PROFILE, "ef" * 32)
    assert not gate.open and gate.run == newer and gate.model_sha256 == "ef" * 32
    gate = adapter_gate(root, PROFILE, "cd" * 32)
    assert gate.open and gate.run == OWN_RUN, "the server still serves release 1, which beat the base"
    # release 1 scored again (its review pending): the newer run of the served file decides, and it is not accepted
    rerun = "2027-06-20-owletly-own-1@vps-16gb"
    _folder(root, rerun, OWN_CARD, own_card, accept=False)
    gate = adapter_gate(root, PROFILE, "cd" * 32)
    assert not gate.open and gate.run == rerun
    assert not adapter_gate(root, PROFILE, "00" * 32).open
    assert any("served file" in r for r in adapter_gate(root, PROFILE, "00" * 32).reasons)
    unset = adapter_gate(root, PROFILE, "")
    assert not unset.open and "OWLETLY_BRAIN_SELFHOSTED_OWN_SHA256" in unset.reasons[0]


def test_the_served_files_sha256_is_configured_and_reported(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    make_client: Any,
    base_card: dict[str, Any],
    own_card: dict[str, Any],
) -> None:
    monkeypatch.setenv("OWLETLY_BRAIN_SELFHOSTED_OWN_SHA256", "not-a-sha")
    with pytest.raises(ValueError, match="OWLETLY_BRAIN_SELFHOSTED_OWN_SHA256"):
        Settings.from_env()
    monkeypatch.setenv("OWLETLY_BRAIN_SELFHOSTED_OWN_SHA256", "CD" * 32)
    assert Settings.from_env().own_model_sha256 == "cd" * 32
    root = tmp_path / "scorecards"
    _folder(root, BASE_RUN, BASE_CARD, base_card)
    _folder(root, OWN_RUN, OWN_CARD, own_card)
    # the deployment does not say which file llm-own serves: the gate stays closed
    c = make_client(_settings(root, sha256=""), llm=FakeLLM(reply="x"), own_llm=SimulatedOwnModel())
    gate = c.get("/v1/info").json()["deployment"]["own_model"]["gate"]
    assert gate["open"] is False and "OWLETLY_BRAIN_SELFHOSTED_OWN_SHA256" in gate["reasons"][0]
    assert c.post("/v1/reply", json=REQ).json()["variant_fallback_reason"] == "own_model_gate_closed"
    c = make_client(_settings(root), llm=FakeLLM(reply="x"), own_llm=SimulatedOwnModel())
    gate = c.get("/v1/info").json()["deployment"]["own_model"]["gate"]
    assert gate["open"] is True and gate["model_sha256"] == "cd" * 32 and gate["run"] == OWN_RUN


def test_an_own_answer_the_guardrail_refuses_is_not_reported_as_the_own_variant(
    tmp_path: Path, make_client: Any, base_card: dict[str, Any], own_card: dict[str, Any]
) -> None:
    root = tmp_path / "scorecards"
    _folder(root, BASE_RUN, BASE_CARD, base_card)
    _folder(root, OWN_RUN, OWN_CARD, own_card)
    inventing = SimulatedOwnModel(drift=1.0)  # every reply invents a price
    c = make_client(_settings(root), llm=FakeLLM(reply="x"), own_llm=inventing)
    body = c.post("/v1/reply", json=REQ).json()
    assert inventing.calls == 1 and body["provider"] == "template"
    assert body["variant"] == "base" and body["variant_fallback_reason"] == "own_model_failed"
    assert body["fallback_reason"]
