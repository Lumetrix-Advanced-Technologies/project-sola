"""The LLM provider chain: order, fallthrough, budgets, circuits, deadline, data policy, build from env, API."""

from __future__ import annotations

import asyncio
import json
from dataclasses import replace
from typing import Any

import pytest
from fastapi.testclient import TestClient

from owletly_brain.config import LANGUAGES, BackendSpec, Settings
from owletly_brain.main import create_app
from owletly_brain.providers.chain import ProviderChain, build_chain, current_scope, llm_scope
from owletly_brain.providers.llm import LLMError, LLMResult, NoLLM, build_llm_provider
from owletly_brain.providers.openai_compat import OpenAICompatProvider

from .conftest import FakeLLM


class Clock:
    def __init__(self) -> None:
        self.t = 0.0

    def __call__(self) -> float:
        return self.t


class ScriptedLLM:
    """Answers or fails per call; can advance a fake clock to simulate slowness."""

    def __init__(
        self,
        name: str,
        outcomes: list[Any],
        clock: Clock | None = None,
        takes_s: float = 0.0,
        tokens: bool = True,
    ) -> None:
        self.name = name
        self.model = f"{name}-model"
        self.outcomes = list(outcomes)
        self.clock = clock
        self.takes_s = takes_s
        self.tokens = tokens
        self.calls = 0
        self.scopes: list[Any] = []

    @property
    def available(self) -> bool:
        return True

    async def generate(self, *, system: str, user: str) -> LLMResult:
        self.calls += 1
        self.scopes.append(current_scope())
        if self.clock is not None:
            self.clock.t += self.takes_s
        outcome = self.outcomes.pop(0) if self.outcomes else "ok"
        if isinstance(outcome, LLMError):
            raise outcome
        if outcome == "hang":
            await asyncio.sleep(10)
        return LLMResult(
            text=f"reply from {self.name}",
            model=self.model,
            input_tokens=100 if self.tokens else None,
            output_tokens=20 if self.tokens else None,
        )


def spec(backend_id: str, **kw: Any) -> BackendSpec:
    base: dict[str, Any] = {
        "id": backend_id,
        "kind": "openai",
        "base_url": f"https://{backend_id}.example.test/v1",
        "model": f"{backend_id}-model",
        "timeout_s": 5.0,
        "max_tokens": 100,
    }
    base.update(kw)
    return BackendSpec(**base)


def chain_of(
    *pairs: tuple[BackendSpec, Any], clock: Clock | None = None, **settings_kw: Any
) -> ProviderChain:
    settings = Settings(llm_backends=tuple(s for s, _ in pairs), **settings_kw)
    kwargs: dict[str, Any] = {"providers": {s.id: p for s, p in pairs}}
    if clock is not None:
        kwargs["clock"] = clock
    return build_chain(settings, **kwargs)


def gen(chain: ProviderChain, workspace: str = "ws-1", purpose: str = "chat") -> LLMResult:
    async def go() -> LLMResult:
        with llm_scope(workspace, purpose):
            return await chain.generate(system="sys", user="user")

    return asyncio.run(go())


# ================================================================================ walking =====
def test_first_backend_answers_and_reports_itself() -> None:
    a, b = ScriptedLLM("selfhosted", ["ok"]), ScriptedLLM("gemini", ["ok"])
    chain = chain_of((spec("selfhosted"), a), (spec("gemini"), b))
    result = gen(chain)
    assert (result.text, result.provider) == ("reply from selfhosted", "selfhosted")
    assert (a.calls, b.calls) == (1, 0)
    assert a.scopes[0].workspace == "ws-1" and a.scopes[0].purpose == "chat"


def test_falls_through_on_errors_in_order() -> None:
    a = ScriptedLLM("selfhosted", [LLMError("timeout")])
    b = ScriptedLLM("gemini", [LLMError("rate_limited", retry_after=60)])
    c = ScriptedLLM("groq", ["ok"])
    chain = chain_of((spec("selfhosted"), a), (spec("gemini"), b), (spec("groq"), c))
    assert gen(chain).provider == "groq"
    links = {link.spec.id: link for link in chain.links}
    assert links["selfhosted"].stats.errors["timeout"] == 1
    assert links["gemini"].breaker.state == "open"  # 429 opens at once


def test_all_failing_raises_the_last_reason_for_the_template_fallback() -> None:
    chain = chain_of(
        (spec("selfhosted"), ScriptedLLM("selfhosted", [LLMError("connection")])),
        (spec("groq"), ScriptedLLM("groq", [LLMError("api_status_503")])),
    )
    with pytest.raises(LLMError) as exc:
        gen(chain)
    assert exc.value.reason == "api_status_503"
    assert chain.exhausted == 1


def test_open_circuit_is_skipped_without_a_call() -> None:
    a = ScriptedLLM("selfhosted", [LLMError("timeout")] * 3)
    b = ScriptedLLM("groq", [])
    chain = chain_of((spec("selfhosted"), a), (spec("groq"), b), llm_breaker_failures=3)
    for _ in range(3):
        gen(chain)
    assert a.calls == 3
    gen(chain)
    assert a.calls == 3 and b.calls == 4
    assert chain.links[0].stats.skipped["circuit_open"] == 1


def test_budget_skips_paid_backend_and_free_one_answers() -> None:
    paid = ScriptedLLM("gemini", [])
    free = ScriptedLLM("selfhosted", [])
    chain = chain_of(
        (spec("gemini", price_in_per_mtok=1000.0, price_out_per_mtok=1000.0), paid),
        (spec("selfhosted"), free),
        llm_budget_global_usd_per_day=0.05,
    )
    assert gen(chain).provider == "selfhosted"  # the gemini estimate (≈ 0.1 USD) does not fit 0.05
    assert paid.calls == 0
    assert chain.links[0].stats.skipped["global_daily_usd"] == 1


def test_exhausted_workspace_budget_falls_back_to_templates() -> None:
    chain = chain_of(
        (spec("selfhosted"), ScriptedLLM("selfhosted", [])), llm_budget_workspace_tokens_per_day=50
    )
    with pytest.raises(LLMError) as exc:  # the reservation (prompt estimate + max_tokens) does not fit
        gen(chain, workspace="ws-noisy")
    assert exc.value.reason == "budget_exhausted"
    assert chain.links[0].stats.skipped["workspace_daily_tokens"] == 1


def test_workspace_budgets_are_separate() -> None:
    chain = chain_of(
        (spec("selfhosted", max_tokens=16), ScriptedLLM("selfhosted", [])),
        llm_budget_workspace_tokens_per_day=130,
    )
    assert gen(chain, workspace="ws-a").provider == "selfhosted"  # reserves 18, commits the real 120
    with pytest.raises(LLMError):
        gen(chain, workspace="ws-a")
    assert gen(chain, workspace="ws-b").provider == "selfhosted"


def test_platform_data_never_reaches_a_training_backend() -> None:
    trains = ScriptedLLM("gemini", [])
    safe = ScriptedLLM("groq", [])
    chain = chain_of((spec("gemini", data_policy="may_train"), trains), (spec("groq"), safe))
    assert gen(chain, purpose="listing").provider == "groq"
    assert trains.calls == 0
    assert (
        gen(chain, purpose="chat").provider == "gemini"
    )  # chat (made-up alpha data) may use it when allowed


def test_only_training_backends_for_listing_is_a_data_policy_failure() -> None:
    chain = chain_of((spec("deepseek", data_policy="may_train"), ScriptedLLM("deepseek", [])))
    with pytest.raises(LLMError) as exc:
        gen(chain, purpose="listing")
    assert exc.value.reason == "data_policy"


def test_slow_backend_is_cut_at_its_timeout_and_the_next_one_answers() -> None:
    slow = ScriptedLLM("selfhosted", ["hang"])
    fast = ScriptedLLM("groq", [])
    chain = chain_of((spec("selfhosted", timeout_s=0.2), slow), (spec("groq"), fast), llm_deadline_s=5.0)
    assert gen(chain).provider == "groq"
    assert chain.links[0].stats.errors["timeout"] == 1


def test_deadline_stops_the_walk() -> None:
    clock = Clock()
    slow = ScriptedLLM("selfhosted", [LLMError("timeout")], clock=clock, takes_s=11.9)
    never = ScriptedLLM("groq", [])
    chain = chain_of((spec("selfhosted"), slow), (spec("groq"), never), clock=clock, llm_deadline_s=12.0)
    with pytest.raises(LLMError) as exc:
        gen(chain)
    assert exc.value.reason == "timeout" and never.calls == 0
    assert chain.links[1].stats.skipped["deadline"] == 1


def test_usage_is_estimated_when_the_backend_reports_none() -> None:
    chain = chain_of((spec("selfhosted"), ScriptedLLM("selfhosted", [], tokens=False)))
    gen(chain)
    assert chain.budget.snapshot()["global"]["tokens"] > 0


def test_a_buggy_provider_cannot_break_the_reply() -> None:
    class Buggy(ScriptedLLM):
        async def generate(self, *, system: str, user: str) -> LLMResult:
            raise KeyError("oops")

    chain = chain_of((spec("selfhosted"), Buggy("selfhosted", [])), (spec("groq"), ScriptedLLM("groq", [])))
    assert gen(chain).provider == "groq"
    assert chain.links[0].stats.errors["internal"] == 1


def test_describe_never_shows_keys() -> None:
    chain = chain_of((spec("groq", api_key="gsk_fake_not_a_secret"), ScriptedLLM("groq", [])))
    gen(chain)
    text = json.dumps(chain.describe())
    assert "gsk_fake_not_a_secret" not in text
    d = chain.describe()
    assert d["links"][0]["key_configured"] is True and d["links"][0]["circuit"]["state"] == "closed"
    assert d["budget"]["global"]["requests"] == 1


# ================================================================================ building =====
ENV_KEYS = [
    "OWLETLY_ENV",
    "ANTHROPIC_API_KEY",
    "OWLETLY_BRAIN_LLM_PROVIDER",
    "OWLETLY_BRAIN_LLM_CHAIN",
    "OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN",
    *[
        f"OWLETLY_BRAIN_{b}_{k}"
        for b in ("SELFHOSTED", "GEMINI", "GROQ", "OPENROUTER", "DEEPSEEK", "ANTHROPIC")
        for k in ("BASE_URL", "API_KEY", "MODEL", "TIER", "EXTRA_BODY", "DATA_POLICY", "DAILY_REQUESTS")
    ],
]


@pytest.fixture
def clean_env(monkeypatch: pytest.MonkeyPatch) -> pytest.MonkeyPatch:
    for key in ENV_KEYS:
        monkeypatch.delenv(key, raising=False)
    return monkeypatch


def test_no_backend_configured_means_offline_templates(clean_env: pytest.MonkeyPatch) -> None:
    s = Settings.from_env()
    assert s.llm_backends == ()
    assert isinstance(build_llm_provider(s), NoLLM)


def test_selfhosted_and_api_backends_from_env_in_chain_order(clean_env: pytest.MonkeyPatch) -> None:
    clean_env.setenv("OWLETLY_BRAIN_SELFHOSTED_BASE_URL", "http://llm:8080/v1/")
    clean_env.setenv("OWLETLY_BRAIN_SELFHOSTED_MODEL", "qwen3.5-2b")
    clean_env.setenv("OWLETLY_BRAIN_GROQ_API_KEY", "gsk_fake_test")
    clean_env.setenv("OWLETLY_BRAIN_LLM_CHAIN", "groq,selfhosted")
    s = Settings.from_env()
    assert [b.id for b in s.llm_backends] == ["groq", "selfhosted"]
    self_hosted = s.llm_backends[1]
    assert (self_hosted.base_url, self_hosted.model, self_hosted.api_key) == (
        "http://llm:8080/v1",
        "qwen3.5-2b",
        None,
    )
    chain = build_llm_provider(s)
    assert isinstance(chain, ProviderChain)
    assert [type(link.provider) for link in chain.links] == [OpenAICompatProvider, OpenAICompatProvider]
    assert chain.budget.limits.backend_requests_per_day == {"groq": 1000, "selfhosted": 0}  # Groq free plan


def test_gemini_free_tier_is_free_but_may_train(clean_env: pytest.MonkeyPatch) -> None:
    clean_env.setenv("OWLETLY_BRAIN_GEMINI_API_KEY", "fake-gemini-key")
    g = Settings.from_env().llm_backends[0]
    assert (g.tier, g.data_policy, g.price_in_per_mtok) == ("free", "may_train", 0.0)
    clean_env.setenv("OWLETLY_BRAIN_GEMINI_TIER", "paid")
    g = Settings.from_env().llm_backends[0]
    assert (g.tier, g.data_policy, g.price_in_per_mtok, g.price_out_per_mtok) == (
        "paid",
        "no_training",
        0.10,
        0.40,
    )
    assert json.loads(g.extra_body) == {"reasoning_effort": "none"}


def test_prod_refuses_backends_that_may_train(clean_env: pytest.MonkeyPatch) -> None:
    clean_env.setenv("OWLETLY_ENV", "prod")
    clean_env.setenv("OWLETLY_BRAIN_API_KEY", "k" * 40)
    clean_env.setenv("OWLETLY_BRAIN_GEMINI_API_KEY", "fake-gemini-key")
    with pytest.raises(ValueError, match="may train"):
        Settings.from_env()
    clean_env.setenv("OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN", "true")  # the alpha exception (made-up data, A-09)
    assert Settings.from_env().llm_backends[0].id == "gemini"
    clean_env.delenv("OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN")
    clean_env.setenv("OWLETLY_BRAIN_GEMINI_TIER", "paid")
    assert Settings.from_env().llm_backends[0].data_policy == "no_training"


def test_openrouter_with_data_collection_denied_counts_as_no_training(clean_env: pytest.MonkeyPatch) -> None:
    clean_env.setenv("OWLETLY_BRAIN_OPENROUTER_API_KEY", "sk-or-fake")
    assert Settings.from_env().llm_backends[0].data_policy == "may_train"
    clean_env.setenv("OWLETLY_BRAIN_OPENROUTER_EXTRA_BODY", '{"provider": {"data_collection": "deny"}}')
    assert Settings.from_env().llm_backends[0].data_policy == "no_training"


@pytest.mark.parametrize(
    ("key", "value"),
    [
        ("OWLETLY_BRAIN_LLM_CHAIN", "selfhosted,mistery"),
        ("OWLETLY_BRAIN_SELFHOSTED_EXTRA_BODY", "{not json"),
        ("OWLETLY_BRAIN_SELFHOSTED_EXTRA_BODY", "[1, 2]"),
        ("OWLETLY_BRAIN_SELFHOSTED_DATA_POLICY", "sometimes"),
        ("OWLETLY_BRAIN_SELFHOSTED_MAX_TOKENS", "4"),
        ("OWLETLY_BRAIN_LLM_DEADLINE_S", "0"),
        ("OWLETLY_BRAIN_LLM_BUDGET_WORKSPACE_TOKENS_PER_DAY", "-1"),
        ("OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN", "maybe"),
        ("OWLETLY_BRAIN_LLM_PROVIDER", "openai"),
    ],
)
def test_misconfiguration_fails_fast(clean_env: pytest.MonkeyPatch, key: str, value: str) -> None:
    clean_env.setenv("OWLETLY_BRAIN_SELFHOSTED_BASE_URL", "http://llm:8080/v1")
    clean_env.setenv(key, value)
    with pytest.raises(ValueError):
        Settings.from_env()


def test_selfhosted_base_url_must_be_http(clean_env: pytest.MonkeyPatch) -> None:
    clean_env.setenv("OWLETLY_BRAIN_SELFHOSTED_BASE_URL", "llm:8080")
    with pytest.raises(ValueError, match="BASE_URL"):
        Settings.from_env()


def test_chain_mode_fails_fast_without_backends() -> None:
    with pytest.raises(ValueError, match="no backend"):
        build_llm_provider(Settings(llm_provider="chain"))


def test_anthropic_mode_keeps_claude_only() -> None:
    s = Settings(
        llm_provider="anthropic",
        anthropic_api_key="sk-ant-fake",
        llm_backends=(spec("selfhosted"),),
    )
    chain = build_chain(s, providers={"anthropic": FakeLLM("x")})
    assert [link.spec.id for link in chain.links] == ["anthropic"]


def test_legacy_settings_with_only_an_anthropic_key_still_use_claude() -> None:
    chain = build_chain(Settings(anthropic_api_key="sk-ant-fake"), providers={"anthropic": FakeLLM("hi")})
    assert [link.spec.id for link in chain.links] == ["anthropic"]
    assert chain.links[0].spec.price_in_per_mtok > 0  # a paid backend: the USD caps apply


# ===================================================================================== API =====
def facts() -> dict[str, Any]:
    return {"product": {"name": "Jamdani Saree", "code": "A12", "price_minor": 250000, "in_stock": True}}


def reply_body(**kw: Any) -> dict[str, Any]:
    body = {
        "intent": "price_inquiry",
        "language": "banglish",
        "facts": facts(),
        "persona": {"shop_name": "Rong"},
    }
    body.update(kw)
    return body


def selfhosted_settings(base_url: str, **kw: Any) -> Settings:
    kw.setdefault("llm_languages", LANGUAGES)  # these tests send Banglish; the default leaves it to templates
    return Settings(llm_backends=(spec("selfhosted", base_url=base_url, model="fake-local-1"),), **kw)


def test_reply_through_a_real_selfhosted_server(fake_llm_server: tuple[str, Any]) -> None:
    base_url, _ = fake_llm_server
    with TestClient(create_app(selfhosted_settings(base_url))) as c:
        r = c.post("/v1/reply", json=reply_body(workspace_id="0b6c9a52-7d1e-4a43-9a62-4b2d0e1f7c11")).json()
        assert r["provider"] == "selfhosted" and r["model"] == "fake-local-1"
        assert r["fallback_reason"] is None and "2,500" in r["text"]
        info = c.get("/v1/info").json()["providers"]["llm"]
        assert info["name"] == "chain" and info["available"] is True
        link = info["chain"]["links"][0]
        assert link["id"] == "selfhosted" and link["stats"]["ok"] == 1
        assert (
            info["chain"]["budget"]["top_workspaces"]["0b6c9a52-7d1e-4a43-9a62-4b2d0e1f7c11"]["requests"] == 1
        )


def test_invented_price_from_a_real_server_falls_back_to_the_template(
    fake_llm_server: tuple[str, Any],
) -> None:
    base_url, app = fake_llm_server
    app.state.config.invent = True
    with TestClient(create_app(selfhosted_settings(base_url))) as c:
        r = c.post("/v1/reply", json=reply_body()).json()
    assert r["provider"] == "template" and r["fallback_reason"] == "guardrail"
    assert "ungrounded_number:999" in r["guardrail_violations"] and "999" not in r["text"]


def test_server_errors_open_the_circuit_and_templates_answer(fake_llm_server: tuple[str, Any]) -> None:
    base_url, app = fake_llm_server
    app.state.config.fail_next = 100
    with TestClient(create_app(selfhosted_settings(base_url, llm_breaker_failures=2))) as c:
        reasons = [c.post("/v1/reply", json=reply_body()).json()["fallback_reason"] for _ in range(3)]
        assert reasons == ["llm_api_status_500", "llm_api_status_500", "llm_circuit_open"]
        assert len(app.state.calls) == 2  # the third request never reached the sick server
        circuit = c.get("/v1/info").json()["providers"]["llm"]["chain"]["links"][0]["circuit"]
        assert circuit["state"] == "open"


def test_rate_limited_server_falls_through_to_the_next_backend(fake_llm_server: tuple[str, Any]) -> None:
    base_url, app = fake_llm_server
    app.state.config.fail_next = 1
    app.state.config.fail_status = 429
    app.state.config.retry_after = 30
    settings = Settings(
        llm_languages=LANGUAGES,
        llm_backends=(
            spec("gemini", base_url=base_url),
            spec("groq", base_url="https://groq.example.test/v1"),
        ),
    )
    groq = FakeLLM("Ji, Jamdani Saree er dam 2500 taka.")
    with TestClient(create_app(settings, llm=build_chain(settings, providers={"groq": groq}))) as c:
        r = c.post("/v1/reply", json=reply_body()).json()
    assert r["provider"] == "groq" and r["text"] == "Ji, Jamdani Saree er dam 2500 taka."


def test_listing_scope_is_set_by_the_endpoint() -> None:
    seen = ScriptedLLM("groq", [LLMError("empty")])
    chain = build_chain(Settings(llm_backends=(spec("groq"),)), providers={"groq": seen})
    with TestClient(create_app(llm=chain)) as c:
        body = {"product": {"name": "Khadi Panjabi"}, "channels": ["shopify"], "workspace_id": "ws-42"}
        assert c.post("/v1/listing/write", json=body).status_code == 200
    assert seen.scopes[0].purpose == "listing" and seen.scopes[0].workspace == "ws-42"


@pytest.mark.parametrize("bad", ["has space", "x" * 65, "semi;colon"])
def test_workspace_id_is_validated(client: TestClient, bad: str) -> None:
    r = client.post("/v1/reply", json=reply_body(workspace_id=bad))
    assert r.status_code == 400 and r.json()["errors"][0]["field"] == "workspace_id"


def test_replace_keeps_llmresult_provider() -> None:
    result = LLMResult(text="x", model="m")
    assert replace(result, provider="selfhosted").provider == "selfhosted"


# ========================================================================= template fast path =====
def test_template_intents_never_call_the_model(make_client: Any) -> None:
    """ai.md §7.2: phone/address capture, confirmations, cancellations and order status are answered by the exact
    templates (no CPU spent on a model that could only make them worse)."""
    llm = FakeLLM("Ji apu, Jamdani Saree er dam 2500 taka.")
    c = make_client(Settings(llm_languages=LANGUAGES), llm=llm)
    r = c.post("/v1/reply", json=reply_body(intent="provide_phone", facts={"phone": "+8801712345678"})).json()
    assert r["provider"] == "template" and r["fallback_reason"] is None and llm.calls == []
    r = c.post("/v1/reply", json=reply_body()).json()
    assert r["provider"] == "fake" and len(llm.calls) == 1


def test_template_intents_are_configurable(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("OWLETLY_BRAIN_LLM_TEMPLATE_INTENTS", "none")
    assert Settings.from_env().llm_template_intents == ()
    monkeypatch.setenv("OWLETLY_BRAIN_LLM_TEMPLATE_INTENTS", "greeting, order_status")
    assert Settings.from_env().llm_template_intents == ("greeting", "order_status")
    monkeypatch.setenv("OWLETLY_BRAIN_LLM_TEMPLATE_INTENTS", "greeting,shouting")
    with pytest.raises(ValueError, match="TEMPLATE_INTENTS"):
        Settings.from_env()


# ===================================================================== spend of failed calls =====
@pytest.mark.parametrize(
    ("error", "billed"),
    [
        (LLMError("connection"), False),  # never reached the provider
        (LLMError("rate_limited"), False),
        (LLMError("auth"), False),
        (LLMError("context_overflow"), False),
        (LLMError("api_status_503"), False),
        (LLMError("timeout"), True),  # the provider may still have generated (and billed) the answer
        (LLMError("truncated"), True),  # generated up to max_tokens and billed
        (LLMError("empty"), True),
        (LLMError("refusal"), True),
    ],
)
def test_failed_calls_that_may_have_been_billed_keep_their_estimate(error: LLMError, billed: bool) -> None:
    chain = chain_of(
        (spec("gemini", price_in_per_mtok=10.0, price_out_per_mtok=10.0), ScriptedLLM("gemini", [error])),
    )
    with pytest.raises(LLMError):
        gen(chain)
    usd = chain.budget.snapshot()["global"]["usd"]
    assert (usd > 0) is billed, usd


# ================================================================== live data (review 2026-12-08) =====
def test_live_data_never_reaches_a_training_backend() -> None:
    """Once owletly-core runs live (real shoppers, Meta platform data) it marks every request; a backend that may train
    on prompts is skipped for it even when OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN let it in for the alpha (D-746)."""
    trains = ScriptedLLM("gemini", [])
    safe = ScriptedLLM("groq", [])
    chain = chain_of((spec("gemini", data_policy="may_train"), trains), (spec("groq"), safe))

    async def go(live: bool) -> LLMResult:
        with llm_scope("ws-1", "chat", live_data=live):
            return await chain.generate(system="sys", user="user")

    assert asyncio.run(go(True)).provider == "groq" and trains.calls == 0
    assert asyncio.run(go(False)).provider == "gemini"


def test_reply_endpoint_honours_the_live_data_header() -> None:
    trains = ScriptedLLM("gemini", [])
    safe = FakeLLM("Ji, Jamdani Saree er dam 2500 taka.")
    settings = Settings(
        llm_backends=(spec("gemini", data_policy="may_train"), spec("groq")), llm_languages=LANGUAGES
    )
    with TestClient(
        create_app(settings, llm=build_chain(settings, providers={"gemini": trains, "groq": safe}))
    ) as c:
        r = c.post("/v1/reply", json=reply_body(), headers={"X-Owletly-Data": "live"}).json()
    assert r["provider"] == "groq" and trains.calls == 0


def test_info_reports_the_data_policy() -> None:
    """owletly-core's graduation gate (brain.no_training_backends) reads this."""
    settings = Settings(
        llm_backends=(spec("gemini", data_policy="may_train"), spec("groq")), llm_allow_may_train=True
    )
    chain = build_chain(
        settings, providers={"gemini": ScriptedLLM("gemini", []), "groq": ScriptedLLM("groq", [])}
    )
    with TestClient(create_app(settings, llm=chain)) as c:
        dp = c.get("/v1/info").json()["data_policy"]
    assert dp == {"allow_may_train": True, "may_train_backends": ["gemini"], "live_data_guard": True}
    with TestClient(create_app(Settings(), llm=NoLLM())) as c:
        dp = c.get("/v1/info").json()["data_policy"]
    assert dp == {"allow_may_train": False, "may_train_backends": [], "live_data_guard": True}
