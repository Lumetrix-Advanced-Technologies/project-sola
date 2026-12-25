"""The word-accuracy evaluation of the Bangla speech path (beta A13 part 2; owletly_brain.speech_eval)."""

from __future__ import annotations

import asyncio
import json
from pathlib import Path

import pytest

from owletly_brain import speech_eval as se
from owletly_brain.audio import decode_wav
from owletly_brain.providers.stt import SimulatedSTT
from owletly_brain.providers.tts import SimulatedTTS, SpeechError, spoken_text

DATA = Path(__file__).parent / "data"
SET = DATA / "speech_bn.jsonl"
RECORDED = Path(__file__).resolve().parents[2] / "telephony-gateway" / "e2e" / "testdata" / "recorded-call"


def test_speech_words_normalise_both_sides_alike() -> None:
    assert se.speech_words("সর্বমোট ১,৩১০ টাকা।") == ["সর্বমোট", "এক", "হাজার", "তিনশো", "দশ", "টাকা"]
    assert se.speech_words("সর্বমোট এক হাজার তিনশো দশ টাকা") == se.speech_words("সর্বমোট 1310 টাকা!")
    assert se.speech_words("রহিম-এর  সাথে?‌") == ["রহিম", "এর", "সাথে"]
    assert se.speech_words("Hello, WORLD") == ["hello", "world"]
    # NFC: য় written as one code point or as য + nukta is one word
    assert se.speech_words("ভাইয়া") == se.speech_words("ভাইয়া")


def test_score_counts_substitutions_deletions_and_insertions() -> None:
    s = se.score("আমি অর্ডার কনফার্ম করছি", "আমি অর্ডার বাতিল করছি ভাই")
    assert (s.words, s.substitutions, s.deletions, s.insertions) == (4, 1, 0, 1)
    assert s.wer == 0.5 and s.word_accuracy == 0.5
    d = se.score("এক দুই তিন", "দুই")
    assert (d.deletions, d.word_accuracy) == (2, pytest.approx(1 / 3))
    assert se.score("এক", "দুই তিন চার পাঁচ").word_accuracy == 0.0  # never below zero
    assert se.score("ধন্যবাদ", "ধন্যবাদ।").word_errors == 0
    assert 0 < se.score("ধন্যবাদ", "ধন্নবাদ").cer < 0.3


def test_the_set_is_deterministic_and_speakable() -> None:
    one = se.generate_set(seed=11, per_category=4)
    assert one == se.generate_set(seed=11, per_category=4)
    assert [r["category"] for r in one] == ["message"] * 4 + ["reply"] * 4 + ["script"] * 4
    assert not se.check_set(one)
    assert all(r["id"].startswith("sp-11-") for r in one)
    assert not se.speakable("[PHONE_A] নম্বরে কল দিন") and not se.speakable("Jamdani Saree কত?")
    assert not se.speakable("ধন্যবাদ") and se.speakable("ধন্যবাদ আপু, ১,৫০০ টাকা।")


def test_the_committed_set_is_what_its_manifest_says() -> None:
    rows = se.read_set(SET)
    assert not se.check_set(rows)
    assert not se.manifest_problems(SET)
    manifest = json.loads(se.manifest_path(SET).read_text(encoding="utf-8"))
    assert manifest["by_category"] == {"message": 60, "reply": 60, "script": 60}
    assert manifest["words"] >= 2000
    for row in rows:
        if row["category"] == "script":
            assert se._key(spoken_text(ssml=row["ssml"])) == se._key(row["text"])


def test_check_set_finds_bad_rows(tmp_path: Path) -> None:
    rows = [
        {"id": "a", "category": "message", "text": "ধন্যবাদ আপু"},
        {"id": "a", "category": "message", "text": "আবার ধন্যবাদ"},
        {"id": "b", "category": "chat", "text": "ভালো থাকবেন আপু"},
        {"id": "c", "category": "reply", "text": "Thank you"},
        {"id": "d", "category": "reply", "text": "ধন্যবাদ আপু।"},
        {"id": "e", "category": "script", "text": "ভালো থাকবেন সবাই", "ssml": "<speak>অন্য কথা</speak>"},
    ]
    problems = " | ".join(se.check_set(rows))
    for needle in ("duplicate id", "category must be", "c: text must be", "d: duplicate text", "e: its SSML"):
        assert needle in problems
    path = tmp_path / "s.jsonl"
    se.write_set(rows[:1], path, seed=1, per_category=1)
    assert not se.manifest_problems(path)
    path.write_text(path.read_text(encoding="utf-8") + json.dumps(rows[4], ensure_ascii=False) + "\n")
    assert len(se.manifest_problems(path)) == 2


def run(coro):
    return asyncio.run(coro)


def test_simulators_score_one_and_pass_through_the_phone_line() -> None:
    rows = se.read_set(SET)
    report = run(se.run_eval(rows, SimulatedTTS(), SimulatedSTT(), channel="clean", label="sim"))
    card = report.as_dict()
    assert card["totals"]["word_accuracy"] == 1.0 and card["gates"]["passed"]
    assert set(card["by_category"]) == {"message", "reply", "script"}
    assert card["set"]["rows"] == len(rows) and "hypothesis" not in card["rows"][0]
    phone = run(se.run_eval(rows[::20], SimulatedTTS(), SimulatedSTT(), channel="phone"))
    assert phone.total.word_accuracy == 1.0 and phone.channel == "phone"
    assert "hypothesis" in phone.as_dict(keep_text=True)["rows"][0]


def test_the_gates_fail_a_recogniser_that_errs() -> None:
    rows = se.read_set(SET)
    report = run(se.run_eval(rows, SimulatedTTS(), SimulatedSTT(0.25), channel="clean"))
    assert 0.6 < report.total.word_accuracy < 0.85
    gates = report.gates()
    assert not gates["passed"] and any("word accuracy" in f for f in gates["failures"])
    assert report.gates(min_word_accuracy=0.5, min_category=0.5)["passed"]


def test_a_failing_provider_fails_the_run() -> None:
    class Broken(SimulatedTTS):
        async def synthesize(self, **kw):
            raise SpeechError("timeout")

    report = run(se.run_eval(se.read_set(SET)[:3], Broken(), SimulatedSTT()))
    assert report.errors == {"timeout": 3} and not report.gates()["passed"]
    assert report.rows[0] == {"id": report.rows[0]["id"], "category": "message", "error": "timeout"}


def good_card() -> dict:
    report = run(se.run_eval(se.read_set(SET), SimulatedTTS(), SimulatedSTT(), channel="phone", label="x"))
    card = report.as_dict()
    card["providers"] = {
        "tts": {"name": "selfhosted", "model": "owletly-bn-voice"},
        "stt": {"name": "selfhosted", "model": "whisper-bn"},
    }
    return card


def test_committed_reports_are_checked(tmp_path: Path) -> None:
    card = good_card()
    assert not se.report_problems(card)
    assert "a simulator run decides nothing" in " ".join(
        se.report_problems(
            {**card, "providers": {"tts": {"name": "simulator"}, "stt": {"name": "selfhosted"}}}
        )
    )
    lowered = {**card, "gates": {**card["gates"], "min_word_accuracy": 0.5}}
    assert any("lowered" in p for p in se.report_problems(lowered))
    lying = {**card, "totals": {**card["totals"], "word_accuracy": 0.7}}
    assert any("does not follow" in p for p in se.report_problems(lying))
    short = {**card, "set": {**card["set"], "rows": 20}}
    assert any("fewer than 100 rows" in p for p in se.report_problems(short))
    assert se.report_problems({"kind": "x"}) == [f"not a {se.KIND} report"]
    (tmp_path / "2027-01-10-mms").mkdir()
    (tmp_path / "2027-01-10-mms" / "run.json").write_text(json.dumps(card), encoding="utf-8")
    (tmp_path / "2027-01-10-mms" / "NOTES.md").write_text("server set-up", encoding="utf-8")
    assert se.check_reports(tmp_path) == []
    (tmp_path / "audio.wav").write_bytes(b"RIFF")
    assert se.check_reports(tmp_path) == [
        "audio.wav: only speech-eval JSON reports and Markdown notes belong here"
    ]


def test_the_committed_server_runs_are_valid() -> None:
    assert se.check_reports() == []


def test_cli(tmp_path: Path, capsys: pytest.CaptureFixture[str]) -> None:
    assert se.main(["check", str(SET)]) == 0
    out = tmp_path / "r.json"
    md = tmp_path / "r.md"
    args = ["run", str(SET), "--tts", "simulator", "--stt", "simulator", "--channel", "clean", "--limit", "9"]
    assert se.main([*args, "--json", str(out), "--md", str(md)]) == 0
    card = json.loads(out.read_text(encoding="utf-8"))
    assert (
        card["kind"] == se.KIND
        and card["set"]["rows"] == 9
        and card["providers"]["tts"]["name"] == "simulator"
    )
    assert "| all |" in md.read_text(encoding="utf-8")
    assert se.main([*args, "--sim-error-rate", "0.6", "--fail-on-gates"]) == 1
    assert se.main([*args, "--sim-error-rate", "0.6"]) == 0  # reported, not failed
    with pytest.raises(SystemExit):
        se.main([*args, "--sim-error-rate", "2"])
    with pytest.raises(ValueError, match="hosted-inference"):
        se.main(
            [
                "run",
                str(SET),
                "--tts",
                "selfhosted",
                "--tts-url",
                "https://api.openai.com/v1",
                "--tts-model",
                "tts-1",
                "--stt",
                "simulator",
            ]
        )
    wav = tmp_path / "said.wav"
    wav.write_bytes(
        run(SimulatedTTS().synthesize(text="ভালো থাকবেন আপু", ssml=None, language="bn", voice=None)).audio
    )
    ref = tmp_path / "ref.txt"
    ref.write_text("ভালো থাকবেন আপু", encoding="utf-8")
    capsys.readouterr()
    assert (
        se.main(
            [
                "transcribe",
                str(wav),
                "--reference",
                str(ref),
                "--stt",
                "simulator",
                "--min-word-accuracy",
                "1",
            ]
        )
        == 0
    )
    assert json.loads(capsys.readouterr().out)["word_accuracy"] == 1.0


def test_the_recorded_call_has_a_transcript_to_score_a_recogniser_against() -> None:
    """The softphone's recording of one real call (services/telephony-gateway/e2e/testdata/recorded-call): a
    recogniser on the server is scored against what Owletly said (`speech_eval transcribe`, voice.md §9)."""
    transcript = json.loads((RECORDED / "transcript.json").read_text(encoding="utf-8"))
    reference = se.reference_of(transcript)
    assert len(se.speech_words(reference)) >= 20
    audio = decode_wav((RECORDED / transcript["recording"]["file"]).read_bytes())
    assert audio.rate == 8000
    assert abs(audio.seconds - transcript["recording"]["seconds"]) < 0.05
    # the simulator hears nothing in a real voice: a real recogniser is what this file is for
    heard = run(
        SimulatedSTT().transcribe(
            (RECORDED / "call.wav").read_bytes(), content_type="audio/wav", language="bn"
        )
    )
    assert heard.text == "" and se.score(reference, heard.text).word_accuracy == 0.0
