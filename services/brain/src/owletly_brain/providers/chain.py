"""The LLM provider chain: self-hosted first, cheap APIs next, deterministic templates last.

:class:`ProviderChain` is an ``LLMProvider`` that tries the configured backends in order
(``OWLETLY_BRAIN_LLM_CHAIN``, default ``selfhosted, gemini, groq, openrouter, deepseek, anthropic``). A backend is
skipped when

* its **circuit is open** (it failed repeatedly, was rate limited or rejected the key — :mod:`.breaker`),
* a **daily budget** would be exceeded — global or per-workspace spend and tokens, or the backend's own daily
  request cap (:mod:`.budget`),
* the request carries **platform data** (the listing writer, scope ``purpose="listing"``) or **live data**
  (owletly-core runs live and marks its requests ``X-Owletly-Data: live``: real shoppers' messages, Meta platform
  data; scope ``live_data``) and the backend's terms let it train on prompts (``data_policy = may_train``): platform
  terms and D-746 forbid that (review 2026-12-08: ``OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN`` is for the alpha's made-up
  data only and must not reach real customer text even if it is left on),
* or too little of the request's **deadline** is left (``OWLETLY_BRAIN_LLM_DEADLINE_S``; owletly-core's reply
  timeout is longer, so the template still arrives in time).

When no backend answers, :class:`LLMError` propagates and the caller (:mod:`owletly_brain.reply`,
:mod:`owletly_brain.listing`) answers with its deterministic template — the offline fallback is always last. The fact
guardrail runs on whatever a backend wrote; a guardrail rejection also falls back to the template, it does not try the
next backend (a second model is slower and the template is already safe).

The workspace and purpose of a call travel in a context variable (:func:`llm_scope`), so the ``LLMProvider``
protocol (``generate(system=, user=)``) stays unchanged.
"""

from __future__ import annotations

import asyncio
import contextlib
import dataclasses
import json
import logging
import statistics
import time
from collections import Counter, deque
from collections.abc import Callable, Iterator
from contextvars import ContextVar
from dataclasses import dataclass, field
from typing import Any

from ..config import BACKEND_PRESETS, BackendSpec, Settings
from .breaker import CircuitBreaker
from .budget import Budget, BudgetLimits, Reservation, cost_usd, estimate_tokens
from .llm import AnthropicProvider, LLMError, LLMProvider, LLMResult
from .openai_compat import OpenAICompatProvider, describe

log = logging.getLogger("owletly_brain.llm")

# A backend attempt needs at least this much of the deadline to be worth starting.
MIN_ATTEMPT_S = 0.25
# Purposes whose prompts carry commerce-platform data (Shopify, Amazon, Meta catalogues): never sent to a backend
# that may train on prompts (platform terms; D-746).
PLATFORM_DATA_PURPOSES = frozenset({"listing"})
BUDGET_REASONS = frozenset(
    {
        "backend_daily_requests",
        "global_daily_usd",
        "workspace_daily_usd",
        "global_daily_tokens",
        "workspace_daily_tokens",
    }
)


# Failures after which the provider certainly did not bill: the request never arrived or was refused up front.
_NOT_BILLED = frozenset({"connection", "rate_limited", "auth", "bad_request", "context_overflow"})


def may_have_been_billed(reason: str) -> bool:
    """Timeouts, truncated, empty or refused answers may have cost money; refused requests did not."""
    return reason not in _NOT_BILLED and not reason.startswith("api_status_")


# ======================================================================================== scope =====
@dataclass(frozen=True, slots=True)
class LLMScope:
    workspace: str = ""
    purpose: str = "chat"  # chat | listing | eval
    live_data: bool = False  # real customer data (owletly-core in live mode): never a training backend


_DEFAULT_SCOPE = LLMScope()
_SCOPE: ContextVar[LLMScope | None] = ContextVar("owletly_brain_llm_scope", default=None)


def current_scope() -> LLMScope:
    return _SCOPE.get() or _DEFAULT_SCOPE


@contextlib.contextmanager
def llm_scope(
    workspace: str | None = None, purpose: str = "chat", *, live_data: bool = False
) -> Iterator[LLMScope]:
    """Run the enclosed LLM calls on behalf of ``workspace`` for ``purpose`` (``live_data``: real customer data)."""
    scope = LLMScope(workspace=(workspace or "").strip(), purpose=purpose, live_data=live_data)
    token = _SCOPE.set(scope)
    try:
        yield scope
    finally:
        _SCOPE.reset(token)


# ======================================================================================== links =====
@dataclass
class LinkStats:
    attempts: int = 0
    ok: int = 0
    errors: Counter[str] = field(default_factory=Counter)
    skipped: Counter[str] = field(default_factory=Counter)
    latencies_ms: deque[float] = field(default_factory=lambda: deque(maxlen=200))

    def as_dict(self) -> dict[str, Any]:
        lat = sorted(self.latencies_ms)
        return {
            "attempts": self.attempts,
            "ok": self.ok,
            "errors": dict(self.errors),
            "skipped": dict(self.skipped),
            "latency_ms_p50": round(statistics.median(lat), 1) if lat else None,
            "latency_ms_p95": round(lat[min(len(lat) - 1, int(len(lat) * 0.95))], 1) if lat else None,
        }


@dataclass
class ChainLink:
    spec: BackendSpec
    provider: LLMProvider
    breaker: CircuitBreaker
    stats: LinkStats = field(default_factory=LinkStats)


class ProviderChain:
    """``LLMProvider`` that walks :class:`ChainLink` s under one deadline and one :class:`Budget`."""

    name = "chain"

    def __init__(
        self,
        links: list[ChainLink],
        budget: Budget,
        *,
        deadline_s: float = 12.0,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        self.links = links
        self.budget = budget
        self.deadline_s = deadline_s
        self._clock = clock
        self.requests = 0
        self.answered = 0
        self.exhausted = 0

    @property
    def model(self) -> str | None:
        return self.links[0].spec.model if self.links else None

    @property
    def available(self) -> bool:
        return bool(self.links)

    async def aclose(self) -> None:
        for link in self.links:
            closer = getattr(link.provider, "aclose", None)
            if closer is not None:
                await closer()

    async def generate(self, *, system: str, user: str) -> LLMResult:
        scope = current_scope()
        self.requests += 1
        start = self._clock()
        est_in = estimate_tokens(system) + estimate_tokens(user)
        last_error: LLMError | None = None
        skipped: list[tuple[str, str]] = []
        for link in self.links:
            spec = link.spec
            if spec.data_policy == "may_train" and (
                scope.purpose in PLATFORM_DATA_PURPOSES or scope.live_data
            ):
                self._skip(link, skipped, "data_policy")
                continue
            remaining = self.deadline_s - (self._clock() - start)
            if remaining < MIN_ATTEMPT_S:
                self._skip(link, skipped, "deadline")
                break
            if not link.breaker.allow():
                self._skip(link, skipped, "circuit_open")
                continue
            est_out = spec.max_tokens
            reservation = self.budget.reserve(
                scope.workspace,
                spec.id,
                est_in + est_out,
                cost_usd(est_in, est_out, spec.price_in_per_mtok, spec.price_out_per_mtok),
            )
            if isinstance(reservation, str):
                link.breaker.release()
                self._skip(link, skipped, reservation)
                continue
            result, error = await self._attempt(
                link, reservation, scope, system, user, min(spec.timeout_s, remaining)
            )
            if result is not None:
                self.answered += 1
                return result
            last_error = error
        self.exhausted += 1
        trail = ", ".join(f"{b}:{r}" for b, r in skipped)
        if last_error is not None:
            raise LLMError(
                last_error.reason, f"{last_error.detail} [skipped: {trail}]" if trail else last_error.detail
            )
        reasons = {r for _, r in skipped}
        if reasons & BUDGET_REASONS:
            reason = "budget_exhausted"
        elif "circuit_open" in reasons:
            reason = "circuit_open"
        elif "deadline" in reasons:
            reason = "deadline"
        elif "data_policy" in reasons:
            reason = "data_policy"
        else:
            reason = "unavailable"
        raise LLMError(reason, trail)

    async def _attempt(
        self,
        link: ChainLink,
        reservation: Reservation,
        scope: LLMScope,
        system: str,
        user: str,
        timeout: float,
    ) -> tuple[LLMResult | None, LLMError | None]:
        spec = link.spec
        link.stats.attempts += 1
        t0 = self._clock()
        try:
            result = await asyncio.wait_for(link.provider.generate(system=system, user=user), timeout=timeout)
        except TimeoutError:
            error = LLMError("timeout", f"no answer within {timeout:.1f}s")
        except LLMError as exc:
            error = exc
        except asyncio.CancelledError:
            self.budget.release(reservation)
            link.breaker.release()
            raise
        except Exception as exc:  # a provider bug must not take the reply down: the template still answers
            log.exception("llm backend %s raised", spec.id)
            error = LLMError("internal", type(exc).__name__)
        else:
            ms = (self._clock() - t0) * 1000
            tokens_in = result.input_tokens or estimate_tokens(system) + estimate_tokens(user)
            tokens_out = result.output_tokens or estimate_tokens(result.text)
            usd = cost_usd(tokens_in, tokens_out, spec.price_in_per_mtok, spec.price_out_per_mtok)
            self.budget.commit(reservation, tokens_in + tokens_out, usd)
            link.breaker.success()
            link.stats.ok += 1
            link.stats.latencies_ms.append(ms)
            self._log(spec, scope, "ok", ms, tokens_in, tokens_out, usd)
            return dataclasses.replace(result, provider=result.provider or spec.id), None
        ms = (self._clock() - t0) * 1000
        if may_have_been_billed(error.reason):
            # the provider may have generated (and billed) an answer we did not use: keep the estimate
            self.budget.commit(reservation, reservation.tokens, reservation.usd)
        else:
            self.budget.release(reservation)
        link.breaker.failure(error.reason, error.retry_after)
        link.stats.errors[error.reason] += 1
        self._log(spec, scope, error.reason, ms, None, None, 0.0)
        return None, error

    @staticmethod
    def _skip(link: ChainLink, skipped: list[tuple[str, str]], reason: str) -> None:
        link.stats.skipped[reason] += 1
        skipped.append((link.spec.id, reason))

    @staticmethod
    def _log(
        spec: BackendSpec,
        scope: LLMScope,
        outcome: str,
        ms: float,
        tokens_in: int | None,
        tokens_out: int | None,
        usd: float,
    ) -> None:
        # never the prompt or the reply: they carry customer text
        log.info(
            json.dumps(
                {
                    "msg": "llm attempt",
                    "backend": spec.id,
                    "model": spec.model,
                    "outcome": outcome,
                    "ms": round(ms, 1),
                    "tokens_in": tokens_in,
                    "tokens_out": tokens_out,
                    "usd": round(usd, 6),
                    "workspace": scope.workspace or None,
                    "purpose": scope.purpose,
                }
            )
        )

    def describe(self) -> dict[str, Any]:
        """Chain state for ``GET /v1/info`` (no keys, no prompts)."""
        links = []
        for link in self.links:
            snap = link.breaker.snapshot()
            item = describe(link.spec)
            item["circuit"] = {
                "state": snap.state,
                "consecutive_failures": snap.consecutive_failures,
                "open_for_s": snap.open_for_s,
                "last_reason": snap.last_reason,
                "opened_total": snap.opened_total,
            }
            item["stats"] = link.stats.as_dict()
            links.append(item)
        return {
            "deadline_s": self.deadline_s,
            "requests": self.requests,
            "answered": self.answered,
            "fell_back_to_templates": self.exhausted,
            "links": links,
            "budget": self.budget.snapshot(),
        }


def training_backends(llm: Any) -> list[str]:
    """The ids of the backends ``llm`` may call that may train on prompts (``data_policy = may_train``)."""
    links = getattr(llm, "links", None)
    if links is not None:
        return [link.spec.id for link in links if link.spec.data_policy == "may_train"]
    spec = getattr(llm, "spec", None)  # a single OpenAI-compatible backend
    if spec is not None and getattr(spec, "data_policy", "") == "may_train":
        return [spec.id]
    return []


# ======================================================================================== build =====
def anthropic_spec(settings: Settings) -> BackendSpec:
    """The Claude backend from the legacy settings (``ANTHROPIC_API_KEY``, ``OWLETLY_BRAIN_LLM_*``)."""
    preset = BACKEND_PRESETS["anthropic"]
    return BackendSpec(
        id="anthropic",
        kind="anthropic",
        base_url=preset.base_url,
        model=settings.llm_model,
        timeout_s=settings.llm_timeout_s,
        max_tokens=preset.max_tokens,
        price_in_per_mtok=preset.price_in,
        price_out_per_mtok=preset.price_out,
        data_policy=preset.data_policy,
        api_key=settings.anthropic_api_key,
    )


def effective_backends(settings: Settings) -> list[BackendSpec]:
    """The backends the chain will use, in ``llm_chain`` order. ``Settings`` built in code (tests) with an
    ``anthropic_api_key`` but no anthropic backend get one, so the original Claude-only setup keeps working."""
    backends = list(settings.llm_backends)
    if (
        settings.anthropic_api_key
        and "anthropic" in settings.llm_chain
        and not any(b.kind == "anthropic" for b in backends)
    ):
        backends.append(anthropic_spec(settings))
        order = {b: i for i, b in enumerate(settings.llm_chain)}
        backends.sort(key=lambda b: order.get(b.id, len(order)))
    if settings.llm_provider == "anthropic":
        backends = [b for b in backends if b.kind == "anthropic"]
    return backends


def build_provider_for(spec: BackendSpec, settings: Settings) -> LLMProvider:
    if spec.kind == "anthropic":
        return AnthropicProvider(settings)
    return OpenAICompatProvider(spec)


def build_chain(
    settings: Settings,
    *,
    providers: dict[str, LLMProvider] | None = None,
    clock: Callable[[], float] = time.monotonic,
    wall_clock: Callable[[], float] = time.time,
) -> ProviderChain:
    """A chain over :func:`effective_backends`. ``providers`` replaces a backend's client by id (tests)."""
    providers = providers or {}
    links: list[ChainLink] = []
    for spec in effective_backends(settings):
        provider = providers.get(spec.id)
        if provider is None:
            try:
                provider = build_provider_for(spec, settings)
            except ImportError:
                if settings.llm_provider in ("anthropic", "chain"):
                    raise
                log.warning("backend %s needs a package that is not installed; skipped", spec.id)
                continue
        breaker = CircuitBreaker(
            settings.llm_breaker_failures,
            settings.llm_breaker_cooldown_s,
            settings.llm_breaker_max_cooldown_s,
            clock=clock,
        )
        links.append(ChainLink(spec, provider, breaker))
    budget = Budget(
        BudgetLimits(
            global_usd_per_day=settings.llm_budget_global_usd_per_day,
            workspace_usd_per_day=settings.llm_budget_workspace_usd_per_day,
            global_tokens_per_day=settings.llm_budget_global_tokens_per_day,
            workspace_tokens_per_day=settings.llm_budget_workspace_tokens_per_day,
            backend_requests_per_day={link.spec.id: link.spec.daily_requests for link in links},
        ),
        utc_offset_h=settings.llm_budget_utc_offset_h,
        state_path=settings.llm_budget_state_path,
        clock=wall_clock,
    )
    return ProviderChain(links, budget, deadline_s=settings.llm_deadline_s, clock=clock)
