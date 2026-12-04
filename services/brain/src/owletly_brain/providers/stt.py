"""Speech-to-text (customer voice notes → text) provider interface.

Only the offline :class:`NoSTT` ships today; ``POST /v1/stt`` answers ``501`` problem+json while it
is selected. To add a real Bengali recogniser (Google Cloud Speech ``bn-BD``, Azure Speech
``bn-IN``/``bn-BD``, a self-hosted Whisper/wav2vec2 fine-tune …): implement :class:`SpeechToText`
and register it in :func:`build_stt_provider` under a new ``OWLETLY_BRAIN_STT_PROVIDER`` value.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Protocol, runtime_checkable

from ..config import Settings


@dataclass(frozen=True, slots=True)
class Transcript:
    text: str
    language: str
    confidence: float | None = None
    provider: str = ""
    segments: list[dict[str, object]] = field(default_factory=list)


@runtime_checkable
class SpeechToText(Protocol):
    name: str

    @property
    def configured(self) -> bool: ...

    async def transcribe(self, audio: bytes, *, content_type: str, language: str) -> Transcript: ...


class NoSTT:
    name = "none"

    @property
    def configured(self) -> bool:
        return False

    async def transcribe(self, audio: bytes, *, content_type: str, language: str) -> Transcript:
        raise NotImplementedError("no speech-to-text provider configured")


STT_PROVIDERS: dict[str, type] = {"none": NoSTT}


def build_stt_provider(settings: Settings) -> SpeechToText:
    try:
        return STT_PROVIDERS[settings.stt_provider]()
    except KeyError as exc:
        raise ValueError(
            f"OWLETLY_BRAIN_STT_PROVIDER={settings.stt_provider!r} is not built in; available: {sorted(STT_PROVIDERS)}"
        ) from exc
