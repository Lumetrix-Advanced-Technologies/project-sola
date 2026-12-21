"""Configuration: env parsing/validation and the committed .env.example."""

from __future__ import annotations

from pathlib import Path

import pytest

from owletly_brain.config import Settings

ENV_EXAMPLE = Path(__file__).resolve().parents[1] / ".env.example"


def _env_lines() -> dict[str, str]:
    out: dict[str, str] = {}
    for line in ENV_EXAMPLE.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if line and not line.startswith("#"):
            key, _, value = line.partition("=")
            out[key] = value
    return out


def test_env_example_is_valid_and_has_no_real_secrets(monkeypatch: pytest.MonkeyPatch) -> None:
    env = _env_lines()
    assert "ANTHROPIC_API_KEY" not in env  # documented, but commented out
    for key, value in env.items():
        assert "#" not in value, f"{key}: inline comments break docker --env-file"
        monkeypatch.setenv(key, value)
    monkeypatch.delenv("ANTHROPIC_API_KEY", raising=False)
    s = Settings.from_env()
    assert s.port == 8090 and s.llm_model == "claude-sonnet-5-5" and s.embed_provider == "hash"
    text = ENV_EXAMPLE.read_text(encoding="utf-8")
    assert "fake" in text.lower() or "not-a-secret" in text


def test_defaults_without_env(monkeypatch: pytest.MonkeyPatch) -> None:
    for key in [*_env_lines(), "ANTHROPIC_API_KEY", "OWLETLY_BRAIN_API_KEY"]:
        monkeypatch.delenv(key, raising=False)
    s = Settings.from_env()
    assert (s.host, s.port, s.env) == ("127.0.0.1", 8090, "dev")
    assert s.anthropic_api_key is None and s.api_key is None
    assert "anthropic_api_key" not in repr(s)  # secrets never appear in reprs/logs


@pytest.mark.parametrize(
    ("key", "value"),
    [
        ("OWLETLY_BRAIN_PORT", "eighty"),
        ("OWLETLY_BRAIN_LLM_EFFORT", "turbo"),
        ("OWLETLY_BRAIN_EMBED_PROVIDER", "openai"),
        ("OWLETLY_BRAIN_DEFAULT_LANGUAGE", "hindi"),
        ("OWLETLY_BRAIN_MIXED_MINORITY_SHARE", "0.9"),
        ("OWLETLY_BRAIN_LLM_MAX_TOKENS", "10"),
    ],
)
def test_invalid_env_fails_fast(monkeypatch: pytest.MonkeyPatch, key: str, value: str) -> None:
    monkeypatch.setenv(key, value)
    with pytest.raises(ValueError):
        Settings.from_env()
