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
        ("OWLETLY_BRAIN_LLM_REPLY_PROMPT", "freestyle"),
    ],
)
def test_invalid_env_fails_fast(monkeypatch: pytest.MonkeyPatch, key: str, value: str) -> None:
    monkeypatch.setenv(key, value)
    with pytest.raises(ValueError):
        Settings.from_env()


def test_commented_llm_examples_are_valid_when_enabled(monkeypatch: pytest.MonkeyPatch) -> None:
    """Every commented ``# OWLETLY_BRAIN_*=`` example in .env.example parses: the docs cannot drift from the code."""
    examples: dict[str, str] = {}
    for line in ENV_EXAMPLE.read_text(encoding="utf-8").splitlines():
        body = line.lstrip("# ").strip()
        if line.startswith("# OWLETLY_BRAIN_") and "=" in body and " " not in body.split("=", 1)[0]:
            key, _, value = body.partition("=")
            examples[key] = value
    assert "OWLETLY_BRAIN_SELFHOSTED_BASE_URL" in examples and "OWLETLY_BRAIN_GROQ_API_KEY" in examples
    for key, value in {**_env_lines(), **examples}.items():
        monkeypatch.setenv(key, value)
    monkeypatch.setenv("OWLETLY_BRAIN_LLM_BUDGET_STATE_PATH", "")  # not writable here
    s = Settings.from_env()
    assert [b.id for b in s.llm_backends] == ["selfhosted", "gemini", "groq", "openrouter", "deepseek"]
    assert all(
        "REPLACE-ME" in (b.api_key or "REPLACE-ME") or "not-a-secret" in (b.api_key or "")
        for b in s.llm_backends
    )
    openrouter = next(b for b in s.llm_backends if b.id == "openrouter")
    assert openrouter.data_policy == "no_training"  # data_collection: deny


def test_prod_with_the_documented_examples_needs_the_training_opt_in(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("OWLETLY_ENV", "prod")
    monkeypatch.setenv("OWLETLY_BRAIN_DEEPSEEK_API_KEY", "sk-fake-REPLACE-ME")
    with pytest.raises(ValueError, match="deepseek"):
        Settings.from_env()


def test_prod_refuses_to_start_without_the_shared_api_key(monkeypatch: pytest.MonkeyPatch) -> None:
    # review 2026-12-07: without OWLETLY_BRAIN_API_KEY every /v1 call is open to anything on the network; in prod the
    # brain refuses to start instead (owletly-core sends the key: brain.WithAPIKey)
    monkeypatch.delenv("OWLETLY_BRAIN_API_KEY", raising=False)
    monkeypatch.setenv("OWLETLY_ENV", "prod")
    with pytest.raises(ValueError, match="OWLETLY_BRAIN_API_KEY"):
        Settings.from_env()
    with pytest.raises(ValueError, match="OWLETLY_BRAIN_API_KEY"):
        Settings(env="prod").validate()
    monkeypatch.setenv("OWLETLY_BRAIN_API_KEY", "k" * 40)
    assert Settings.from_env().api_key == "k" * 40
    monkeypatch.setenv("OWLETLY_ENV", "dev")
    monkeypatch.delenv("OWLETLY_BRAIN_API_KEY")
    assert Settings.from_env().api_key is None  # dev and tests stay keyless
