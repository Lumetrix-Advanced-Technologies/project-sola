"""The Bangla speech providers (beta A13 part 2, ADR-0032): SSML to speech pieces, WAV and G.711, the simulators, the
self-hosted adapters over the OpenAI audio dialect, their settings and ``/v1/tts`` / ``/v1/stt``."""

from __future__ import annotations

import asyncio
import base64
import json
import math
import os
from array import array
from pathlib import Path

import httpx
import pytest
from fastapi.testclient import TestClient

from owletly_brain.audio import (
    PHONE_RATE,
    AudioError,
    decode_wav,
    encode_wav,
    mulaw_decode,
    mulaw_encode,
    mulaw_encode_sample,
    resample,
    silence,
    telephone_channel,
    voiced_seconds,
)
from owletly_brain.config import Settings
from owletly_brain.main import create_app
from owletly_brain.providers.stt import SelfHostedSTT, SimulatedSTT, build_stt_provider
from owletly_brain.providers.tts import (
    SIM_CHUNK,
    LanguageNotSupported,
    SelfHostedTTS,
    SimulatedTTS,
    SpeechError,
    build_tts_provider,
    spoken_text,
    ssml_segments,
)
from owletly_brain.voice import build_call_script

from .test_api import assert_problem

REPO = Path(__file__).resolve().parents[3]
# the contract with owletly-voice-gateway: its brain provider decodes this (internal/speech, TestBrainSimulatorFixture)
GATEWAY_FIXTURE = (
    REPO / "services" / "telephony-gateway" / "internal" / "speech" / "testdata" / "brain_tts_simulator.wav"
)
GATEWAY_FIXTURE_PROMPT = {"text": "ধন্যবাদ, ভালো থাকবেন।", "language": "bn"}


def tone(seconds: float, rate: int, hz: float = 440.0, amp: int = 8000) -> array:
    return array(
        "h", (int(amp * math.sin(2 * math.pi * hz * i / rate)) for i in range(round(seconds * rate)))
    )


def run(coro):
    return asyncio.run(coro)


# --------------------------------------------------------------------------------- SSML → speech -----
def test_ssml_segments_split_at_breaks_and_read_numbers_digit_by_digit() -> None:
    ssml = (
        '<speak version="1.1" xml:lang="bn-BD">আসসালামু আলাইকুম। <break time="300ms"/> আপনি কি '
        '<say-as interpret-as="telephone">01712345678</say-as> নম্বর থেকে অর্ডার করেছেন?<break time="1.5s"/>'
        '<break strength="strong"/> অর্ডার নম্বর <say-as interpret-as="characters">DT-12</say-as>। R&amp;B</speak>'
    )
    segs = ssml_segments(ssml)
    assert [s.pause_ms for s in segs] == [300, 1500 + 700, 0]
    assert segs[0].text == "আসসালামু আলাইকুম।"
    assert "শূন্য এক সাত এক দুই তিন চার পাঁচ ছয় সাত আট নম্বর" in segs[1].text
    assert segs[2].text == "অর্ডার নম্বর D T এক দুই । R&B"
    assert ssml_segments('<speak><say-as interpret-as="telephone">+88017</say-as></speak>', "en")[0].text == (
        "plus eight eight zero one seven"
    )
    assert ssml_segments('<speak><break time="9s"/>hi</speak>')[0].pause_ms == 3000  # capped
    assert spoken_text(text="  ধন্যবাদ   আপু ") == "ধন্যবাদ আপু"
    assert spoken_text(ssml=ssml).startswith("আসসালামু আলাইকুম। আপনি কি শূন্য এক")


def test_every_turn_of_a_call_script_has_something_to_say() -> None:
    script = build_call_script(
        {
            "shop_name": "রং বাজার",
            "customer_phone": "01712345678",
            "order_number": "DT-1",
            "cod_amount_minor": 131000,
            "items": [{"name": "শাড়ি", "quantity": 2}],
            "address": "মিরপুর, ঢাকা",
        },
        "bn",
    )
    for turn in script.turns:
        said = spoken_text(ssml=turn.ssml)
        assert said and "<" not in said and "&" not in said, turn.id
    read = spoken_text(ssml=next(t for t in script.turns if t.id == "read_order").ssml)
    assert "এক হাজার তিনশো দশ টাকা" in read and "দুইটি শাড়ি" in read


# ------------------------------------------------------------------------------------------- WAV -----
def test_wav_round_trip_keeps_samples_and_chunks() -> None:
    s = tone(0.1, 16000)
    raw = encode_wav(s, 16000, chunks={"owlt": b'{"a":1}', "note": b"odd"})
    a = decode_wav(raw)
    assert a.rate == 16000 and a.samples == s and a.chunks == {"owlt": b'{"a":1}', "note": b"odd"}
    assert math.isclose(a.seconds, 0.1)


def test_wav_decodes_the_formats_servers_and_phones_hand_over() -> None:
    import struct

    def wav(tag: int, channels: int, rate: int, bits: int, data: bytes, size: int | None = None) -> bytes:
        fmt = struct.pack(
            "<HHIIHH", tag, channels, rate, rate * channels * bits // 8, channels * bits // 8, bits
        )
        body = (
            b"fmt "
            + struct.pack("<I", 16)
            + fmt
            + b"data"
            + struct.pack("<I", len(data) if size is None else size)
        )
        return b"RIFF" + struct.pack("<I", 4 + len(body) + len(data)) + b"WAVE" + body + data

    stereo = struct.pack("<4h", 1000, 3000, -1000, -3000)
    assert list(decode_wav(wav(1, 2, 8000, 16, stereo)).samples) == [2000, -2000]
    assert list(decode_wav(wav(1, 1, 8000, 8, bytes([128, 255, 0]))).samples) == [0, 127 << 8, -32768]
    assert list(decode_wav(wav(3, 1, 22050, 32, struct.pack("<2f", 0.5, -1.0))).samples) == [16384, -32767]
    # espeak-ng --stdout streams: the data size is 0xFFFFFFFF, read to the end
    streamed = decode_wav(wav(1, 1, 22050, 16, struct.pack("<3h", 1, 2, 3), size=0xFFFFFFFF))
    assert list(streamed.samples) == [1, 2, 3]
    # G.711 as Asterisk records it
    law = mulaw_encode(array("h", [0, 1000, -1000, 32000]))
    assert [
        abs(a - b) <= max(8, abs(b) // 16)
        for a, b in zip(decode_wav(wav(7, 1, 8000, 8, law)).samples, [0, 1000, -1000, 32000], strict=True)
    ] == [True] * 4
    alaw = decode_wav(wav(6, 1, 8000, 8, bytes([0xD5, 0x55, 0xAA, 0x2A]))).samples
    assert list(alaw) == [8, -8, 32256, -32256]
    for bad in (
        b"RIFX",
        wav(1, 1, 8000, 24, b"\0\0\0"),
        wav(1, 1, 100, 16, b"\0\0"),
        wav(1, 0, 8000, 16, b""),
    ):
        with pytest.raises(AudioError):
            decode_wav(bad)


def test_mulaw_is_g711() -> None:
    assert [mulaw_encode_sample(v) for v in (0, -1, 32767, -32768)] == [0xFF, 0x7F, 0x80, 0x00]
    assert mulaw_encode(array("h", [0, -4, 32767, -32768])) == bytes(
        [mulaw_encode_sample(v) for v in (0, -4, 32767, -32768)]
    )
    every = array("h", range(-32768, 32768, 7))
    back = mulaw_decode(mulaw_encode(every))
    assert max(abs(a - b) - abs(a) // 15 for a, b in zip(every, back, strict=True)) <= 140  # 8-bit companding
    assert decode_wav(encode_wav(every, 8000, mulaw=True)).samples == back


def test_telephone_channel_is_8khz_and_keeps_the_speech() -> None:
    clean = decode_wav(encode_wav(tone(0.5, 16000, 300) + silence(0.5, 16000), 16000))
    line = telephone_channel(clean)
    assert line.rate == PHONE_RATE and abs(len(line.samples) - 8000) <= 2
    assert math.isclose(voiced_seconds(line.samples, PHONE_RATE), 0.5, abs_tol=0.04)
    assert len(resample(array("h", range(100)), 8000, 16000)) == 200
    assert voiced_seconds(silence(1, 8000), 8000) == 0


# ------------------------------------------------------------------------------------- simulators -----
def test_tts_simulator_is_deterministic_audio_that_carries_its_text() -> None:
    tts = SimulatedTTS()
    ssml = '<speak>ধন্যবাদ আপু।<break time="700ms"/>ভালো থাকবেন।</speak>'
    one = run(tts.synthesize(text=None, ssml=ssml, language="bn", voice=None))
    two = run(tts.synthesize(text=None, ssml=ssml, language="bn", voice=None))
    assert one == two and one.content_type == "audio/wav" and one.provider == "simulator"
    audio = decode_wav(one.audio)
    assert audio.rate == 16000 and 1.0 < audio.seconds < 4.0
    assert 0.5 < voiced_seconds(audio.samples, audio.rate) < audio.seconds - 0.7  # words, pauses between
    assert json.loads(audio.chunks[SIM_CHUNK]) == {
        "engine": "owletly-tts-simulator",
        "language": "bn",
        "text": "ধন্যবাদ আপু। ভালো থাকবেন।",
        "version": 1,
    }
    with pytest.raises(LanguageNotSupported):
        run(SimulatedTTS(("bn",)).synthesize(text="hi", ssml=None, language="en", voice=None))
    with pytest.raises(SpeechError):
        run(tts.synthesize(text="  ", ssml=None, language="bn", voice=None))


def test_stt_simulator_reads_the_tts_simulator_back() -> None:
    spoken = run(
        SimulatedTTS().synthesize(text="আমি অর্ডার কনফার্ম করছি ভাই", ssml=None, language="bn", voice=None)
    )
    heard = run(SimulatedSTT().transcribe(spoken.audio, content_type="audio/wav", language="bn"))
    assert (heard.text, heard.language, heard.confidence, heard.provider) == (
        "আমি অর্ডার কনফার্ম করছি ভাই",
        "bn",
        1.0,
        "simulator",
    )
    noisy = run(SimulatedSTT(0.5).transcribe(spoken.audio, content_type="audio/wav", language="bn"))
    assert noisy.text != heard.text and noisy == run(
        SimulatedSTT(0.5).transcribe(spoken.audio, content_type="audio/wav", language="bn")
    )
    # anything else it cannot hear: nothing, confidence 0
    other = encode_wav(tone(0.2, 8000), 8000)
    assert run(SimulatedSTT().transcribe(other, content_type="audio/wav", language="bn")).text == ""
    assert run(SimulatedSTT().transcribe(b"OggS", content_type="audio/ogg", language="bn")).confidence == 0.0
    with pytest.raises(ValueError):
        SimulatedSTT(1.5)


# ----------------------------------------------------------------------------- self-hosted: TTS -----
class SpeechServer:
    """A fake of Owletly's speech servers (OpenAI audio dialect) for the adapters."""

    def __init__(
        self, status: int = 200, rate: int = 22050, body: bytes | None = None, ctype: str = "audio/wav"
    ):
        self.status, self.rate, self.body, self.ctype = status, rate, body, ctype
        self.requests: list[httpx.Request] = []
        self.transcript: dict = {
            "text": " ধন্যবাদ  আপু ",
            "language": "bengali",
            "segments": [{"start": 0, "end": 1.2, "text": "ধন্যবাদ আপু", "avg_logprob": -0.2, "tokens": [1, 2]}],
        }

    def handler(self, request: httpx.Request) -> httpx.Response:
        self.requests.append(request)
        if self.status != 200:
            return httpx.Response(self.status, json={"error": "nope"})
        if request.url.path.endswith("/audio/speech"):
            words = json.loads(request.content)["input"].split()
            body = (
                self.body
                if self.body is not None
                else encode_wav(tone(0.1 * len(words), self.rate), self.rate)
            )
            return httpx.Response(200, content=body, headers={"content-type": self.ctype})
        return httpx.Response(200, json=self.transcript)

    def transport(self) -> httpx.MockTransport:
        return httpx.MockTransport(self.handler)


def selfhosted_tts(server: SpeechServer, **kw) -> SelfHostedTTS:
    return SelfHostedTTS(
        url="http://tts:8000/v1/",
        model="owletly-bn-voice",
        voice="bn-female",
        api_key="k" * 32,
        transport=server.transport(),
        **kw,
    )


def test_selfhosted_tts_speaks_each_piece_and_joins_them_with_the_pauses() -> None:
    server = SpeechServer()
    tts = selfhosted_tts(server)
    ssml = '<speak>আসসালামু আলাইকুম।<break time="500ms"/>রং বাজার থেকে একটি কল।</speak>'
    out = run(tts.synthesize(text=None, ssml=ssml, language="bn", voice=None))
    assert out.provider == "selfhosted" and out.content_type == "audio/wav"
    audio = decode_wav(out.audio)
    assert audio.rate == 22050
    assert len(audio.samples) == round(0.2 * 22050) + round(0.5 * 22050) + round(0.5 * 22050)
    first = server.requests[0]
    assert (
        first.url == "http://tts:8000/v1/audio/speech"
        and first.headers["authorization"] == "Bearer " + "k" * 32
    )
    assert json.loads(first.content) == {
        "model": "owletly-bn-voice",
        "input": "আসসালামু আলাইকুম।",
        "voice": "bn-female",
        "response_format": "wav",
    }
    # the fixed pieces come from the cache the second time; a voice asked for is passed on
    run(tts.synthesize(text=None, ssml=ssml, language="bn", voice=None))
    assert len(server.requests) == 2
    run(tts.synthesize(text="রং বাজার থেকে একটি কল।", ssml=None, language="bn", voice="bn-male"))
    assert json.loads(server.requests[-1].content)["voice"] == "bn-male"
    with pytest.raises(LanguageNotSupported):
        run(tts.synthesize(text="Hello", ssml=None, language="en", voice=None))


@pytest.mark.parametrize(
    ("server", "reason"),
    [
        (SpeechServer(status=500), "api_status_500"),
        (SpeechServer(status=401), "auth"),
        (SpeechServer(body=b"ID3\x04mp3", ctype="audio/mpeg"), "bad_response"),
        (SpeechServer(body=encode_wav(array("h"), 16000)), "empty"),
    ],
)
def test_selfhosted_tts_errors_are_speech_errors(server: SpeechServer, reason: str) -> None:
    with pytest.raises(SpeechError) as exc:
        run(selfhosted_tts(server).synthesize(text="ধন্যবাদ আপু", ssml=None, language="bn", voice=None))
    assert exc.value.reason == reason


def test_selfhosted_speech_timeouts_and_connection_errors() -> None:
    def boom(exc: Exception):
        def handler(request: httpx.Request) -> httpx.Response:
            raise exc

        return httpx.MockTransport(handler)

    for exc, reason in ((httpx.ReadTimeout("slow"), "timeout"), (httpx.ConnectError("down"), "connection")):
        tts = SelfHostedTTS(url="http://tts:8000/v1", model="m", transport=boom(exc))
        with pytest.raises(SpeechError) as err:
            run(tts.synthesize(text="ধন্যবাদ আপু", ssml=None, language="bn", voice=None))
        assert err.value.reason == reason
        stt = SelfHostedSTT(url="http://stt:8000/v1", model="m", transport=boom(exc))
        with pytest.raises(SpeechError) as err:
            run(stt.transcribe(b"RIFF", content_type="audio/wav", language="bn"))
        assert err.value.reason == reason


# ----------------------------------------------------------------------------- self-hosted: STT -----
def test_selfhosted_stt_posts_the_audio_and_reads_verbose_json() -> None:
    server = SpeechServer()
    stt = SelfHostedSTT(
        url="http://stt:8000/v1", model="whisper-bn", api_key="s" * 32, transport=server.transport()
    )
    out = run(stt.transcribe(b"OggS-voice-note", content_type="audio/ogg; codecs=opus", language="bn"))
    assert out.text == "ধন্যবাদ আপু" and out.language == "bn" and out.provider == "selfhosted"
    assert out.confidence == round(math.exp(-0.2), 3)
    assert out.segments == [{"start": 0, "end": 1.2, "text": "ধন্যবাদ আপু", "avg_logprob": -0.2}]
    req = server.requests[0]
    assert (
        req.url == "http://stt:8000/v1/audio/transcriptions"
        and req.headers["authorization"] == "Bearer " + "s" * 32
    )
    body = req.content.decode("utf-8", "replace")
    for field, value in (
        ("model", "whisper-bn"),
        ("language", "bn"),
        ("response_format", "verbose_json"),
        ("temperature", "0"),
    ):
        assert f'name="{field}"\r\n\r\n{value}\r\n' in body
    assert 'filename="audio.ogg"' in body and "OggS-voice-note" in body
    # Banglish: no language forced; a plain {"text"} answer has no confidence
    server.transcript = {"text": "apu ami order korbo"}
    out = run(stt.transcribe(b"x", content_type="audio/wav", language="banglish"))
    assert out.confidence is None and out.language == "banglish"
    assert 'name="language"' not in server.requests[-1].content.decode("utf-8", "replace")
    server.transcript = {"no": "text"}
    with pytest.raises(SpeechError) as exc:
        run(stt.transcribe(b"x", content_type="audio/wav", language="bn"))
    assert exc.value.reason == "bad_response"


# --------------------------------------------------------------------------------------- settings -----
def test_speech_settings_from_the_environment(monkeypatch: pytest.MonkeyPatch) -> None:
    for k, v in {
        "OWLETLY_BRAIN_TTS_PROVIDER": "selfhosted",
        "OWLETLY_BRAIN_TTS_URL": "http://tts:8000/v1/",
        "OWLETLY_BRAIN_TTS_MODEL": "owletly-bn-voice",
        "OWLETLY_BRAIN_TTS_VOICE": "default",
        "OWLETLY_BRAIN_TTS_API_KEY": "t" * 32,
        "OWLETLY_BRAIN_TTS_LANGUAGES": "bn,en",
        "OWLETLY_BRAIN_STT_PROVIDER": "SelfHosted",
        "OWLETLY_BRAIN_STT_URL": "http://10.8.0.5:9000/v1",
        "OWLETLY_BRAIN_STT_MODEL": "whisper-large-v3-turbo-bn",
        "OWLETLY_BRAIN_STT_TIMEOUT_S": "45",
    }.items():
        monkeypatch.setenv(k, v)
    s = Settings.from_env()
    assert (s.tts_url, s.tts_model, s.tts_voice, s.tts_languages) == (
        "http://tts:8000/v1",
        "owletly-bn-voice",
        "default",
        ("bn", "en"),
    )
    assert (s.stt_provider, s.stt_url, s.stt_timeout_s) == ("selfhosted", "http://10.8.0.5:9000/v1", 45.0)
    assert "t" * 32 not in repr(s)
    tts, stt = build_tts_provider(s), build_stt_provider(s)
    assert (
        isinstance(tts, SelfHostedTTS) and tts.languages == ("bn", "en") and tts.model == "owletly-bn-voice"
    )
    assert isinstance(stt, SelfHostedSTT) and stt.model == "whisper-large-v3-turbo-bn"
    assert build_tts_provider(Settings(tts_provider="simulator")).name == "simulator"
    assert build_stt_provider(Settings()).name == "none"


PROD = {"env": "prod", "api_key": "p" * 32}


@pytest.mark.parametrize(
    ("kw", "message"),
    [
        ({"tts_provider": "azure"}, "TTS_PROVIDER must be one of"),
        ({"tts_provider": "selfhosted", "tts_model": "m"}, r"TTS_URL must be the http\(s\) base URL"),
        (
            {"stt_provider": "selfhosted", "stt_url": "ftp://stt/v1", "stt_model": "m"},
            r"STT_URL must be the http\(s\)",
        ),
        (
            {"stt_provider": "selfhosted", "stt_url": "https://api.openai.com/v1", "stt_model": "whisper-1"},
            "an API vendor or hosted-inference service",
        ),
        (
            {"tts_provider": "selfhosted", "tts_url": "https://x.hf.space/v1", "tts_model": "m"},
            "hosted-inference",
        ),
        ({"tts_provider": "selfhosted", "tts_url": "http://tts:8000/v1"}, "TTS_MODEL is required"),
        ({**PROD, "tts_provider": "simulator"}, "simulator is for tests only"),
        (
            {
                **PROD,
                "stt_provider": "selfhosted",
                "stt_url": "https://speech.example.com/v1",
                "stt_model": "m",
            },
            "private address or network name in prod",
        ),
        ({"tts_languages": ("bn", "banglish")}, "TTS_LANGUAGES"),
        ({"stt_timeout_s": 0}, "TIMEOUT_S must be > 0"),
    ],
)
def test_speech_settings_are_validated(kw: dict, message: str) -> None:
    with pytest.raises(ValueError, match=message):
        Settings(**kw).validate()


def _passing_run(root: Path, tts_model: str, stt_model: str) -> None:
    """A committed speech evaluation of selfhosted TTS ``tts_model`` and STT ``stt_model`` that passed (the
    simulators' scores under the real providers' names, on the committed set)."""
    from owletly_brain import speech_eval as se
    from owletly_brain import speech_set

    data = Path(__file__).parent / "data" / "speech_bn.jsonl"
    sha = json.loads(speech_set.manifest_path(data).read_text(encoding="utf-8"))["sha256"]
    report = asyncio.run(
        se.run_eval(
            speech_set.read_set(data),
            SimulatedTTS(),
            SimulatedSTT(),
            channel="phone",
            label="ok",
            set_sha256=sha,
        )
    )
    card = report.as_dict()
    card["providers"] = {
        "tts": {"name": "selfhosted", "model": tts_model},
        "stt": {"name": "selfhosted", "model": stt_model},
    }
    (root / "2027-01-10-ok").mkdir(parents=True, exist_ok=True)
    (root / "2027-01-10-ok" / "ok.json").write_text(json.dumps(card), encoding="utf-8")


def test_prod_takes_a_speech_server_on_the_private_network(tmp_path: Path) -> None:
    _passing_run(tmp_path, "m", "w")
    for url in ("http://tts:8000/v1", "http://10.8.0.7:8000/v1", "https://speech.owletly.internal/v1"):
        Settings(
            **PROD, tts_provider="selfhosted", tts_url=url, tts_model="m", speech_evals_dir=str(tmp_path)
        ).validate()


def test_prod_refuses_a_speech_server_without_a_passing_committed_run(tmp_path: Path) -> None:
    """BUG-1514 (ADR-0032, voice.md §9.3): with no committed run of exactly that provider and model, or only a failing
    one, a self-hosted voice or recogniser never starts in prod; dev and test are free to try one."""
    tts = {"tts_provider": "selfhosted", "tts_url": "http://tts:8000/v1", "tts_model": "m"}
    stt = {"stt_provider": "selfhosted", "stt_url": "http://stt:9000/v1", "stt_model": "w"}
    for kw in (tts, stt):
        with pytest.raises(ValueError, match="no passing committed speech evaluation"):
            Settings(**PROD, **kw, speech_evals_dir=str(tmp_path)).validate()
        Settings(**kw, speech_evals_dir=str(tmp_path)).validate()
    with pytest.raises(
        ValueError, match="no passing committed speech evaluation"
    ):  # the shipped folder holds none
        Settings(**PROD, **tts).validate()
    _passing_run(tmp_path, "other-voice", "w")
    with pytest.raises(ValueError, match="no passing committed speech evaluation"):
        Settings(**PROD, **tts, speech_evals_dir=str(tmp_path)).validate()
    Settings(**PROD, **stt, speech_evals_dir=str(tmp_path)).validate()


# -------------------------------------------------------------------------------------------- API -----
def test_tts_endpoint_answers_wav_from_the_configured_voice(make_client) -> None:
    c: TestClient = make_client(Settings(tts_provider="simulator", stt_provider="simulator"))
    info = c.get("/v1/info").json()["providers"]
    assert info["tts"] == {"name": "simulator", "configured": True, "model": None, "languages": ["bn", "en"]}
    assert info["stt"] == {"name": "simulator", "configured": True, "model": None}
    script = build_call_script({"shop_name": "রং বাজার", "customer_name": "রহিম"}, "bn")
    resp = c.post("/v1/tts", json={"ssml": script.turns[0].ssml, "language": "bn"})
    assert resp.status_code == 200 and resp.headers["content-type"] == "audio/wav"
    assert resp.headers["x-owletly-tts-provider"] == "simulator"
    assert decode_wav(resp.content).seconds > 2
    # what it spoke is what the recogniser hears, raw or as JSON with base64
    heard = c.post("/v1/stt", content=resp.content, headers={"content-type": "audio/wav"}).json()
    assert heard["text"] == spoken_text(ssml=script.turns[0].ssml) and heard["provider"] == "simulator"
    as_json = c.post(
        "/v1/stt",
        json={
            "audio_base64": base64.b64encode(resp.content).decode(),
            "content_type": "audio/wav",
            "language": "bn",
        },
    ).json()
    assert as_json["text"] == heard["text"]
    assert_problem(c.post("/v1/tts", json={"text": "ক" * 5000}), 400, "validation_failed")
    assert_problem(
        c.post("/v1/tts", json={"text": "a", "ssml": "<speak>a</speak>"}), 400, "validation_failed"
    )


def test_tts_endpoint_says_501_for_a_language_and_503_for_a_failing_server(make_client) -> None:
    down = SpeechServer(status=502)
    tts = selfhosted_tts(down)
    c: TestClient = make_client(
        Settings(), tts=tts, stt=SelfHostedSTT(url="http://stt/v1", model="m", transport=down.transport())
    )
    # owletly-voice-gateway reads 501 as "this voice cannot" and lets espeak-ng speak English
    assert_problem(c.post("/v1/tts", json={"text": "Hello", "language": "en"}), 501, "language_not_supported")
    body = assert_problem(c.post("/v1/tts", json={"text": "ধন্যবাদ"}), 503, "provider_unavailable")
    assert "api_status_502" in body["detail"]
    assert_problem(
        c.post("/v1/stt", content=b"RIFF", headers={"content-type": "audio/wav"}), 503, "provider_unavailable"
    )


def test_the_gateway_fixture_is_what_the_simulator_says() -> None:
    """services/telephony-gateway decodes this file as owletly-brain's /v1/tts answer (TestBrainSimulatorFixture);
    regenerate it with the command in that package's testdata/README.md when the simulator changes."""
    spoken = run(
        SimulatedTTS().synthesize(text=GATEWAY_FIXTURE_PROMPT["text"], ssml=None, language="bn", voice=None)
    )
    assert GATEWAY_FIXTURE.read_bytes() == spoken.audio


def test_the_app_closes_the_speech_clients(make_client) -> None:
    closed: list[str] = []

    class Closing(SimulatedTTS):
        async def aclose(self) -> None:
            closed.append("tts")

    with TestClient(create_app(Settings(), tts=Closing())) as c:
        assert c.get("/healthz").status_code == 200
    assert closed == ["tts"]


def test_the_documented_speech_examples_are_valid(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    """The commented OWLETLY_BRAIN_TTS_* / _STT_* lines of .env.example, switched on, are a valid prod set-up once a
    passing run of those models is committed (BUG-1514)."""
    env_example = Path(__file__).resolve().parents[1] / ".env.example"
    seen = []
    for line in env_example.read_text(encoding="utf-8").splitlines():
        if line.startswith(("# OWLETLY_BRAIN_TTS_", "# OWLETLY_BRAIN_STT_")) and "=" in line:
            key, _, value = line[2:].partition("=")
            monkeypatch.setenv(key, value)
            seen.append(key)
    assert {
        "OWLETLY_BRAIN_TTS_URL",
        "OWLETLY_BRAIN_TTS_MODEL",
        "OWLETLY_BRAIN_STT_URL",
        "OWLETLY_BRAIN_STT_MODEL",
    } <= set(seen)
    monkeypatch.setenv("OWLETLY_ENV", "prod")
    monkeypatch.setenv("OWLETLY_BRAIN_API_KEY", "p" * 32)
    monkeypatch.setenv("OWLETLY_BRAIN_TTS_PROVIDER", "selfhosted")
    monkeypatch.setenv("OWLETLY_BRAIN_STT_PROVIDER", "selfhosted")
    monkeypatch.setenv("OWLETLY_BRAIN_SPEECH_EVALS_DIR", str(tmp_path))
    with pytest.raises(ValueError, match="no passing committed speech evaluation"):
        Settings.from_env()
    _passing_run(tmp_path, os.environ["OWLETLY_BRAIN_TTS_MODEL"], os.environ["OWLETLY_BRAIN_STT_MODEL"])
    s = Settings.from_env()
    assert build_tts_provider(s).name == build_stt_provider(s).name == "selfhosted"
