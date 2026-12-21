"""Pluggable model providers: LLM (Claude), speech-to-text and text-to-speech.

Every provider has an offline "none" implementation so the service always boots without
credentials; endpoints that genuinely need a provider return ``501`` problem+json instead.
"""

from .llm import AnthropicProvider, LLMError, LLMProvider, LLMResult, NoLLM, build_llm_provider
from .stt import NoSTT, SpeechToText, Transcript, build_stt_provider
from .tts import NoTTS, SpeechAudio, TextToSpeech, build_tts_provider

__all__ = [
    "AnthropicProvider",
    "LLMError",
    "LLMProvider",
    "LLMResult",
    "NoLLM",
    "NoSTT",
    "NoTTS",
    "SpeechAudio",
    "SpeechToText",
    "TextToSpeech",
    "Transcript",
    "build_llm_provider",
    "build_stt_provider",
    "build_tts_provider",
]
