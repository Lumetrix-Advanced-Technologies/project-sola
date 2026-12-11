"""OpenAI-compatible provider: request shape, parsing, thinking removal and error mapping (no network, no keys)."""

from __future__ import annotations

import asyncio
import json
from typing import Any

import httpx
import pytest

from owletly_brain.config import BackendSpec
from owletly_brain.providers.llm import LLMError
from owletly_brain.providers.openai_compat import OpenAICompatProvider, describe, strip_thinking


def spec(**kw: Any) -> BackendSpec:
    base = {
        "id": "selfhosted",
        "kind": "openai",
        "base_url": "http://llm:8080/v1",
        "model": "owletly-local",
        "timeout_s": 5.0,
        "max_tokens": 320,
        "extra_body": '{"chat_template_kwargs": {"enable_thinking": false}}',
    }
    base.update(kw)
    return BackendSpec(**base)


def completion(
    content: Any = "Ji apu, ache.", finish: str = "stop", usage: dict | None = None
) -> dict[str, Any]:
    return {
        "id": "chatcmpl-1",
        "model": "qwen3.5-2b",
        "choices": [
            {"index": 0, "message": {"role": "assistant", "content": content}, "finish_reason": finish}
        ],
        "usage": usage if usage is not None else {"prompt_tokens": 812, "completion_tokens": 21},
    }


def provider_with(handler: Any, **kw: Any) -> tuple[OpenAICompatProvider, list[httpx.Request]]:
    seen: list[httpx.Request] = []

    def _handle(request: httpx.Request) -> httpx.Response:
        seen.append(request)
        return handler(request)

    return OpenAICompatProvider(spec(**kw), transport=httpx.MockTransport(_handle)), seen


def run(coro: Any) -> Any:
    return asyncio.run(coro)


def test_request_shape_and_parsing() -> None:
    p, seen = provider_with(lambda r: httpx.Response(200, json=completion()))
    result = run(p.generate(system="SYS", user="USER"))
    req = seen[0]
    assert str(req.url) == "http://llm:8080/v1/chat/completions"
    body = json.loads(req.content)
    assert body["model"] == "owletly-local" and body["stream"] is False
    assert body["messages"] == [{"role": "system", "content": "SYS"}, {"role": "user", "content": "USER"}]
    assert body["max_tokens"] == 320 and body["temperature"] == 0.3
    assert body["chat_template_kwargs"] == {"enable_thinking": False}  # extra_body merged at top level
    assert "authorization" not in req.headers  # no key configured → no header
    assert (result.text, result.model, result.provider) == ("Ji apu, ache.", "qwen3.5-2b", "selfhosted")
    assert (result.input_tokens, result.output_tokens) == (812, 21)


def test_api_key_is_sent_as_bearer_and_never_described() -> None:
    p, seen = provider_with(
        lambda r: httpx.Response(200, json=completion()), id="groq", api_key="gsk_fake_test"
    )
    run(p.generate(system="s", user="u"))
    assert seen[0].headers["authorization"] == "Bearer gsk_fake_test"
    info = json.dumps(describe(p.spec))
    assert "gsk_fake_test" not in info and json.loads(info)["key_configured"] is True
    assert "gsk_fake_test" not in repr(p.spec)


@pytest.mark.parametrize(
    ("raw", "clean"),
    [
        ("<think>let me count</think>Ji apu, ache.", "Ji apu, ache."),
        ("<THINK>\nhmm\n</THINK>\n\nHello!", "Hello!"),
        ("<|channel>thought\nreasoning<channel|>Final answer", "Final answer"),
        ("<think>never ended", ""),
        ("Plain reply.", "Plain reply."),
    ],
)
def test_strip_thinking(raw: str, clean: str) -> None:
    assert strip_thinking(raw) == clean


def test_content_parts_are_joined() -> None:
    parts = [{"type": "text", "text": "Ji "}, {"type": "text", "text": "apu"}]
    p, _ = provider_with(lambda r: httpx.Response(200, json=completion(parts)))
    assert run(p.generate(system="s", user="u")).text == "Ji apu"


def test_missing_usage_is_none_not_an_error() -> None:
    p, _ = provider_with(lambda r: httpx.Response(200, json=completion(usage={})))
    result = run(p.generate(system="s", user="u"))
    assert result.input_tokens is None and result.output_tokens is None


@pytest.mark.parametrize(
    ("response", "reason", "retry_after"),
    [
        (httpx.Response(429, headers={"retry-after": "7"}, json={}), "rate_limited", 7.0),
        (httpx.Response(429, json={}), "rate_limited", None),
        (httpx.Response(401, json={}), "auth", None),
        (httpx.Response(403, json={}), "auth", None),
        (httpx.Response(404, json={"error": "model not found"}), "api_status_404", None),
        # llama.cpp's answer when the prompt does not fit a slot (seen against llama-server 1.1.1)
        (
            httpx.Response(
                400,
                json={
                    "error": {
                        "code": 400,
                        "message": "request (1324 tokens) exceeds the available context size (1024 tokens)",
                        "type": "exceed_context_size_error",
                    }
                },
            ),
            "context_overflow",
            None,
        ),
        (httpx.Response(400, json={"error": {"message": "invalid 'temperature'"}}), "bad_request", None),
        (httpx.Response(422, json={"detail": "unprocessable"}), "bad_request", None),
        (httpx.Response(503, text="loading model"), "api_status_503", None),
        (httpx.Response(200, text="<html>proxy error</html>"), "bad_response", None),
        (httpx.Response(200, json={"choices": []}), "bad_response", None),
        (httpx.Response(200, json=completion("cut off mid", finish="length")), "truncated", None),
        (httpx.Response(200, json=completion("")), "empty", None),
        (httpx.Response(200, json=completion("<think>only thoughts</think>")), "empty", None),
        (httpx.Response(200, json=completion(None, finish="content_filter")), "refusal", None),
    ],
)
def test_error_mapping(response: httpx.Response, reason: str, retry_after: float | None) -> None:
    p, _ = provider_with(lambda r: response)
    with pytest.raises(LLMError) as exc:
        run(p.generate(system="s", user="u"))
    assert exc.value.reason == reason
    assert exc.value.retry_after == retry_after


@pytest.mark.parametrize(
    ("error", "reason"),
    [
        (httpx.ConnectError("refused"), "connection"),
        (httpx.ReadTimeout("slow"), "timeout"),
        (httpx.ConnectTimeout("slow"), "timeout"),
        (httpx.RemoteProtocolError("bad"), "connection"),
    ],
)
def test_transport_errors(error: Exception, reason: str) -> None:
    def boom(request: httpx.Request) -> httpx.Response:
        raise error

    p, _ = provider_with(boom)
    with pytest.raises(LLMError) as exc:
        run(p.generate(system="s", user="u"))
    assert exc.value.reason == reason


def test_error_detail_never_contains_the_prompt() -> None:
    p, _ = provider_with(lambda r: httpx.Response(500, text="internal"))
    with pytest.raises(LLMError) as exc:
        run(p.generate(system="secret system", user="customer phone 01712345678"))
    assert "01712345678" not in str(exc.value) and "secret system" not in str(exc.value)


def test_against_a_real_http_server(fake_llm_server: tuple[str, Any]) -> None:
    """Real sockets: the fake server echoes the safe draft, reports usage and can wrap it in <think>."""
    base_url, app = fake_llm_server
    app.state.config.think = True
    p = OpenAICompatProvider(spec(base_url=base_url))

    async def go() -> Any:
        try:
            return await p.generate(system="s", user="<safe_draft>Ji apu, ache.</safe_draft>")
        finally:
            await p.aclose()

    result = run(go())
    assert result.text == "Ji apu, ache." and result.model == "fake-local-1"
    assert result.input_tokens and result.output_tokens
    assert app.state.calls[-1]["chat_template_kwargs"] == {"enable_thinking": False}


def test_real_server_timeout(fake_llm_server: tuple[str, Any]) -> None:
    base_url, app = fake_llm_server
    app.state.config.delay_ms = 1500
    p = OpenAICompatProvider(spec(base_url=base_url, timeout_s=0.3))
    with pytest.raises(LLMError) as exc:
        run(p.generate(system="s", user="u"))
    assert exc.value.reason == "timeout"
