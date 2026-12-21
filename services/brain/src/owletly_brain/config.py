"""Runtime configuration, read from environment variables.

All service variables are prefixed ``OWLETLY_`` (contract §3). The single exception is
``ANTHROPIC_API_KEY`` — the Anthropic SDK's standard variable, named explicitly by contract §9.
Every tunable lives here (contract §4 rule 4: no hard-coded operator knobs).
"""

from __future__ import annotations

import os
from dataclasses import dataclass, field
from typing import Literal

Language = Literal["bn", "en", "banglish", "mixed"]
LANGUAGES: tuple[str, ...] = ("bn", "en", "banglish", "mixed")


def _env(name: str, default: str) -> str:
    value = os.environ.get(name)
    return default if value is None or value.strip() == "" else value.strip()


def _env_int(name: str, default: int) -> int:
    raw = os.environ.get(name)
    if raw is None or raw.strip() == "":
        return default
    try:
        return int(raw)
    except ValueError as exc:  # fail fast on misconfiguration
        raise ValueError(f"{name} must be an integer, got {raw!r}") from exc


def _env_float(name: str, default: float) -> float:
    raw = os.environ.get(name)
    if raw is None or raw.strip() == "":
        return default
    try:
        return float(raw)
    except ValueError as exc:
        raise ValueError(f"{name} must be a number, got {raw!r}") from exc


@dataclass(frozen=True)
class Settings:
    env: str = "dev"
    log_level: str = "INFO"
    host: str = "127.0.0.1"  # the Docker image sets OWLETLY_BRAIN_HOST=0.0.0.0
    port: int = 8090  # contract §3

    # --- LLM (Claude) -------------------------------------------------------------------------
    # auto = use Anthropic when ANTHROPIC_API_KEY is set and the SDK is installed; none = never.
    llm_provider: str = "auto"
    llm_model: str = "claude-sonnet-5-5"
    llm_max_tokens: int = 16000  # cap, not a target: adaptive thinking tokens count toward it
    llm_effort: str = "low"  # chat replies: low effort keeps latency down
    llm_timeout_s: float = 15.0
    llm_fallbacks: str = "default"  # server-side refusal fallback ("default" | "off")
    anthropic_api_key: str | None = field(default=None, repr=False)

    # --- Embeddings ----------------------------------------------------------------------------
    embed_provider: str = "hash"  # hash | e5 | auto
    embed_model: str = "intfloat/multilingual-e5-small"

    # --- Speech --------------------------------------------------------------------------------
    stt_provider: str = "none"
    tts_provider: str = "none"

    # --- Behaviour knobs -----------------------------------------------------------------------
    default_language: str = "banglish"  # used when a message carries no letters at all
    intent_min_score: float = 1.0  # below this the intent is "unknown"
    mixed_minority_share: float = 0.2  # min share of the minority script to call a message "mixed"

    # --- Limits & security ---------------------------------------------------------------------
    api_key: str | None = field(default=None, repr=False)  # optional shared secret for /v1/*
    max_body_bytes: int = 1_048_576
    max_audio_body_bytes: int = 15_728_640
    max_text_chars: int = 4000
    max_embed_texts: int = 256

    @classmethod
    def from_env(cls) -> Settings:
        settings = cls(
            env=_env("OWLETLY_ENV", "dev"),
            log_level=_env("OWLETLY_BRAIN_LOG_LEVEL", "INFO").upper(),
            host=_env("OWLETLY_BRAIN_HOST", "127.0.0.1"),
            port=_env_int("OWLETLY_BRAIN_PORT", 8090),
            llm_provider=_env("OWLETLY_BRAIN_LLM_PROVIDER", "auto").lower(),
            llm_model=_env("OWLETLY_BRAIN_LLM_MODEL", "claude-sonnet-5-5"),
            llm_max_tokens=_env_int("OWLETLY_BRAIN_LLM_MAX_TOKENS", 16000),
            llm_effort=_env("OWLETLY_BRAIN_LLM_EFFORT", "low").lower(),
            llm_timeout_s=_env_float("OWLETLY_BRAIN_LLM_TIMEOUT_S", 15.0),
            llm_fallbacks=_env("OWLETLY_BRAIN_LLM_FALLBACKS", "default").lower(),
            anthropic_api_key=os.environ.get("ANTHROPIC_API_KEY") or None,
            embed_provider=_env("OWLETLY_BRAIN_EMBED_PROVIDER", "hash").lower(),
            embed_model=_env("OWLETLY_BRAIN_EMBED_MODEL", "intfloat/multilingual-e5-small"),
            stt_provider=_env("OWLETLY_BRAIN_STT_PROVIDER", "none").lower(),
            tts_provider=_env("OWLETLY_BRAIN_TTS_PROVIDER", "none").lower(),
            default_language=_env("OWLETLY_BRAIN_DEFAULT_LANGUAGE", "banglish").lower(),
            intent_min_score=_env_float("OWLETLY_BRAIN_INTENT_MIN_SCORE", 1.0),
            mixed_minority_share=_env_float("OWLETLY_BRAIN_MIXED_MINORITY_SHARE", 0.2),
            api_key=os.environ.get("OWLETLY_BRAIN_API_KEY") or None,
            max_body_bytes=_env_int("OWLETLY_BRAIN_MAX_BODY_BYTES", 1_048_576),
            max_audio_body_bytes=_env_int("OWLETLY_BRAIN_MAX_AUDIO_BODY_BYTES", 15_728_640),
            max_text_chars=_env_int("OWLETLY_BRAIN_MAX_TEXT_CHARS", 4000),
            max_embed_texts=_env_int("OWLETLY_BRAIN_MAX_EMBED_TEXTS", 256),
        )
        settings.validate()
        return settings

    def validate(self) -> None:
        if self.default_language not in LANGUAGES:
            raise ValueError(f"OWLETLY_BRAIN_DEFAULT_LANGUAGE must be one of {LANGUAGES}")
        if self.llm_provider not in ("auto", "anthropic", "none"):
            raise ValueError("OWLETLY_BRAIN_LLM_PROVIDER must be auto|anthropic|none")
        if self.llm_effort not in ("low", "medium", "high", "xhigh", "max"):
            raise ValueError("OWLETLY_BRAIN_LLM_EFFORT must be low|medium|high|xhigh|max")
        if self.llm_fallbacks not in ("default", "off"):
            raise ValueError("OWLETLY_BRAIN_LLM_FALLBACKS must be default|off")
        if self.embed_provider not in ("hash", "e5", "auto"):
            raise ValueError("OWLETLY_BRAIN_EMBED_PROVIDER must be hash|e5|auto")
        if not 0.0 < self.mixed_minority_share < 0.5:
            raise ValueError("OWLETLY_BRAIN_MIXED_MINORITY_SHARE must be in (0, 0.5)")
        if self.llm_max_tokens < 256:
            raise ValueError("OWLETLY_BRAIN_LLM_MAX_TOKENS must be >= 256 (thinking tokens count toward it)")
        if self.max_text_chars < 1 or self.max_embed_texts < 1:
            raise ValueError("OWLETLY_BRAIN_MAX_TEXT_CHARS and OWLETLY_BRAIN_MAX_EMBED_TEXTS must be >= 1")
        if not 0 < self.port < 65536:
            raise ValueError("OWLETLY_BRAIN_PORT must be a TCP port")
