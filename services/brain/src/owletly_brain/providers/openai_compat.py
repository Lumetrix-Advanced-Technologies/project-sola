"""An OpenAI-compatible chat provider: one class for the self-hosted server and the cheap APIs.

Speaks ``POST {base_url}/chat/completions`` — the dialect of llama.cpp's ``llama-server``, Ollama (``/v1``), vLLM,
Google's Gemini OpenAI endpoint, Groq, OpenRouter and DeepSeek. Backend specifics (thinking switches, routing
preferences) go in ``extra_body`` (:class:`~owletly_brain.config.BackendSpec`), merged into the request as top-level
fields, so no provider SDK is needed.

* Prompts and replies are never logged (they carry customer text).
* Thinking that leaks into ``content`` (``<think>…</think>``, Gemma's ``<|channel>thought…<channel|>``) is removed;
  ``reasoning_content`` is ignored.
* Errors become :class:`LLMError` with a short ``reason`` (``timeout``, ``connection``, ``rate_limited``, ``auth``,
  ``api_status_<code>``, ``bad_response``, ``truncated``, ``empty``, ``refusal``, and for problems of one request
  ``context_overflow`` / ``bad_request``) so the chain's circuit breaker can tell a sick service from a bad answer,
  and the reply falls back to the template.
"""

from __future__ import annotations

import asyncio
import contextlib
import json
import re
from typing import Any

import httpx

from ..config import BackendSpec
from .llm import LLMError, LLMResult

_THINK_BLOCK_RE = re.compile(r"<think>.*?</think>", re.DOTALL | re.IGNORECASE)
_GEMMA_THOUGHT_RE = re.compile(r"<\|channel>thought.*?<channel\|>", re.DOTALL)
_UNCLOSED_THINK_RE = re.compile(r"<think>.*\Z", re.DOTALL | re.IGNORECASE)


def strip_thinking(text: str) -> str:
    """Remove reasoning blocks some models write into the answer itself."""
    text = _THINK_BLOCK_RE.sub("", text)
    text = _GEMMA_THOUGHT_RE.sub("", text)
    text = _UNCLOSED_THINK_RE.sub("", text)  # thinking that never ended: nothing usable follows
    return text.strip()


def _retry_after(headers: httpx.Headers) -> float | None:
    raw = headers.get("retry-after")
    if not raw:
        return None
    try:
        return max(0.0, float(raw))
    except ValueError:
        return None  # an HTTP date: the breaker's own cooldown applies


class OpenAICompatProvider:
    """``LLMProvider`` over an OpenAI-compatible endpoint. ``transport`` may be injected (tests)."""

    def __init__(self, spec: BackendSpec, *, transport: httpx.AsyncBaseTransport | None = None) -> None:
        self.spec = spec
        self.name = spec.id
        self.model: str | None = spec.model
        self._extra = spec.extra()
        self._transport = transport
        self._client: httpx.AsyncClient | None = None
        self._loop: asyncio.AbstractEventLoop | None = None

    @property
    def available(self) -> bool:
        return True

    def _http(self) -> httpx.AsyncClient:
        """One pooled client per event loop (TestClient and the scorecard run their own loops)."""
        loop = asyncio.get_running_loop()
        if self._client is None or self._loop is not loop or self._client.is_closed:
            headers = {"content-type": "application/json", "user-agent": "owletly-brain"}
            if self.spec.api_key:
                headers["authorization"] = f"Bearer {self.spec.api_key}"
            self._client = httpx.AsyncClient(
                base_url=self.spec.base_url.rstrip("/") + "/",
                headers=headers,
                timeout=httpx.Timeout(self.spec.timeout_s, connect=min(5.0, self.spec.timeout_s)),
                transport=self._transport,
                follow_redirects=False,
            )
            self._loop = loop
        return self._client

    async def aclose(self) -> None:
        if self._client is not None and not self._client.is_closed:
            with contextlib.suppress(RuntimeError):  # its event loop is already gone
                await self._client.aclose()
        self._client = None

    def request_body(self, *, system: str, user: str) -> dict[str, Any]:
        """The exact request body (exposed for tests and debugging)."""
        body: dict[str, Any] = {
            "model": self.spec.model,
            "messages": [{"role": "system", "content": system}, {"role": "user", "content": user}],
            "max_tokens": self.spec.max_tokens,
            "temperature": self.spec.temperature,
            "stream": False,
        }
        body.update(self._extra)
        return body

    async def generate(self, *, system: str, user: str) -> LLMResult:
        body = self.request_body(system=system, user=user)
        try:
            response = await self._http().post("chat/completions", json=body)
        except httpx.TimeoutException as exc:
            raise LLMError("timeout", type(exc).__name__) from exc
        except httpx.TransportError as exc:
            raise LLMError("connection", type(exc).__name__) from exc
        status = response.status_code
        if status == 429:
            raise LLMError("rate_limited", "HTTP 429", retry_after=_retry_after(response.headers))
        if status in (401, 403):
            raise LLMError("auth", f"HTTP {status}")
        if status in (400, 413, 422):
            # this request, not the service: the prompt did not fit the context, or a parameter was refused
            body = response.text[:300]
            if "context" in body.lower():
                raise LLMError("context_overflow", body)
            raise LLMError("bad_request", body)
        if status >= 300:
            raise LLMError(f"api_status_{status}", response.text[:200])
        try:
            data = response.json()
            choice = data["choices"][0]
            message = choice.get("message") or {}
            content = message.get("content")
        except (ValueError, KeyError, IndexError, TypeError, AttributeError) as exc:
            raise LLMError("bad_response", "not an OpenAI chat completion") from exc
        finish = choice.get("finish_reason")
        if finish == "content_filter":
            raise LLMError("refusal", "content_filter")
        if isinstance(content, list):  # some servers return content parts
            content = "".join(str(p.get("text", "")) for p in content if isinstance(p, dict))
        text = strip_thinking(content or "") if isinstance(content, str) or content is None else ""
        if finish == "length":
            raise LLMError("truncated", "hit max_tokens")
        if not text:
            raise LLMError("empty", f"finish_reason={finish}")
        usage = data.get("usage") if isinstance(data.get("usage"), dict) else {}
        return LLMResult(
            text=text,
            model=str(data.get("model") or self.spec.model),
            stop_reason=finish,
            request_id=response.headers.get("x-request-id") or (str(data["id"]) if data.get("id") else None),
            input_tokens=_int_or_none(usage.get("prompt_tokens")),
            output_tokens=_int_or_none(usage.get("completion_tokens")),
            provider=self.name,
        )


def _int_or_none(value: Any) -> int | None:
    try:
        return int(value) if value is not None else None
    except (TypeError, ValueError):
        return None


def describe(spec: BackendSpec) -> dict[str, Any]:
    """What ops may see about a backend: never the key."""
    return {
        "id": spec.id,
        "kind": spec.kind,
        "host": spec.host,
        "model": spec.model,
        "tier": spec.tier,
        "data_policy": spec.data_policy,
        "timeout_s": spec.timeout_s,
        "max_tokens": spec.max_tokens,
        "price_in_per_mtok": spec.price_in_per_mtok,
        "price_out_per_mtok": spec.price_out_per_mtok,
        "daily_requests": spec.daily_requests,
        "key_configured": bool(spec.api_key),
        "extra_body_keys": sorted(json.loads(spec.extra_body or "{}")),
    }
