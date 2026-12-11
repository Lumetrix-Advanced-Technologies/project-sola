"""LLM providers for reply generation.

* :class:`NoLLM` — the offline default; ``available`` is False and ``generate`` always raises.
* :class:`~owletly_brain.providers.openai_compat.OpenAICompatProvider` — the self-hosted server (llama.cpp, Ollama,
  vLLM) and the cheap OpenAI-compatible APIs (Gemini, Groq, OpenRouter, DeepSeek).
* :class:`~owletly_brain.providers.chain.ProviderChain` — what :func:`build_llm_provider` returns when any backend is
  configured: backends in order, with budgets, timeouts and circuit breakers.
* :class:`AnthropicProvider` — Claude via the official ``anthropic`` SDK (optional extra ``llm``).
  Used only when ``ANTHROPIC_API_KEY`` is set. Request shape follows the current Messages API:
  adaptive thinking is the model default (no ``thinking`` field is sent), depth is set with
  ``output_config.effort`` (``low`` for chat), and server-side refusal fallback
  (``fallbacks: "default"``, beta ``server-side-fallback-2026-07-01``) is opted into unless
  ``OWLETLY_BRAIN_LLM_FALLBACKS=off``.

Providers never decide what is safe to send to a customer — :mod:`owletly_brain.reply` runs the fact
guardrail on every output and falls back to templates on any :class:`LLMError`.
"""

from __future__ import annotations

import logging
from dataclasses import dataclass
from typing import Any, Protocol, runtime_checkable

from ..config import Settings

log = logging.getLogger("owletly_brain.llm")

FALLBACK_BETA = "server-side-fallback-2026-07-01"


class LLMError(Exception):
    """Generation failed or produced unusable output. ``reason`` is a short machine code.

    ``retry_after`` (seconds) is set when the provider said when to come back (HTTP 429 ``Retry-After``); the
    provider chain's circuit breaker honours it.
    """

    def __init__(self, reason: str, detail: str = "", *, retry_after: float | None = None) -> None:
        super().__init__(f"{reason}: {detail}" if detail else reason)
        self.reason = reason
        self.detail = detail
        self.retry_after = retry_after


@dataclass(frozen=True, slots=True)
class LLMResult:
    text: str
    model: str
    stop_reason: str | None = None
    request_id: str | None = None
    input_tokens: int | None = None
    output_tokens: int | None = None
    # The provider that actually answered (a provider chain sets it; ``None`` means the provider itself).
    provider: str | None = None


@runtime_checkable
class LLMProvider(Protocol):
    name: str
    model: str | None

    @property
    def available(self) -> bool: ...

    async def generate(self, *, system: str, user: str) -> LLMResult: ...


class NoLLM:
    """Offline provider: deterministic templates only."""

    name = "none"
    model: str | None = None

    @property
    def available(self) -> bool:
        return False

    async def generate(self, *, system: str, user: str) -> LLMResult:
        raise LLMError("unavailable", "no LLM provider configured")


class AnthropicProvider:
    """Claude through ``anthropic.AsyncAnthropic``. ``client`` may be injected (tests)."""

    name = "anthropic"

    def __init__(self, settings: Settings, client: Any | None = None) -> None:
        self.model = settings.llm_model
        self.max_tokens = settings.llm_max_tokens
        self.effort = settings.llm_effort
        self.fallbacks = settings.llm_fallbacks
        if client is None:
            import anthropic  # optional dependency: pip install 'owletly-brain[llm]'

            client = anthropic.AsyncAnthropic(
                api_key=settings.anthropic_api_key,
                timeout=settings.llm_timeout_s,
                max_retries=1,  # chat latency matters more than persistence; templates are the fallback
            )
        self._client = client

    @property
    def available(self) -> bool:
        return True

    def request_kwargs(self, *, system: str, user: str) -> dict[str, Any]:
        """The exact Messages API request (exposed for tests and debugging)."""
        kwargs: dict[str, Any] = {
            "model": self.model,
            "max_tokens": self.max_tokens,
            "system": system,
            "messages": [{"role": "user", "content": user}],
            "output_config": {"effort": self.effort},
        }
        if self.fallbacks == "default":
            kwargs["betas"] = [FALLBACK_BETA]
            kwargs["fallbacks"] = "default"
        return kwargs

    async def generate(self, *, system: str, user: str) -> LLMResult:
        import anthropic

        kwargs = self.request_kwargs(system=system, user=user)
        try:
            if "betas" in kwargs:
                response = await self._client.beta.messages.create(**kwargs)
            else:
                response = await self._client.messages.create(**kwargs)
        except anthropic.RateLimitError as exc:
            raise LLMError("rate_limited", str(exc)) from exc
        except anthropic.APIStatusError as exc:
            raise LLMError(f"api_status_{exc.status_code}", exc.message) from exc
        except anthropic.APIConnectionError as exc:  # includes APITimeoutError
            raise LLMError("connection", str(exc)) from exc

        stop_reason = getattr(response, "stop_reason", None)
        if stop_reason == "refusal":
            details = getattr(response, "stop_details", None)
            category = getattr(details, "category", None) if details is not None else None
            raise LLMError("refusal", str(category or ""))
        if stop_reason == "max_tokens":
            raise LLMError("truncated", "hit max_tokens")
        text = "".join(
            getattr(block, "text", "") for block in response.content if getattr(block, "type", None) == "text"
        ).strip()
        if not text:
            raise LLMError("empty", f"stop_reason={stop_reason}")
        usage = getattr(response, "usage", None)
        return LLMResult(
            text=text,
            model=getattr(response, "model", None) or self.model,
            stop_reason=stop_reason,
            request_id=getattr(response, "_request_id", None),
            input_tokens=getattr(usage, "input_tokens", None),
            output_tokens=getattr(usage, "output_tokens", None),
        )


def build_llm_provider(settings: Settings) -> LLMProvider:
    """The reply LLM: a :class:`~owletly_brain.providers.chain.ProviderChain` over the configured backends.

    * ``none`` — never an LLM (templates only).
    * ``auto`` — every configured backend (self-hosted base URL or API key set), in ``OWLETLY_BRAIN_LLM_CHAIN``
      order; :class:`NoLLM` when none is configured (the offline default).
    * ``chain`` — the same, but fail fast when nothing is configured.
    * ``anthropic`` — Claude only; fail fast without ``ANTHROPIC_API_KEY`` (the original behaviour).
    """
    if settings.llm_provider == "none":
        return NoLLM()
    if settings.llm_provider == "anthropic" and not settings.anthropic_api_key:
        raise ValueError("OWLETLY_BRAIN_LLM_PROVIDER=anthropic requires ANTHROPIC_API_KEY")
    from .chain import build_chain  # chain imports this module

    chain = build_chain(settings)
    if chain.available:
        return chain
    if settings.llm_provider == "chain":
        raise ValueError(
            "OWLETLY_BRAIN_LLM_PROVIDER=chain but no backend is configured "
            "(set OWLETLY_BRAIN_SELFHOSTED_BASE_URL or an API key; kb/runbooks/ai-models.md)"
        )
    return NoLLM()
