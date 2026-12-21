"""Text-to-speech (Bengali voice confirmation calls) provider interface.

Only the offline :class:`NoTTS` ships today; ``POST /v1/tts`` answers ``501`` problem+json while it
is selected. The SSML produced by :mod:`owletly_brain.voice` is standard W3C SSML 1.1 (``<speak>``,
``<break>``, ``<say-as interpret-as="telephone">``) so a real engine (Azure ``bn-BD-NabanitaNeural`` /
``bn-BD-PradeepNeural``, Google ``bn-IN`` voices, a self-hosted VITS model …) can consume it
directly: implement :class:`TextToSpeech` and register it in :func:`build_tts_provider`.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Protocol, runtime_checkable

from ..config import Settings


@dataclass(frozen=True, slots=True)
class SpeechAudio:
    audio: bytes
    content_type: str  # e.g. audio/mpeg, audio/wav
    provider: str = ""


@runtime_checkable
class TextToSpeech(Protocol):
    name: str

    @property
    def configured(self) -> bool: ...

    async def synthesize(
        self, *, text: str | None, ssml: str | None, language: str, voice: str | None
    ) -> SpeechAudio: ...


class NoTTS:
    name = "none"

    @property
    def configured(self) -> bool:
        return False

    async def synthesize(
        self, *, text: str | None, ssml: str | None, language: str, voice: str | None
    ) -> SpeechAudio:
        raise NotImplementedError("no text-to-speech provider configured")


TTS_PROVIDERS: dict[str, type] = {"none": NoTTS}


def build_tts_provider(settings: Settings) -> TextToSpeech:
    try:
        return TTS_PROVIDERS[settings.tts_provider]()
    except KeyError as exc:
        raise ValueError(
            f"OWLETLY_BRAIN_TTS_PROVIDER={settings.tts_provider!r} is not built in; available: {sorted(TTS_PROVIDERS)}"
        ) from exc
