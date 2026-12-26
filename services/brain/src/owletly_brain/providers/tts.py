"""Text-to-speech: the Bangla voice of shield's confirmation calls (``POST /v1/tts``; beta A13 part 2, ADR-0032).

``OWLETLY_BRAIN_TTS_PROVIDER`` picks one:

``none`` (default)
    ``/v1/tts`` answers ``501`` problem+json; owletly-voice-gateway then speaks with espeak-ng's Bengali voice.
``selfhosted``
    a speech server Owletly runs itself (D-1685: a customer's name, order and address are never sent to a speech
    vendor), speaking the OpenAI audio dialect ``POST {OWLETLY_BRAIN_TTS_URL}/audio/speech`` with
    ``response_format: wav``, which the common self-hosted servers serve for a Bangla VITS-family model (under a
    licence that allows commercial use; kb/runbooks/voice.md §9.2). ``OWLETLY_BRAIN_TTS_MODEL`` and ``_VOICE`` are
    passed as they are; ``_LANGUAGES`` (default ``bn``) lists what its model speaks, any other language answers ``501``
    so the gateway's espeak-ng speaks it.
``simulator``
    offline and deterministic, for tests and the end-to-end call (never in production: the brain refuses it there):
    a tone per word, as long as a word takes to say, a pause per ``<break/>``, and the text it spoke in a RIFF chunk
    ``owlt`` that the STT simulator reads back.

The SSML of :mod:`owletly_brain.voice` is W3C SSML 1.1 with the numbers already spelled out as words; the servers above
read plain text, so :func:`ssml_segments` splits it at every ``<break/>`` into text pieces and pauses, a
``<say-as interpret-as="telephone">`` is read digit by digit (``characters``: one character at a time), and the
pieces' audio is joined with the pauses' silence.
Each piece is cached (the script's fixed sentences repeat across calls; ai.md §8 "pre-rendered per segment"). The answer
is 16-bit PCM mono WAV at the server's rate (the gateway resamples to 8 kHz). Texts are never logged.
"""

from __future__ import annotations

import asyncio
import contextlib
import hashlib
import html
import json
import math
import re
from array import array
from collections import OrderedDict
from dataclasses import dataclass
from typing import Protocol, runtime_checkable

import httpx

from ..audio import Audio, AudioError, decode_wav, encode_wav, resample, silence
from ..config import Settings


@dataclass(frozen=True, slots=True)
class SpeechAudio:
    audio: bytes
    content_type: str  # e.g. audio/mpeg, audio/wav
    provider: str = ""


class SpeechError(Exception):
    """A speech provider failed: ``reason`` is a short machine word (``timeout``, ``connection``, ``auth``,
    ``api_status_<code>``, ``bad_response``, ``empty``); ``/v1/tts`` and ``/v1/stt`` answer 503 with it."""

    def __init__(self, reason: str, detail: str = "") -> None:
        super().__init__(detail or reason)
        self.reason = reason


class LanguageNotSupported(SpeechError):
    """The provider's model does not speak this language: ``501``, so the caller's next provider speaks."""

    def __init__(self, language: str) -> None:
        super().__init__("language_not_supported", f"the configured voice does not speak {language!r}")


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


# ----------------------------------------------------------------------------- SSML → speech -----
_BREAK_RE = re.compile(r"<break\b([^>]*)/?>", re.IGNORECASE)
_TIME_RE = re.compile(r"""time\s*=\s*["']\s*(\d+(?:\.\d+)?)\s*(ms|s)\s*["']""", re.IGNORECASE)
_STRENGTH_MS = {"none": 0, "x-weak": 100, "weak": 200, "medium": 400, "strong": 700, "x-strong": 1000}
_STRENGTH_RE = re.compile(r"""strength\s*=\s*["'](\S+?)["']""", re.IGNORECASE)
_TELEPHONE_RE = re.compile(
    r"""<say-as\b[^>]*interpret-as\s*=\s*["']telephone["'][^>]*>(.*?)</say-as>""", re.IGNORECASE | re.DOTALL
)
_CHARACTERS_RE = re.compile(
    r"""<say-as\b[^>]*interpret-as\s*=\s*["'](?:characters|spell-out)["'][^>]*>(.*?)</say-as>""",
    re.IGNORECASE | re.DOTALL,
)
_TAG_RE = re.compile(r"<[^>]*>")
_SPACE_RE = re.compile(r"\s+")
_BN_DIGIT_WORDS = ("শূন্য", "এক", "দুই", "তিন", "চার", "পাঁচ", "ছয়", "সাত", "আট", "নয়")
_EN_DIGIT_WORDS = ("zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine")
_BN_DIGITS = "০১২৩৪৫৬৭৮৯"
MAX_PAUSE_MS = 3000


@dataclass(frozen=True, slots=True)
class Segment:
    text: str  # what to say ("" for a pause alone)
    pause_ms: int = 0  # silence after it


def _digits_as_words(raw: str, language: str) -> str:
    words = _EN_DIGIT_WORDS if language == "en" else _BN_DIGIT_WORDS
    out = []
    for ch in html.unescape(_TAG_RE.sub("", raw)):
        if ch.isascii() and ch.isdigit():
            out.append(words[int(ch)])
        elif ch in _BN_DIGITS:
            out.append(words[_BN_DIGITS.index(ch)])
        elif ch == "+":
            out.append("plus" if language == "en" else "প্লাস")
    return " ".join(out)


def _characters(raw: str, language: str) -> str:
    """A code read character by character: digits as words, letters one by one, separators dropped."""
    out = []
    for ch in html.unescape(_TAG_RE.sub("", raw)):
        if ch.isdigit() or ch in _BN_DIGITS:
            out.append(_digits_as_words(ch, language))
        elif ch.isalpha():
            out.append(ch)
    return " ".join(out)


def _pause_ms(attrs: str) -> int:
    m = _TIME_RE.search(attrs)
    if m:
        value = float(m.group(1)) * (1000 if m.group(2).lower() == "s" else 1)
        return min(MAX_PAUSE_MS, round(value))
    s = _STRENGTH_RE.search(attrs)
    return _STRENGTH_MS.get(s.group(1).lower(), 400) if s else 400


def _plain(fragment: str) -> str:
    return _SPACE_RE.sub(" ", html.unescape(_TAG_RE.sub(" ", fragment))).strip()


def ssml_segments(ssml: str, language: str = "bn") -> list[Segment]:
    """The SSML as text pieces and the pauses between them (telephone numbers read digit by digit)."""
    body = _TELEPHONE_RE.sub(lambda m: " " + _digits_as_words(m.group(1), language) + " ", ssml)
    body = _CHARACTERS_RE.sub(lambda m: " " + _characters(m.group(1), language) + " ", body)
    segments: list[Segment] = []
    pos = 0
    for m in _BREAK_RE.finditer(body):
        segments.append(Segment(_plain(body[pos : m.start()]), _pause_ms(m.group(1))))
        pos = m.end()
    segments.append(Segment(_plain(body[pos:])))
    merged: list[Segment] = []
    for seg in segments:  # a pause with nothing before it lengthens the previous one
        if not seg.text and merged:
            merged[-1] = Segment(merged[-1].text, min(MAX_PAUSE_MS, merged[-1].pause_ms + seg.pause_ms))
        elif seg.text or seg.pause_ms:
            merged.append(seg)
    return [s for s in merged if s.text or s.pause_ms]


def spoken_text(text: str | None = None, ssml: str | None = None, language: str = "bn") -> str:
    """What a voice says for a prompt: the SSML's words (pauses as commas are dropped), or the text."""
    if ssml and ssml.strip():
        return " ".join(s.text for s in ssml_segments(ssml, language) if s.text)
    return _plain(text or "")


def _segments(text: str | None, ssml: str | None, language: str) -> list[Segment]:
    if ssml and ssml.strip():
        return ssml_segments(ssml, language)
    plain = _plain(text or "")
    return [Segment(plain)] if plain else []


def _join(pieces: list[tuple[Audio, int]]) -> tuple[array, int]:
    """The pieces' samples at the first piece's rate, each followed by its pause."""
    rate = pieces[0][0].rate
    out = array("h")
    for audio, pause_ms in pieces:
        out.extend(audio.samples if audio.rate == rate else resample(audio.samples, audio.rate, rate))
        if pause_ms:
            out.extend(silence(pause_ms / 1000, rate))
    return out, rate


# ------------------------------------------------------------------------------------ simulator -----
SIM_ENGINE = "owletly-tts-simulator"
SIM_RATE = 16_000
SIM_CHUNK = "owlt"


def _word_tone(word: str, rate: int) -> array:
    # about the time the word takes to say: 90 ms + 55 ms a letter, 120-900 ms; its pitch from the word, 180-420 Hz
    letters = sum(1 for ch in word if ch.isalnum() or "ঀ" <= ch <= "৿")
    seconds = min(0.9, max(0.12, 0.09 + 0.055 * letters))
    pitch = 180 + int.from_bytes(hashlib.sha256(word.encode()).digest()[:2], "big") % 240
    n = round(seconds * rate)
    fade = max(1, rate // 100)
    out = array("h", bytes(2 * n))
    for i in range(n):
        env = min(1.0, i / fade, (n - i) / fade)
        t = i / rate
        v = 0.6 * math.sin(2 * math.pi * pitch * t) + 0.3 * math.sin(4 * math.pi * pitch * t)
        out[i] = int(9000 * env * v)
    return out


class SimulatedTTS:
    """Deterministic tones for each word (see the module docstring); the same text always gives the same bytes."""

    name = "simulator"

    def __init__(self, languages: tuple[str, ...] = ("bn", "en")) -> None:
        self.languages = languages

    @property
    def configured(self) -> bool:
        return True

    def render(self, *, text: str | None, ssml: str | None, language: str) -> bytes:
        if language not in self.languages:
            raise LanguageNotSupported(language)
        segments = _segments(text, ssml, language)
        if not any(s.text for s in segments):
            raise SpeechError("empty", "nothing to say")
        out = array("h")
        for seg in segments:
            for i, word in enumerate(seg.text.split()):
                if i:
                    out.extend(silence(0.08, SIM_RATE))
                out.extend(_word_tone(word, SIM_RATE))
            out.extend(silence(max(seg.pause_ms, 120) / 1000, SIM_RATE))
        meta = {
            "engine": SIM_ENGINE,
            "version": 1,
            "language": language,
            "text": spoken_text(text, ssml, language),
        }
        chunk = json.dumps(meta, ensure_ascii=False, sort_keys=True).encode()
        return encode_wav(out, SIM_RATE, chunks={SIM_CHUNK: chunk})

    async def synthesize(
        self, *, text: str | None, ssml: str | None, language: str, voice: str | None
    ) -> SpeechAudio:
        return SpeechAudio(self.render(text=text, ssml=ssml, language=language), "audio/wav", self.name)


# ---------------------------------------------------------------------------------- self-hosted -----
CACHE_ENTRIES = 256
CACHE_BYTES = 32 << 20  # 32 MiB of decoded pieces at most


class SelfHostedTTS:
    """A speech server Owletly runs, over the OpenAI audio dialect (``POST {url}/audio/speech``). ``transport`` may
    be injected (tests)."""

    name = "selfhosted"

    def __init__(
        self,
        *,
        url: str,
        model: str,
        voice: str = "",
        api_key: str | None = None,
        timeout_s: float = 20.0,
        languages: tuple[str, ...] = ("bn",),
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self.url = url.rstrip("/")
        self.model = model
        self.voice = voice
        self.languages = languages
        self._api_key = api_key
        self._timeout_s = timeout_s
        self._transport = transport
        self._client: httpx.AsyncClient | None = None
        self._loop: asyncio.AbstractEventLoop | None = None
        self._cache: OrderedDict[str, Audio] = OrderedDict()
        self._cache_bytes = 0

    @property
    def configured(self) -> bool:
        return True

    def _http(self) -> httpx.AsyncClient:
        loop = asyncio.get_running_loop()
        if self._client is None or self._loop is not loop or self._client.is_closed:
            headers = {
                "content-type": "application/json",
                "accept": "audio/wav",
                "user-agent": "owletly-brain",
            }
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
            with contextlib.suppress(RuntimeError):  # its loop may be gone (TestClient)
                await self._client.aclose()
            self._client = None

    def _remember(self, key: str, audio: Audio) -> None:
        self._cache[key] = audio
        self._cache_bytes += len(audio.samples) * 2
        while self._cache and (len(self._cache) > CACHE_ENTRIES or self._cache_bytes > CACHE_BYTES):
            _, old = self._cache.popitem(last=False)
            self._cache_bytes -= len(old.samples) * 2

    async def _piece(self, text: str, voice: str) -> Audio:
        key = hashlib.sha256(json.dumps([self.model, voice, text], ensure_ascii=False).encode()).hexdigest()
        if (hit := self._cache.get(key)) is not None:
            self._cache.move_to_end(key)
            return hit
        body: dict[str, object] = {"model": self.model, "input": text, "response_format": "wav"}
        if voice:
            body["voice"] = voice
        try:
            resp = await self._http().post("audio/speech", json=body)
        except httpx.TimeoutException as exc:
            raise SpeechError("timeout") from exc
        except httpx.HTTPError as exc:
            raise SpeechError("connection", type(exc).__name__) from exc
        if resp.status_code in (401, 403):
            raise SpeechError("auth", f"HTTP {resp.status_code}")
        if resp.status_code != 200:
            raise SpeechError(f"api_status_{resp.status_code}")
        try:
            audio = decode_wav(resp.content)
        except AudioError as exc:
            ctype = resp.headers.get("content-type", "")
            raise SpeechError("bad_response", f"not a WAV the brain reads ({ctype}): {exc}") from exc
        if not audio.samples:
            raise SpeechError("empty", "the server returned no audio")
        self._remember(key, audio)
        return audio

    async def synthesize(
        self, *, text: str | None, ssml: str | None, language: str, voice: str | None
    ) -> SpeechAudio:
        if language not in self.languages:
            raise LanguageNotSupported(language)
        segments = _segments(text, ssml, language)
        pieces: list[tuple[Audio, int]] = []
        for seg in segments:
            if seg.text:
                pieces.append((await self._piece(seg.text, voice or self.voice), seg.pause_ms))
            elif pieces:
                pieces[-1] = (pieces[-1][0], pieces[-1][1] + seg.pause_ms)
        if not pieces:
            raise SpeechError("empty", "nothing to say")
        samples, rate = _join(pieces)
        return SpeechAudio(encode_wav(samples, rate), "audio/wav", self.name)


TTS_PROVIDERS: dict[str, type] = {"none": NoTTS, "simulator": SimulatedTTS, "selfhosted": SelfHostedTTS}


def build_tts_provider(settings: Settings) -> TextToSpeech:
    match settings.tts_provider:
        case "none":
            return NoTTS()
        case "simulator":
            return SimulatedTTS()
        case "selfhosted":
            return SelfHostedTTS(
                url=settings.tts_url,
                model=settings.tts_model,
                voice=settings.tts_voice,
                api_key=settings.tts_api_key,
                timeout_s=settings.tts_timeout_s,
                languages=settings.tts_languages,
            )
    raise ValueError(
        f"OWLETLY_BRAIN_TTS_PROVIDER={settings.tts_provider!r} is not built in; available: {sorted(TTS_PROVIDERS)}"
    )
