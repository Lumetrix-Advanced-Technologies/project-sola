"""The synthetic training corpus (beta D5 part 2; kb/runbooks/ai-models.md §8.3 step 1; D-1685, D-746).

Owletly's own model learns only from consented first-party data and synthetic data. These tests hold what the plan
asks of the synthetic part: every intent × language × fact shape, no personal data by construction, nothing from an
evaluation set, deduplicated, deterministic for a seed, with a manifest; and the distillation keeps only what
production's checks would let a customer read, from an open-weight teacher Owletly runs itself.
"""

from __future__ import annotations

import asyncio
import json
import shutil
from pathlib import Path

import pytest

from owletly_brain import synth
from owletly_brain.entities import _PHONE_RE
from owletly_brain.normalize import bn_digits_to_ascii
from owletly_brain.providers.llm import LLMResult

DATA = Path(__file__).parent / "data"


@pytest.fixture(scope="module")
def rows() -> list[dict]:
    return synth.generate(2000, seed=11).rows


def test_the_same_seed_gives_the_same_rows_and_another_seed_others() -> None:
    a = synth.generate(300, seed=3).rows
    assert a == synth.generate(300, seed=3).rows
    assert a != synth.generate(300, seed=4).rows
    assert [r["id"] for r in a[:2]] == ["syn-3-000001", "syn-3-000002"]


def test_every_intent_and_language_is_covered(rows: list[dict]) -> None:
    cells = {(r["intent"], r["language"]) for r in rows}
    assert cells == {(i, lang) for i in synth.INTENTS for lang in synth.LANGUAGES}
    for r in rows:
        assert r["shape"] in synth.SHAPES[r["intent"]]
        assert r["label"]["intent"] == r["intent"]
        assert "phone" not in r["label"]["entities"], (
            "the phone is the deterministic extractor's, never a model label"
        )
    shapes = {(r["intent"], r["shape"]) for r in rows}
    assert shapes == {(i, s) for i, ss in synth.SHAPES.items() for s in ss}, (
        "every fact shape of every intent"
    )


def test_no_personal_data_by_construction(rows: list[dict]) -> None:
    """D-746 / security.md §8.3: made-up customers, and every name, phone and address masked before writing."""
    blob = json.dumps(rows, ensure_ascii=False)
    for name in synth.CUSTOMER_NAMES:
        assert name not in blob
    assert not _PHONE_RE.search(bn_digits_to_ascii(blob))
    for r in rows:
        assert synth.pii_problems(r) == [], r
    phones = [r for r in rows if r["intent"] == "provide_phone"]
    assert phones and all("[PHONE_A]" in r["message"] for r in phones)
    addresses = [r for r in rows if r["intent"] == "provide_address"]
    assert addresses and all("[ADDRESS_A]" in r["message"] for r in addresses)
    assert all(r["facts"].get("customer_name") == "[CUSTOMER_NAME]" for r in addresses)


def test_the_pii_check_finds_what_masking_would_have_hidden() -> None:
    row = {"facts": {}, "message": "amar number 01712345678", "draft": "ok"}
    assert synth.pii_problems(row) == ["phone_number"]
    assert synth.pii_problems({**row, "message": "naam Rokeya Banu"}) == ["customer_name"]
    assert synth.pii_problems({**row, "message": "House 5, Road 3, Mirpur"}) == ["address"]
    assert synth.pii_problems({**row, "message": "[EMAIL_A]"}) == ["unknown_placeholder:[EMAIL_A]"]
    assert synth.pii_problems({**row, "message": "amar number [PHONE_A]"}) == []


def test_no_row_repeats_an_evaluation_text_and_none_is_a_duplicate(rows: list[dict]) -> None:
    keys, hashes = synth.held_out()
    assert set(hashes) == set(synth.HELD_OUT_SETS)
    assert not [r["id"] for r in rows if synth.text_key(r["message"]) in keys]
    row_keys = [synth._row_key(r) for r in rows]
    assert len(row_keys) == len(set(row_keys))
    per_message: dict[str, int] = {}
    for r in rows:
        per_message[synth.text_key(r["message"])] = per_message.get(synth.text_key(r["message"]), 0) + 1
    assert max(per_message.values()) <= synth.MAX_PER_MESSAGE


def test_text_key_sees_through_spelling_digits_and_punctuation() -> None:
    assert synth.text_key("apu lal jamdani ta koto?") == synth.text_key("Apu  laal jamdani ta kto")
    assert synth.text_key("PJ-12 ta nibo") == synth.text_key("PJ-৯৯ ta nibo!")


def test_a_text_added_to_a_held_out_set_is_dropped(tmp_path: Path) -> None:
    for name in synth.HELD_OUT_SETS:
        shutil.copy(DATA / name, tmp_path / name)
    base = synth.generate(400, seed=5, data_dir=tmp_path)
    taken = base.rows[0]["message"]
    with (tmp_path / "holdout_utterances.jsonl").open("a", encoding="utf-8") as f:
        f.write(json.dumps({"id": "ho-new", "lang": "en", "text": taken, "intent": "unknown"}) + "\n")
    again = synth.generate(400, seed=5, data_dir=tmp_path)
    assert synth.text_key(taken) not in {synth.text_key(r["message"]) for r in again.rows}
    assert again.dropped["held_out"] > base.dropped["held_out"]
    assert again.held_out_sets["holdout_utterances.jsonl"] != base.held_out_sets["holdout_utterances.jsonl"]


def test_every_draft_is_a_reply_the_guardrail_accepts(rows: list[dict]) -> None:
    problems, n = synth.check_rows(rows)
    assert n == len(rows) and problems == []


def test_the_plan_size_is_reachable() -> None:
    """The plan's 20-50k rows: the phrase banks and the made-up world make at least 20k distinct rows."""
    gen = synth.generate(20_000, seed=7)
    assert len(gen.rows) == 20_000
    with pytest.raises(ValueError):
        synth.generate(synth.MAX_ROWS + 1)


def test_the_cli_writes_a_manifest_that_check_verifies(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    out = tmp_path / "synth.jsonl"
    assert synth.main(["generate", "--seed", "9", "--rows", "250", "--out", str(out)]) == 0
    manifest = json.loads(synth.manifest_path(out).read_text(encoding="utf-8"))
    assert manifest["format"] == "owletly-synth" and manifest["rows"] == 250 and manifest["seed"] == 9
    assert manifest["sha256"] == synth.sha256_file(out) and manifest["bytes"] == out.stat().st_size
    assert sum(manifest["counts"]["language"].values()) == 250
    assert set(manifest["held_out_sets"]) == set(synth.HELD_OUT_SETS)
    assert manifest["lexicons"]["banglish_spelling_variants"] > 0
    assert synth.main(["check", str(out)]) == 0
    # a row changed after the manifest was written: the hash no longer matches
    lines = out.read_text(encoding="utf-8").splitlines()
    row = json.loads(lines[0])
    row["message"] = "amar number 01812345678"
    out.write_text("\n".join([json.dumps(row, ensure_ascii=False), *lines[1:]]) + "\n", encoding="utf-8")
    capsys.readouterr()
    assert synth.main(["check", str(out)]) == 1
    text = capsys.readouterr().out
    assert "personal data (phone_number)" in text and "SHA-256" in text
    with pytest.raises(SystemExit):
        synth.main(["generate", "--rows", "50001", "--out", str(out)])


# ------------------------------------------------------------------------------- the team corpus -----
def _corpus_row(**over: object) -> dict:
    row = {
        "id": "team-001",
        "intent": "price_inquiry",
        "language": "banglish",
        "facts": {
            "product": {"name": "Khadi Panjabi", "code": "PJ-7", "price_minor": 125000, "in_stock": True}
        },
        "persona": {"name": "Nodi", "shop_name": "Shapla Store", "honorific": "apu"},
        "message": "apu khadi panjabi ta koto porbe ekhon?",
        "target": "Ji apu, Khadi Panjabi (PJ-7) er dam 1,250 taka. Order korte chaile janaben.",
        "author": "Sadia",
        "reviewer": "Rumana",
        "reviewed_on": "2027-03-02",
    }
    row.update(over)
    return row


def test_a_reviewed_corpus_row_passes_and_a_bad_one_fails() -> None:
    assert synth.check_rows([_corpus_row()], corpus=True) == ([], 1)
    problems, _ = synth.check_rows(
        [
            _corpus_row(id="t-2", reviewer="Sadia", message="apu panjabi ta ekhon koto taka hobe?"),
            _corpus_row(id="t-3", target="Ji apu, dam ekhon 999 taka.", message="apu dam ta bolen ekhon"),
            _corpus_row(id="t-4", message="apu lal jamdani ta koto?"),  # reply_scenarios rp-006
            _corpus_row(id="t-5", reviewed_on="soon", message="koto porbe apu ei panjabi?"),
            _corpus_row(id="t-6", author="", message="panjabi koto apu bolen to"),
        ],
        corpus=True,
    )
    text = "\n".join(problems)
    assert "t-2: the reviewer is the author" in text
    assert "t-3: target ungrounded_number" in text
    assert "t-4: the message is in an evaluation set" in text
    assert "t-5: reviewed_on" in text
    assert "t-6: missing author" in text


def test_the_committed_corpus_folder_documents_the_format() -> None:
    readme = Path(__file__).resolve().parents[3] / "training" / "corpus" / "README.md"
    text = readme.read_text(encoding="utf-8")
    for field in (*synth.REQUIRED, *synth.CORPUS_FIELDS):
        assert f"`{field}`" in text, field
    assert "owletly_brain.synth check" in text and "--corpus" in text


# --------------------------------------------------------------------------------- distillation -----
class _Teacher:
    name = "teacher"
    model = "qwen-teacher"

    def __init__(self, invent_every: int = 0) -> None:
        self.calls = 0
        self.invent_every = invent_every

    @property
    def available(self) -> bool:
        return True

    async def generate(self, *, system: str, user: str) -> LLMResult:
        self.calls += 1
        assert "<customer_message>" not in user, (
            "the draft prompt never shows the teacher the customer's message"
        )
        draft = user.split("<safe_draft>", 1)[1].split("</safe_draft>", 1)[0]
        if self.invent_every and self.calls % self.invent_every == 0:
            draft += " Ajke matro 999 taka!"
        return LLMResult(text=draft, model=self.model)


def test_distillation_keeps_only_what_the_guardrail_passes(rows: list[dict]) -> None:
    teacher = synth.Teacher("http://10.0.0.5:8000/v1", "Qwen/Qwen3.5-27B", "Apache-2.0")
    sample = [r for r in rows if r["intent"] in ("price_inquiry", "order_status")][:40]
    kept, outcome = asyncio.run(
        synth.distil(sample, teacher, provider=_Teacher(invent_every=4), concurrency=1)
    )
    assert outcome["accepted"] == len(kept) == 30
    assert outcome["rejected:ungrounded_number"] == 10
    assert all(
        r["target"] and r["teacher"] == {"model": "Qwen/Qwen3.5-27B", "licence": "Apache-2.0"} for r in kept
    )
    assert synth.check_rows(kept)[0] == []


@pytest.mark.parametrize(
    ("url", "licence", "why"),
    [
        ("https://api.openai.com/v1", "Apache-2.0", "API provider"),
        ("https://generativelanguage.googleapis.com/v1beta/openai", "Apache-2.0", "API provider"),
        ("https://api.groq.com/openai/v1", "Apache-2.0", "API provider"),
        ("https://openrouter.ai/api/v1", "Apache-2.0", "API provider"),
        ("https://api.anthropic.com", "MIT", "API provider"),
        ("http://gpu-box:8000/v1", "Llama-3.1-Community", "licence"),
    ],
)
def test_distillation_refuses_api_teachers_and_closed_licences(url: str, licence: str, why: str) -> None:
    """CF-06: distilled only from open-weight models Owletly runs itself, never an API's outputs."""
    teacher = synth.Teacher(url, "some-model", licence)
    assert any(why in p for p in teacher.problems())
    with pytest.raises(ValueError):
        asyncio.run(synth.distil([], teacher, provider=_Teacher()))
    assert (
        synth.main(
            [
                "distil",
                "x.jsonl",
                "--teacher-url",
                url,
                "--teacher-model",
                "m",
                "--teacher-licence",
                licence,
                "--out",
                "y.jsonl",
            ]
        )
        == 2
    )


@pytest.mark.parametrize(
    "url",
    [
        "https://api.together.xyz/v1",
        "https://router.huggingface.co/v1",
        "https://api.fireworks.ai/inference/v1",
        "https://api.deepinfra.com/v1/openai",
        "http://8.8.8.8:8000/v1",  # a public address nobody named as Owletly's training host
        "http://[2001:4860:4860::8888]:8000/v1",
    ],
)
def test_distillation_refuses_hosted_inference_even_with_an_open_licence(url: str) -> None:
    """D-1685: distilled only from open-weight models Owletly runs itself. A blocklist of vendors is not enough: any host
    that is not private, or named by the operator as its own training machine, is refused."""
    teacher = synth.Teacher(url, "Qwen/Qwen3.5-27B", "Apache-2.0")
    refused = ("not a host Owletly runs", "hosted inference service")
    assert any(r in p for p in teacher.problems() for r in refused), teacher.problems()
    args = ["distil", "x.jsonl", "--teacher-url", url, "--teacher-model", "Qwen/Qwen3.5-27B"]
    assert synth.main([*args, "--teacher-licence", "Apache-2.0", "--out", "y.jsonl"]) == 2


@pytest.mark.parametrize(
    "url",
    [
        "http://10.0.0.5:8000/v1",
        "http://192.168.1.20:8000/v1",
        "http://127.0.0.1:8000/v1",
        "http://localhost:8000/v1",
        "http://gpu:8000/v1",  # a compose service on the training machine's network
        "http://teacher.internal:8000/v1",
        "http://[fd00::5]:8000/v1",
    ],
)
def test_a_teacher_on_a_private_host_is_accepted(url: str) -> None:
    assert synth.Teacher(url, "Qwen/Qwen3.5-27B", "Apache-2.0").problems() == []


def test_a_named_training_host_is_accepted_but_never_an_api_vendor() -> None:
    url = "https://gpu-7.example-cloud.net/v1"
    assert synth.Teacher(url, "Qwen/Qwen3.5-27B", "Apache-2.0").problems()
    assert synth.Teacher(url, "Qwen/Qwen3.5-27B", "Apache-2.0", ("gpu-7.example-cloud.net",)).problems() == []
    named_api = synth.Teacher(
        "https://api.openai.com/v1", "openai/gpt-oss-120b", "Apache-2.0", ("api.openai.com",)
    )
    assert any("API provider" in p for p in named_api.problems())


# Review 2026-12-25: --teacher-host is the operator's word that the machine is Owletly's; a hosted-inference service
# named with it passed. Their domains (and every subdomain) are refused whatever is named, and so is the any-address.
@pytest.mark.parametrize(
    "url",
    [
        "https://api.together.xyz/v1",
        "https://router.huggingface.co/v1",
        "https://api-inference.huggingface.co/models/x/v1",
        "https://abc123.us-east-1.aws.endpoints.huggingface.cloud/v1",
        "https://api.fireworks.ai/inference/v1",
        "https://api.deepinfra.com/v1/openai",
        "https://api.replicate.com/v1",
        "https://api.groq.com/openai/v1",
        "https://openrouter.ai/api/v1",
        "https://myres.openai.azure.com/openai/v1",
        "https://bedrock-runtime.us-east-1.amazonaws.com/v1",
        "https://us-central1-aiplatform.googleapis.com/v1",
    ],
)
def test_a_hosted_inference_service_is_refused_even_when_named(url: str) -> None:
    from urllib.parse import urlsplit

    host = urlsplit(url).hostname or ""
    teacher = synth.Teacher(url, "Qwen/Qwen3.5-27B", "Apache-2.0", (host,))
    assert any("hosted inference service" in p for p in teacher.problems()), (url, teacher.problems())
    args = [
        "distil",
        "x.jsonl",
        "--teacher-url",
        url,
        "--teacher-host",
        host,
        "--teacher-licence",
        "Apache-2.0",
    ]
    assert synth.main([*args, "--teacher-model", "Qwen/Qwen3.5-27B", "--out", "y.jsonl"]) == 2


def test_the_any_address_is_not_a_teacher_host_and_a_rented_vm_still_is() -> None:
    for url in ("http://0.0.0.0:8000/v1", "http://[::]:8000/v1"):
        assert synth.Teacher(url, "Qwen/Qwen3.5-27B", "Apache-2.0").problems(), url
    vm = "ec2-3-80-1-2.compute-1.amazonaws.com"  # a GPU VM Owletly rents, named by the operator
    assert synth.Teacher(f"https://{vm}/v1", "Qwen/Qwen3.5-27B", "Apache-2.0", (vm,)).problems() == []
    assert not synth.hosted_inference("gpu-7.example-cloud.net")
    assert not synth.hosted_inference("nothuggingface.co")  # a domain boundary, not a substring


def test_the_teachers_licence_is_the_checked_one_not_only_what_was_typed() -> None:
    url = "http://10.0.0.5:8000/v1"
    assert any(
        "is not Qwen/Qwen3.5-27B's (Apache-2.0" in p
        for p in synth.Teacher(url, "Qwen/Qwen3.5-27B", "MIT").problems()
    )
    unknown = synth.Teacher(url, "some-lab/closed-model-70b", "Apache-2.0").problems()
    assert any("not in synth.TEACHER_MODELS" in p for p in unknown)
    assert (
        synth.teacher_licence("qwen/QWEN3.5-27B") == "Apache-2.0"
        and synth.teacher_licence("Qwen/Qwen2.5-72B") is None
    )
    assert set(synth.TEACHER_MODELS.values()) <= set(synth.TEACHER_LICENCES)


# Review 2026-12-25 (third): a prefix took in releases under another licence, and one number or 0x-hex passed as a
# compose service name although the resolver reads it as a public IPv4 address.
def test_mislicensed_releases_of_listed_families_are_not_teachers() -> None:
    for model in (
        "mistralai/Mistral-Small-Instruct-2409",  # Mistral Research Licence (non-commercial)
        "deepseek-ai/DeepSeek-R1-Distill-Llama-70B",  # Llama 3.3 licence
        "deepseek-ai/DeepSeek-R1-Distill-Llama-8B",  # Llama 3.1 licence
    ):
        assert synth.teacher_licence(model) is None, model
        assert synth.Teacher("http://10.0.0.5:8000/v1", model, "Apache-2.0").problems(), model
    assert synth.teacher_licence("mistralai/Mistral-Small-24B-Instruct-2501") == "Apache-2.0"
    assert synth.teacher_licence("mistralai/Mistral-Small-3.1-24B-Instruct-2503") == "Apache-2.0"
    assert synth.teacher_licence("deepseek-ai/DeepSeek-R1") == "MIT"
    assert synth.teacher_licence("deepseek-ai/DeepSeek-R1-Distill-Qwen-32B") == "MIT"
    assert set(synth.TEACHER_MODEL_IDS.values()) <= set(synth.TEACHER_LICENCES)


@pytest.mark.parametrize(
    "url",
    ["http://134744072:8080/v1", "http://0x08080808/v1", "http://010.010.010.010/v1", "http://8.8.8.8/v1"],
)
def test_a_public_address_in_any_spelling_is_not_a_service_name(url: str) -> None:
    assert synth.Teacher(url, "Qwen/Qwen3.5-27B", "Apache-2.0").problems(), url


def test_a_private_address_in_one_number_is_still_private() -> None:
    assert (
        synth.Teacher("http://2130706433:8000/v1", "Qwen/Qwen3.5-27B", "Apache-2.0").problems() == []
    )  # 127.0.0.1


def test_more_hosted_inference_endpoints_are_refused() -> None:
    for host in (
        "dashscope.aliyuncs.com",
        "dashscope-intl.aliyuncs.com",
        "integrate.api.nvidia.com",
        "bedrock-runtime-fips.us-east-1.amazonaws.com",
    ):
        assert synth.hosted_inference(host), host
