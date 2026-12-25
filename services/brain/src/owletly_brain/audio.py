"""WAV in and out for the speech providers and their evaluation (beta A13 part 2), on the standard library only.

* :func:`decode_wav` reads what a speech server or a phone line hands over: PCM 8/16-bit, 32-bit float, G.711 µ-law and
  A-law (what Asterisk records), mono or mixed down; a streamed header (data size 0 or 0xFFFFFFFF) reads to the end.
  Other RIFF chunks are kept by id (the TTS simulator's ``owlt`` chunk carries the text it spoke).
* :func:`encode_wav` writes 16-bit PCM mono, the format owletly-voice-gateway plays (it resamples to 8 kHz itself), or
  G.711 µ-law (``mulaw=True``: half the size, exactly what the line carried; the recorded-call fixture).
* :func:`telephone_channel` is what a call does to a prompt: down to 8 kHz, through G.711 µ-law and back, so the
  word-accuracy evaluation hears the voice as a customer's phone does.

Samples are ``array('h')`` (signed 16-bit). No numpy: the brain's image stays small, and a prompt is a few seconds.
"""

from __future__ import annotations

import math
import struct
from array import array
from dataclasses import dataclass, field

PHONE_RATE = 8000

_FORMAT_PCM, _FORMAT_FLOAT, _FORMAT_ALAW, _FORMAT_MULAW, _FORMAT_EXTENSIBLE = 1, 3, 6, 7, 0xFFFE


class AudioError(ValueError):
    """Audio the brain cannot read."""


@dataclass(slots=True)
class Audio:
    samples: array  # array('h'), mono
    rate: int
    chunks: dict[str, bytes] = field(default_factory=dict)  # other RIFF chunks by id (e.g. "owlt")

    @property
    def seconds(self) -> float:
        return len(self.samples) / self.rate if self.rate else 0.0


# ------------------------------------------------------------------------------------- G.711 -----
def _mulaw_decode(b: int) -> int:
    b = ~b & 0xFF
    sign, exponent, mantissa = b & 0x80, (b >> 4) & 0x07, b & 0x0F
    magnitude = ((mantissa << 3) + 0x84) << exponent
    magnitude -= 0x84
    return -magnitude if sign else magnitude


def _alaw_decode(b: int) -> int:
    b ^= 0x55
    sign, exponent, mantissa = b & 0x80, (b >> 4) & 0x07, b & 0x0F
    magnitude = (mantissa << 4) + 8
    if exponent:
        magnitude = (magnitude + 0x100) << (exponent - 1)
    return magnitude if sign else -magnitude


_MULAW = array("h", (_mulaw_decode(i) for i in range(256)))
_ALAW = array("h", (_alaw_decode(i) for i in range(256)))


def mulaw_encode_sample(s: int) -> int:
    """One 16-bit sample to G.711 µ-law (ITU-T G.711, the Sun reference algorithm)."""
    bias, clip = 0x84, 32635
    sign = 0x80 if s < 0 else 0
    s = min(clip, -s if s < 0 else s) + bias
    exponent = max(0, s.bit_length() - 8)
    exponent = min(exponent, 7)
    mantissa = (s >> (exponent + 3)) & 0x0F
    return ~(sign | (exponent << 4) | mantissa) & 0xFF


# µ-law of every 16-bit value, by (sample >> 2): G.711 keeps 14 bits, so this is exact and fast
_MULAW_ENC = bytes(mulaw_encode_sample(i << 2) for i in range(-8192, 8192))


def mulaw_encode(samples: array) -> bytes:
    return bytes(_MULAW_ENC[(s >> 2) + 8192] for s in samples)


def mulaw_decode(data: bytes) -> array:
    return array("h", (_MULAW[b] for b in data))


# ---------------------------------------------------------------------------------------- WAV -----
def decode_wav(data: bytes) -> Audio:
    if len(data) < 12 or data[0:4] != b"RIFF" or data[8:12] != b"WAVE":
        raise AudioError("not a RIFF/WAVE file")
    fmt: tuple[int, int, int, int] | None = None
    chunks: dict[str, bytes] = {}
    pcm: bytes | None = None
    p = 12
    while p + 8 <= len(data):
        cid = data[p : p + 4].decode("latin-1")
        size = struct.unpack_from("<I", data, p + 4)[0]
        body = p + 8
        if cid == "data":
            end = len(data) if size in (0, 0xFFFFFFFF) or body + size > len(data) else body + size
            pcm = data[body:end]
            p = end + (end - body) % 2
            continue
        if body + size > len(data):
            raise AudioError("truncated WAV chunk")
        if cid == "fmt ":
            if size < 16:
                raise AudioError("short WAV format chunk")
            tag, channels, rate = struct.unpack_from("<HHI", data, body)
            bits = struct.unpack_from("<H", data, body + 14)[0]
            if tag == _FORMAT_EXTENSIBLE and size >= 26:
                tag = struct.unpack_from("<H", data, body + 24)[0]
            fmt = (tag, channels, rate, bits)
        else:
            chunks[cid] = data[body : body + size]
        p = body + size + size % 2
    if fmt is None:
        raise AudioError("WAV without a format chunk")
    if pcm is None:
        raise AudioError("WAV without data")
    tag, channels, rate, bits = fmt
    if not 1 <= channels <= 8:
        raise AudioError(f"{channels} channels")
    if not 4000 <= rate <= 192_000:
        raise AudioError(f"sample rate {rate}")
    return Audio(_mono(pcm, tag, channels, bits), rate, chunks)


def _mono(pcm: bytes, tag: int, channels: int, bits: int) -> array:
    if tag == _FORMAT_PCM and bits == 16:
        frames = array("h")
        frames.frombytes(pcm[: len(pcm) - len(pcm) % 2])
        if struct.pack("=H", 1) != b"\x01\x00":
            frames.byteswap()
    elif tag == _FORMAT_PCM and bits == 8:
        frames = array("h", ((b - 128) << 8 for b in pcm))
    elif tag == _FORMAT_FLOAT and bits == 32:
        n = len(pcm) // 4
        frames = array(
            "h", (max(-32768, min(32767, round(v * 32767))) for v in struct.unpack(f"<{n}f", pcm[: n * 4]))
        )
    elif tag == _FORMAT_MULAW and bits == 8:
        frames = mulaw_decode(pcm)
    elif tag == _FORMAT_ALAW and bits == 8:
        frames = array("h", (_ALAW[b] for b in pcm))
    else:
        raise AudioError(
            f"WAV format {tag} with {bits} bits is not supported (PCM 8/16, float 32, µ-law, A-law)"
        )
    if channels == 1:
        return frames
    n = len(frames) // channels
    return array("h", (sum(frames[i * channels : (i + 1) * channels]) // channels for i in range(n)))


def encode_wav(
    samples: array, rate: int, *, chunks: dict[str, bytes] | None = None, mulaw: bool = False
) -> bytes:
    """A mono WAV: 16-bit PCM, or G.711 µ-law with ``mulaw``; ``chunks`` (4-character ids) are written before the data."""
    if mulaw:
        body, tag, bits, fmt_extra = mulaw_encode(samples), _FORMAT_MULAW, 8, struct.pack("<H", 0)
    else:
        le = array("h", samples)
        if struct.pack("=H", 1) != b"\x01\x00":
            le.byteswap()
        body, tag, bits, fmt_extra = le.tobytes(), _FORMAT_PCM, 16, b""
    block = bits // 8
    fmt = struct.pack("<HHIIHH", tag, 1, rate, rate * block, block, bits) + fmt_extra
    out = [b"fmt ", struct.pack("<I", len(fmt)), fmt]
    for cid, payload in (chunks or {}).items():
        if len(cid) != 4:
            raise ValueError(f"RIFF chunk id {cid!r} must be 4 characters")
        out += [cid.encode("latin-1"), struct.pack("<I", len(payload)), payload, b"\x00" * (len(payload) % 2)]
    if mulaw:  # non-PCM formats carry a fact chunk with the sample count
        out += [b"fact", struct.pack("<II", 4, len(samples))]
    out += [b"data", struct.pack("<I", len(body)), body, b"\x00" * (len(body) % 2)]
    riff = b"".join(out)
    return b"RIFF" + struct.pack("<I", 4 + len(riff)) + b"WAVE" + riff


# --------------------------------------------------------------------------------- processing -----
def resample(samples: array, rate: int, to: int) -> array:
    """Linear interpolation; down-sampling first averages over the ratio (a crude low-pass, enough for speech)."""
    if rate == to or not samples:
        return array("h", samples)
    src = samples
    ratio = rate / to
    if ratio > 1.5:
        k = int(ratio)
        n = len(src) - k + 1
        avg = array("h", (sum(src[i : i + k]) // k for i in range(max(0, n))))
        src = avg or src
    n = max(1, int(len(samples) * to / rate))
    last = len(src) - 1
    out = array("h", bytes(2 * n))
    for i in range(n):
        x = i * ratio
        j = int(x)
        if j >= last:
            out[i] = src[last]
            continue
        f = x - j
        out[i] = int(src[j] + (src[j + 1] - src[j]) * f)
    return out


def silence(seconds: float, rate: int) -> array:
    return array("h", bytes(2 * max(0, round(seconds * rate))))


def telephone_channel(audio: Audio) -> Audio:
    """The prompt as the customer's phone hears it: 8 kHz, G.711 µ-law encoded and decoded."""
    narrow = resample(audio.samples, audio.rate, PHONE_RATE)
    return Audio(mulaw_decode(mulaw_encode(narrow)), PHONE_RATE)


def voiced_seconds(samples: array, rate: int, threshold: int = 300, frame_ms: int = 20) -> float:
    """Seconds of 20 ms frames whose RMS is above ``threshold``: speech, not silence (owletly-voice-gateway's
    ``speech.VoicedSeconds``)."""
    frame = max(1, rate * frame_ms // 1000)
    voiced = 0
    for i in range(0, len(samples) - frame + 1, frame):
        window = samples[i : i + frame]
        if math.sqrt(sum(s * s for s in window) / frame) > threshold:
            voiced += 1
    return voiced * frame / rate
