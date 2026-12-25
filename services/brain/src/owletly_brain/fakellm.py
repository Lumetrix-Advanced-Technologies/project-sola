"""A fake OpenAI-compatible LLM server: tests, local dry runs and a self-check of the scorecard. **Never in prod.**

It answers ``POST /v1/chat/completions`` the way a well-behaved small model would, without any model:

* a reply prompt (``<safe_draft>…</safe_draft>``) → the safe draft itself (so the facts guardrail accepts it);
* a labelling prompt (the scorecard's ``<message>…</message>``) → the deterministic NLU's intent and entities as JSON;
* anything else → ``"OK"``.

Knobs (``FakeConfig``, set at start-up or with ``POST /_fake/config``) simulate the failures the provider chain must
survive: ``delay_ms`` (slow CPU model), ``fail_next`` + ``fail_status`` (HTTP 500 / 429 for the next N calls),
``invent`` (appends an ungrounded price so the guardrail must reject it), ``think`` (wraps the answer in a
``<think>`` block that the provider must strip), ``require_key`` (401 without the right bearer key).

    python -m owletly_brain.fakellm --port 8091            # then OWLETLY_BRAIN_SELFHOSTED_BASE_URL=http://127.0.0.1:8091/v1
"""

from __future__ import annotations

import argparse
import asyncio
import json
import re
import time
from dataclasses import asdict, dataclass
from typing import Any

from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse

from .nlu import understand

_DRAFT_RE = re.compile(r"<safe_draft>(.*?)</safe_draft>", re.DOTALL)
_MESSAGE_RE = re.compile(r"<message>(.*?)</message>", re.DOTALL)
_CONTEXT_RE = re.compile(r"<context>(.*?)</context>", re.DOTALL)


@dataclass
class FakeConfig:
    model: str = "fake-local-1"
    delay_ms: int = 0
    fail_next: int = 0
    fail_status: int = 500
    retry_after: int | None = None
    invent: bool = False
    think: bool = False
    require_key: str | None = None


def _tokens(text: str) -> int:
    return max(1, len(text.encode("utf-8")) // 3)


def answer(system: str, user: str, *, invent: bool = False) -> str:
    """What the fake model says to one prompt."""
    draft = _DRAFT_RE.search(user)
    if draft:
        text = draft.group(1).strip()
        return f"{text} Ekhon dam 999 taka." if invent else text
    message = _MESSAGE_RE.search(user)
    if message:
        ctx_match = _CONTEXT_RE.search(user)
        try:
            ctx = json.loads(ctx_match.group(1)) if ctx_match else None
        except ValueError:
            ctx = None
        u = understand(message.group(1).strip(), context=ctx if isinstance(ctx, dict) else None)
        e = u.entities
        return json.dumps(
            {
                "intent": u.intent.intent,
                "entities": {
                    "phone": e.phone,
                    "district": e.district,
                    "product_codes": e.product_codes,
                    "quantity": e.quantity,
                    "size": e.size,
                    "color": e.color,
                },
            },
            ensure_ascii=False,
        )
    return "OK"


def create_fake_app(config: FakeConfig | None = None) -> FastAPI:
    cfg = config or FakeConfig()
    app = FastAPI(title="owletly fake LLM", docs_url=None, redoc_url=None, openapi_url=None)
    app.state.config = cfg
    app.state.calls = []

    @app.get("/health")
    async def health() -> dict[str, str]:
        return {"status": "ok"}

    @app.get("/props")
    async def props() -> dict[str, Any]:  # llama.cpp's server properties (eval-model.sh stamps build_info)
        return {"build_info": "owletly-fake", "model_alias": cfg.model, "total_slots": 1}

    @app.get("/v1/models")
    async def models() -> dict[str, Any]:
        return {"object": "list", "data": [{"id": cfg.model, "object": "model", "owned_by": "owletly-fake"}]}

    @app.post("/_fake/config")
    async def set_config(request: Request) -> dict[str, Any]:
        for k, v in (await request.json()).items():
            if hasattr(cfg, k):
                setattr(cfg, k, v)
        return asdict(cfg)

    async def completions(request: Request) -> JSONResponse:
        if cfg.require_key and request.headers.get("authorization") != f"Bearer {cfg.require_key}":
            return JSONResponse({"error": {"message": "invalid api key"}}, status_code=401)
        body = await request.json()
        app.state.calls.append({k: v for k, v in body.items() if k != "messages"})
        if cfg.delay_ms:
            await asyncio.sleep(cfg.delay_ms / 1000)
        if cfg.fail_next > 0:
            cfg.fail_next -= 1
            headers = {"retry-after": str(cfg.retry_after)} if cfg.retry_after is not None else None
            return JSONResponse({"error": {"message": "simulated failure"}}, cfg.fail_status, headers=headers)
        messages = body.get("messages") or []
        system = next((m.get("content", "") for m in messages if m.get("role") == "system"), "")
        user = next((m.get("content", "") for m in reversed(messages) if m.get("role") == "user"), "")
        text = answer(system, user, invent=cfg.invent)
        if cfg.think:
            text = f"<think>The customer wants a short answer.</think>{text}"
        prompt_tokens = _tokens(system) + _tokens(user)
        return JSONResponse(
            {
                "id": f"chatcmpl-fake-{len(app.state.calls)}",
                "object": "chat.completion",
                "created": int(time.time()),
                "model": cfg.model,
                "choices": [
                    {"index": 0, "message": {"role": "assistant", "content": text}, "finish_reason": "stop"}
                ],
                "usage": {
                    "prompt_tokens": prompt_tokens,
                    "completion_tokens": _tokens(text),
                    "total_tokens": prompt_tokens + _tokens(text),
                },
            }
        )

    app.add_api_route("/v1/chat/completions", completions, methods=["POST"])
    app.add_api_route("/chat/completions", completions, methods=["POST"])
    return app


def main(argv: list[str] | None = None) -> int:
    import uvicorn

    p = argparse.ArgumentParser(description="Fake OpenAI-compatible LLM server (tests and dry runs only)")
    p.add_argument("--host", default="127.0.0.1")
    p.add_argument("--port", type=int, default=8091)
    p.add_argument("--delay-ms", type=int, default=0)
    p.add_argument("--invent", action="store_true", help="append an ungrounded price to every reply")
    p.add_argument("--think", action="store_true", help="wrap answers in a <think> block")
    p.add_argument("--api-key", default=None, help="require this bearer key")
    args = p.parse_args(argv)
    cfg = FakeConfig(delay_ms=args.delay_ms, invent=args.invent, think=args.think, require_key=args.api_key)
    uvicorn.run(create_fake_app(cfg), host=args.host, port=args.port, log_level="warning")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
