"""The word-accuracy evaluation of the Bangla speech path (beta A13 part 2; owletly_brain.speech_eval)."""

from __future__ import annotations

import asyncio
import json
from pathlib import Path

import pytest

from owletly_brain import speech_eval as se
from owletly_brain import speech_set
from owletly_brain.audio import decode_wav
from owletly_brain.providers.stt import SimulatedSTT
from owletly_brain.providers.tts import SimulatedTTS, SpeechError, spoken_text

DATA = Path(__file__).parent / "data"
SET = DATA / "speech_bn.jsonl"
RECORDED = Path(__file__).resolve().parents[2] / "telephony-gateway" / "e2e" / "testdata" / "recorded-call"


def test_speech_words_normalise_both_sides_alike() -> None:
    assert speech_set.speech_words("সর্বমোট ১,৩১০ টাকা।") == ["সর্বমোট", "এক", "হাজার", "তিনশো", "দশ", "টাকা"]
    assert speech_set.speech_words("সর্বমোট এক হাজার তিনশো দশ টাকা") == speech_set.speech_words("সর্বমোট 1310 টাকা!")
    assert speech_set.speech_words("রহিম-এর  সাথে?‌") == ["রহিম", "এর", "সাথে"]
    assert speech_set.speech_words("Hello, WORLD") == ["hello", "world"]
    # NFC: য় written as one code point or as য + nukta is one word
    assert speech_set.speech_words("ভাইয়া") == speech_set.speech_words("ভাইয়া")


def test_score_counts_substitutions_deletions_and_insertions() -> None:
    s = speech_set.score("আমি অর্ডার কনফার্ম করছি", "আমি অর্ডার বাতিল করছি ভাই")
    assert (s.words, s.substitutions, s.deletions, s.insertions) == (4, 1, 0, 1)
    assert s.wer == 0.5 and s.word_accuracy == 0.5
    d = speech_set.score("এক দুই তিন", "দুই")
    assert (d.deletions, d.word_accuracy) == (2, pytest.approx(1 / 3))
    assert speech_set.score("এক", "দুই তিন চার পাঁচ").word_accuracy == 0.0  # never below zero
    assert speech_set.score("ধন্যবাদ", "ধন্যবাদ।").word_errors == 0
    assert 0 < speech_set.score("ধন্যবাদ", "ধন্নবাদ").cer < 0.3


def test_the_set_is_deterministic_and_speakable() -> None:
    one = speech_set.generate_set(seed=11, per_category=4)
    assert one == speech_set.generate_set(seed=11, per_category=4)
    assert [r["category"] for r in one] == ["message"] * 4 + ["reply"] * 4 + ["script"] * 4
    assert not speech_set.check_set(one)
    assert all(r["id"].startswith("sp-11-") for r in one)
    assert not speech_set.speakable("[PHONE_A] নম্বরে কল দিন") and not speech_set.speakable(
        "Jamdani Saree কত?"
    )
    assert not speech_set.speakable("ধন্যবাদ") and speech_set.speakable("ধন্যবাদ আপু, ১,৫০০ টাকা।")


def test_the_committed_set_is_what_its_manifest_says() -> None:
    rows = speech_set.read_set(SET)
    assert not speech_set.check_set(rows)
    assert not speech_set.manifest_problems(SET)
    manifest = json.loads(speech_set.manifest_path(SET).read_text(encoding="utf-8"))
    assert manifest["by_category"] == {"message": 60, "reply": 60, "script": 60}
    assert manifest["words"] >= 2000
    for row in rows:
        if row["category"] == "script":
            assert speech_set._key(spoken_text(ssml=row["ssml"])) == speech_set._key(row["text"])


def test_check_set_finds_bad_rows(tmp_path: Path) -> None:
    rows = [
        {"id": "a", "category": "message", "text": "ধন্যবাদ আপু"},
        {"id": "a", "category": "message", "text": "আবার ধন্যবাদ"},
        {"id": "b", "category": "chat", "text": "ভালো থাকবেন আপু"},
        {"id": "c", "category": "reply", "text": "Thank you"},
        {"id": "d", "category": "reply", "text": "ধন্যবাদ আপু।"},
        {"id": "e", "category": "script", "text": "ভালো থাকবেন সবাই", "ssml": "<speak>অন্য কথা</speak>"},
    ]
    problems = " | ".join(speech_set.check_set(rows))
    for needle in ("duplicate id", "category must be", "c: text must be", "d: duplicate text", "e: its SSML"):
        assert needle in problems
    path = tmp_path / "s.jsonl"
    speech_set.write_set(rows[:1], path, seed=1, per_category=1)
    assert not speech_set.manifest_problems(path)
    path.write_text(path.read_text(encoding="utf-8") + json.dumps(rows[4], ensure_ascii=False) + "\n")
    assert len(speech_set.manifest_problems(path)) == 2


def run(coro):
    return asyncio.run(coro)


def test_simulators_score_one_and_pass_through_the_phone_line() -> None:
    rows = speech_set.read_set(SET)
    report = run(se.run_eval(rows, SimulatedTTS(), SimulatedSTT(), channel="clean", label="sim"))
    card = report.as_dict()
    assert card["totals"]["word_accuracy"] == 1.0 and card["gates"]["passed"]
    assert set(card["by_category"]) == {"message", "reply", "script"}
    assert card["set"]["rows"] == len(rows) and "hypothesis" not in card["rows"][0]
    phone = run(se.run_eval(rows[::20], SimulatedTTS(), SimulatedSTT(), channel="phone"))
    assert phone.total.word_accuracy == 1.0 and phone.channel == "phone"
    assert "hypothesis" in phone.as_dict(keep_text=True)["rows"][0]


def test_the_gates_fail_a_recogniser_that_errs() -> None:
    rows = speech_set.read_set(SET)
    report = run(se.run_eval(rows, SimulatedTTS(), SimulatedSTT(0.25), channel="clean"))
    assert 0.6 < report.total.word_accuracy < 0.85
    gates = report.gates()
    assert not gates["passed"] and any("word accuracy" in f for f in gates["failures"])
    assert report.gates(min_word_accuracy=0.5, min_category=0.5)["passed"]


def test_a_failing_provider_fails_the_run() -> None:
    class Broken(SimulatedTTS):
        async def synthesize(self, **kw):
            raise SpeechError("timeout")

    report = run(se.run_eval(speech_set.read_set(SET)[:3], Broken(), SimulatedSTT()))
    assert report.errors == {"timeout": 3} and not report.gates()["passed"]
    assert report.rows[0] == {"id": report.rows[0]["id"], "category": "message", "error": "timeout"}


def good_card() -> dict:
    sha = json.loads(speech_set.manifest_path(SET).read_text(encoding="utf-8"))["sha256"]
    report = run(
        se.run_eval(
            speech_set.read_set(SET),
            SimulatedTTS(),
            SimulatedSTT(),
            channel="phone",
            label="x",
            set_sha256=sha,
        )
    )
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


def test_the_committed_set_is_a_listed_set() -> None:
    manifest = json.loads(speech_set.manifest_path(SET).read_text(encoding="utf-8"))
    assert se.SETS.get(manifest["sha256"]) == manifest["rows"], (
        "tests/data/speech_bn.jsonl changed: add its manifest's sha256 and row count to speech_eval.SETS"
    )


def test_a_report_counts_only_on_the_whole_committed_set() -> None:
    """BUG-1515: an easier, partial or home-made set of 100 rows or more decides nothing, nor a run whose by_category
    leaves a kind of row out."""
    card = good_card()
    assert not se.report_problems(card)
    foreign = {**card, "set": {**card["set"], "sha256": "0" * 64}}
    assert any("not scored on a committed evaluation set" in p for p in se.report_problems(foreign))
    unnamed = {**card, "set": {k: v for k, v in card["set"].items() if k != "sha256"}}
    assert any("not scored on a committed evaluation set" in p for p in se.report_problems(unnamed))
    partial = {**card, "set": {**card["set"], "rows": 120}}
    assert any("scored 120 of the set's 180 rows" in p for p in se.report_problems(partial))
    messages_only = {**card, "by_category": {"message": card["by_category"]["message"]}}
    assert any("reply, script missing" in p for p in se.report_problems(messages_only))


def test_a_speech_provider_serves_only_on_its_newest_passing_run(tmp_path: Path) -> None:
    """BUG-1514: in prod a self-hosted voice or recogniser needs a committed, valid, passing run of exactly it; the
    newest run of it decides (a later failing run takes it off again)."""
    assert se.serving_problems("tts", "selfhosted", "owletly-bn-voice", tmp_path / "none")
    assert (
        "no committed speech evaluation ran TTS selfhosted"
        in se.serving_problems("tts", "selfhosted", "owletly-bn-voice", tmp_path)[0]
    )
    card = good_card()
    (tmp_path / "2027-01-10-ok").mkdir()
    (tmp_path / "2027-01-10-ok" / "run.json").write_text(json.dumps(card), encoding="utf-8")
    assert se.serving_problems("tts", "selfhosted", "owletly-bn-voice", tmp_path) == []
    assert se.serving_problems("stt", "selfhosted", "whisper-bn", tmp_path) == []
    assert se.serving_problems("tts", "selfhosted", "another-voice", tmp_path), "another model's run counts"
    assert se.serving_problems("stt", "selfhosted", "owletly-bn-voice", tmp_path), (
        "the TTS run counts for STT"
    )
    failed = {**card, "date": "2027-02-01", "totals": {**card["totals"], "word_accuracy": 0.7}}
    failed["gates"] = {**card["gates"], "passed": False, "failures": ["word accuracy 0.700 < 0.85"]}
    (tmp_path / "2027-02-01-worse").mkdir()
    (tmp_path / "2027-02-01-worse" / "run.json").write_text(json.dumps(failed), encoding="utf-8")
    assert "failed its gates" in " ".join(
        se.serving_problems("tts", "selfhosted", "owletly-bn-voice", tmp_path)
    )
    partial = {**card, "date": "2027-03-01", "set": {**card["set"], "rows": 120}}
    (tmp_path / "2027-03-01-partial").mkdir()
    (tmp_path / "2027-03-01-partial" / "run.json").write_text(json.dumps(partial), encoding="utf-8")
    assert "of the set's 180 rows" in " ".join(
        se.serving_problems("tts", "selfhosted", "owletly-bn-voice", tmp_path)
    )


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
    assert len(speech_set.speech_words(reference)) >= 20
    audio = decode_wav((RECORDED / transcript["recording"]["file"]).read_bytes())
    assert audio.rate == 8000
    assert abs(audio.seconds - transcript["recording"]["seconds"]) < 0.05
    # the simulator hears nothing in a real voice: a real recogniser is what this file is for
    heard = run(
        SimulatedSTT().transcribe(
            (RECORDED / "call.wav").read_bytes(), content_type="audio/wav", language="bn"
        )
    )
    assert heard.text == "" and speech_set.score(reference, heard.text).word_accuracy == 0.0
