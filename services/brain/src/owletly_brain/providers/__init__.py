"""Pluggable model providers: LLM (self-hosted, cheap APIs, Claude — as a chain), speech-to-text and text-to-speech.

Every provider has an offline "none" implementation so the service always boots without
credentials; endpoints that genuinely need a provider return ``501`` problem+json instead. Speech also has a
``simulator`` (tests) and a ``selfhosted`` adapter for a speech server Owletly runs (ADR-0032).
"""

from .chain import LLMScope, ProviderChain, build_chain, current_scope, llm_scope
from .llm import AnthropicProvider, LLMError, LLMProvider, LLMResult, NoLLM, build_llm_provider
from .openai_compat import OpenAICompatProvider
from .stt import NoSTT, SelfHostedSTT, SimulatedSTT, SpeechToText, Transcript, build_stt_provider
from .tts import (
    LanguageNotSupported,
    NoTTS,
    SelfHostedTTS,
    SimulatedTTS,
    SpeechAudio,
    SpeechError,
    TextToSpeech,
    build_tts_provider,
)

__all__ = [
    "AnthropicProvider",
    "LLMError",
    "LLMProvider",
    "LLMResult",
    "LLMScope",
    "LanguageNotSupported",
    "NoLLM",
    "NoSTT",
    "NoTTS",
    "OpenAICompatProvider",
    "ProviderChain",
    "SelfHostedSTT",
    "SelfHostedTTS",
    "SimulatedSTT",
    "SimulatedTTS",
    "SpeechAudio",
    "SpeechError",
    "SpeechToText",
    "TextToSpeech",
    "Transcript",
    "build_chain",
    "build_llm_provider",
    "build_stt_provider",
    "build_tts_provider",
    "current_scope",
    "llm_scope",
]
