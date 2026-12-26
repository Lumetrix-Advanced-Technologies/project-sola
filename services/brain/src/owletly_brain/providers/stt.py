"""Speech-to-text: customer voice notes and, later, spoken answers on a call (``POST /v1/stt``; beta A13 part 2,
ADR-0032).

``OWLETLY_BRAIN_STT_PROVIDER`` picks one:

``none`` (default)
    ``/v1/stt`` answers ``501`` problem+json.
``selfhosted``
    a Whisper-class recogniser Owletly runs itself (whisper.cpp's server, faster-whisper behind an OpenAI-compatible
    server, a Bangla fine-tune; kb/runbooks/voice.md §9), over the OpenAI audio dialect
    ``POST {OWLETLY_BRAIN_STT_URL}/audio/transcriptions`` (multipart ``file``, ``model``, ``language``,
    ``response_format=verbose_json``, ``temperature=0``). A customer's voice is personal data: it never goes to a
    speech vendor (D-1685), and the brain refuses a hosted-inference URL.
``simulator``
    offline and deterministic, for tests (refused in production): it reads back the text the TTS simulator wrote into
    its audio (the ``owlt`` chunk), optionally with a word error rate it was built with (the evaluation's own test);
    any other audio transcribes to nothing, with confidence 0.

Transcripts are untrusted input (ai.md §8): they go through ``/v1/understand`` like any customer text and are never
logged.
"""

from __future__ import annotations

import asyncio
import contextlib
import hashlib
import json
import math
from dataclasses import dataclass, field
from typing import Protocol, runtime_checkable

import httpx

from ..audio import AudioError, decode_wav
from ..config import Settings
from .tts import SIM_CHUNK, SIM_ENGINE, SpeechError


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


# ------------------------------------------------------------------------------------ simulator -----
SIM_FILLER = "উম"


def _corrupt(words: list[str], rate: float) -> list[str]:
    """A deterministic share ``rate`` of the words recognised wrongly: substituted, dropped or doubled by turns."""
    out: list[str] = []
    for i, word in enumerate(words):
        h = int.from_bytes(hashlib.sha256(f"{i}:{word}".encode()).digest()[:8], "big") / 2**64
        if h >= rate:
            out.append(word)
            continue
        match i % 3:
            case 0:
                out.append(SIM_FILLER)  # substitution
            case 1:
                pass  # deletion
            case _:
                out += [word, SIM_FILLER]  # insertion
    return out


class SimulatedSTT:
    name = "simulator"

    def __init__(self, error_rate: float = 0.0) -> None:
        if not 0.0 <= error_rate <= 1.0:
            raise ValueError("error_rate must be in [0, 1]")
        self.error_rate = error_rate

    @property
    def configured(self) -> bool:
        return True

    async def transcribe(self, audio: bytes, *, content_type: str, language: str) -> Transcript:
        try:
            decoded = decode_wav(audio)
        except AudioError:
            return Transcript("", language, 0.0, self.name)
        raw = decoded.chunks.get(SIM_CHUNK)
        try:
            meta = json.loads(raw.decode()) if raw else {}
        except (UnicodeDecodeError, ValueError):
            meta = {}
        if meta.get("engine") != SIM_ENGINE or not isinstance(meta.get("text"), str):
            return Transcript("", language, 0.0, self.name)
        words = _corrupt(meta["text"].split(), self.error_rate)
        return Transcript(
            " ".join(words), str(meta.get("language") or language), 1.0 - self.error_rate, self.name
        )


# ---------------------------------------------------------------------------------- self-hosted -----
_EXTENSIONS = {
    "audio/wav": "wav",
    "audio/x-wav": "wav",
    "audio/wave": "wav",
    "audio/ogg": "ogg",
    "audio/opus": "ogg",
    "audio/mpeg": "mp3",
    "audio/mp4": "m4a",
    "audio/aac": "aac",
    "audio/webm": "webm",
    "audio/flac": "flac",
    "audio/amr": "amr",
}


def _confidence(segments: list[dict[str, object]]) -> float | None:
    """Whisper's mean per-token log probability over the segments, as a probability (None when not reported)."""
    logprobs = [float(s["avg_logprob"]) for s in segments if isinstance(s.get("avg_logprob"), int | float)]
    if not logprobs:
        return None
    return round(min(1.0, max(0.0, math.exp(sum(logprobs) / len(logprobs)))), 3)


class SelfHostedSTT:
    """A recogniser Owletly runs, over ``POST {url}/audio/transcriptions``. ``transport`` may be injected (tests)."""

    name = "selfhosted"

    def __init__(
        self,
        *,
        url: str,
        model: str,
        api_key: str | None = None,
        timeout_s: float = 30.0,
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self.url = url.rstrip("/")
        self.model = model
        self._api_key = api_key
        self._timeout_s = timeout_s
        self._transport = transport
        self._client: httpx.AsyncClient | None = None
        self._loop: asyncio.AbstractEventLoop | None = None

    @property
    def configured(self) -> bool:
        return True

    def _http(self) -> httpx.AsyncClient:
        loop = asyncio.get_running_loop()
        if self._client is None or self._loop is not loop or self._client.is_closed:
            headers = {"user-agent": "owletly-brain"}
            if self._api_key:
                headers["authorization"] = f"Bearer {self._api_key}"
            self._client = httpx.AsyncClient(
                base_url=self.url + "/",
                headers=headers,
                timeout=httpx.Timeout(self._timeout_s, connect=min(5.0, self._timeout_s)),
                transport=self._transport,
            )
            self._loop = loop
        return self._client

    async def aclose(self) -> None:
        if self._client is not None:
            with contextlib.suppress(RuntimeError):
                await self._client.aclose()
            self._client = None

    async def transcribe(self, audio: bytes, *, content_type: str, language: str) -> Transcript:
        ctype = content_type.split(";")[0].strip().lower()
        files = {
            "file": (f"audio.{_EXTENSIONS.get(ctype, 'bin')}", audio, ctype or "application/octet-stream")
        }
        data = {"model": self.model, "response_format": "verbose_json", "temperature": "0"}
        if language in ("bn", "en"):  # Banglish and mixed speech: let the model detect
            data["language"] = language
        try:
            resp = await self._http().post("audio/transcriptions", files=files, data=data)
        except httpx.TimeoutException as exc:
            raise SpeechError("timeout") from exc
        except httpx.HTTPError as exc:
            raise SpeechError("connection", type(exc).__name__) from exc
        if resp.status_code in (401, 403):
            raise SpeechError("auth", f"HTTP {resp.status_code}")
        if resp.status_code != 200:
            raise SpeechError(f"api_status_{resp.status_code}")
        try:
            body = resp.json()
        except ValueError as exc:
            raise SpeechError("bad_response", "not JSON") from exc
        if not isinstance(body, dict) or not isinstance(body.get("text"), str):
            raise SpeechError("bad_response", "no text in the answer")
        raw_segments = body.get("segments")
        segments = [s for s in raw_segments if isinstance(s, dict)] if isinstance(raw_segments, list) else []
        detected = body.get("language")
        lang = language
        if isinstance(detected, str) and detected.lower() in ("bn", "bengali", "bangla"):
            lang = "bn"
        elif isinstance(detected, str) and detected.lower() in ("en", "english"):
            lang = "en"
        kept = [
            {k: s[k] for k in ("start", "end", "text", "avg_logprob", "no_speech_prob") if k in s}
            for s in segments
        ]
        return Transcript(" ".join(body["text"].split()), lang, _confidence(segments), self.name, kept)


STT_PROVIDERS: dict[str, type] = {"none": NoSTT, "simulator": SimulatedSTT, "selfhosted": SelfHostedSTT}


def build_stt_provider(settings: Settings) -> SpeechToText:
    match settings.stt_provider:
        case "none":
            return NoSTT()
        case "simulator":
            return SimulatedSTT()
        case "selfhosted":
            return SelfHostedSTT(
                url=settings.stt_url,
                model=settings.stt_model,
                api_key=settings.stt_api_key,
                timeout_s=settings.stt_timeout_s,
            )
    raise ValueError(
        f"OWLETLY_BRAIN_STT_PROVIDER={settings.stt_provider!r} is not built in; available: {sorted(STT_PROVIDERS)}"
    )
