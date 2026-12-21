from __future__ import annotations

from collections.abc import Iterator
from pathlib import Path
from typing import Any

import pytest
from fastapi.testclient import TestClient

from owletly_brain.config import Settings
from owletly_brain.main import create_app
from owletly_brain.providers.llm import LLMError, LLMResult

DATA = Path(__file__).parent / "data"

# Filled by tests/test_eval.py; printed by pytest_terminal_summary so every run shows the
# confusion summary (not only with ``-s``).
EVAL_SUMMARIES: dict[str, str] = {}


def pytest_terminal_summary(terminalreporter: Any) -> None:
    if not EVAL_SUMMARIES:
        return
    terminalreporter.section("owletly-brain intent evaluation")
    for name, text in EVAL_SUMMARIES.items():
        terminalreporter.write_line(f"== {name}")
        for line in text.splitlines():
            terminalreporter.write_line(line)


class FakeLLM:
    """Scriptable LLM provider: returns ``reply`` (or raises ``error``) and records prompts."""

    name = "fake"
    model = "fake-model-1"

    def __init__(self, reply: str = "", error: LLMError | None = None) -> None:
        self.reply = reply
        self.error = error
        self.calls: list[dict[str, str]] = []

    @property
    def available(self) -> bool:
        return True

    async def generate(self, *, system: str, user: str) -> LLMResult:
        self.calls.append({"system": system, "user": user})
        if self.error:
            raise self.error
        return LLMResult(text=self.reply, model=self.model, stop_reason="end_turn")


@pytest.fixture
def settings() -> Settings:
    return Settings()


@pytest.fixture
def client(settings: Settings) -> Iterator[TestClient]:
    with TestClient(create_app(settings)) as c:
        yield c


@pytest.fixture
def make_client():
    clients: list[TestClient] = []

    def _make(settings: Settings | None = None, **providers: Any) -> TestClient:
        c = TestClient(create_app(settings or Settings(), **providers))
        c.__enter__()
        clients.append(c)
        return c

    yield _make
    for c in clients:
        c.__exit__(None, None, None)


# ------------------------------------------------------------------ fake OpenAI-compatible server -----
@pytest.fixture
def fake_llm_server() -> Iterator[tuple[str, Any]]:
    """A real HTTP server (uvicorn in a thread) running :mod:`owletly_brain.fakellm`: ``(base_url, app)``.

    The provider under test goes through real sockets, timeouts and JSON, not a mocked transport.
    """
    import socket
    import threading
    import time

    import uvicorn

    from owletly_brain.fakellm import FakeConfig, create_fake_app

    app = create_fake_app(FakeConfig())
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    server = uvicorn.Server(
        uvicorn.Config(app, host="127.0.0.1", port=port, log_level="error", lifespan="off")
    )
    thread = threading.Thread(target=server.run, daemon=True)
    thread.start()
    deadline = time.monotonic() + 10
    while not server.started:
        if time.monotonic() > deadline:
            raise RuntimeError("fake LLM server did not start")
        time.sleep(0.02)
    try:
        yield f"http://127.0.0.1:{port}/v1", app
    finally:
        server.should_exit = True
        thread.join(timeout=10)
