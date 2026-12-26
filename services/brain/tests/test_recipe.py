"""The LoRA recipe of Owletly's own model (beta D5 M2; training/recipe.toml; kb/runbooks/ai-models.md §8.3).

No GPU, no weights: the recipe's checks, the data rules (D-1685, D-746, CF-06), the budget cap of gate G19 and the
training examples are tested here; the GPU run itself waits for G19.
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
from pathlib import Path

import pytest

from owletly_brain import recipe as rcp
from owletly_brain import synth

REPO = Path(__file__).resolve().parents[3]
RECIPE = REPO / "training" / "recipe.toml"


def _copy_recipe(tmp: Path, **sections: str) -> Path:
    """The committed recipe under ``tmp/training`` (so its paths resolve under ``tmp``), with text replaced."""
    (tmp / "training" / "data").mkdir(parents=True)
    text = RECIPE.read_text(encoding="utf-8")
    for old, new in sections.items():
        assert old in text, old
        text = text.replace(old, new)
    out = tmp / "training" / "recipe.toml"
    out.write_text(text, encoding="utf-8")
    return out


def _pin(path: Path) -> None:
    text = path.read_text(encoding="utf-8").replace('base_revision = ""', f'base_revision = "{"a" * 40}"')
    path.write_text(text, encoding="utf-8")


def test_the_committed_recipe_is_valid_and_waits_for_its_data_and_the_pinned_base() -> None:
    recipe = rcp.load_recipe(RECIPE)
    assert rcp.recipe_problems(recipe) == []
    assert recipe.base_licence in synth.TEACHER_LICENCES and recipe.base_model == "google/gemma-4-E2B-it"
    assert recipe.budget["cap_usd"] <= rcp.MAX_GPU_USD
    assert recipe.budget["usd_per_hour"] * recipe.budget["max_hours"] <= recipe.budget["cap_usd"]
    assert recipe.release["private"] is True and recipe.release["quant"] == "Q4_K_M"
    assert {s.kind for s in recipe.data} == set(rcp.SOURCE_KINDS)
    result = rcp.plan(recipe)
    assert result["problems"] == [] and not result["ready"]
    assert any("base_revision" in b for b in result["blockers"])
    assert rcp.stop_after_s(recipe) == recipe.budget["max_hours"] * 3600
    assert (REPO / "training" / ".gitignore").read_text(encoding="utf-8").count("/data/") == 1


@pytest.mark.parametrize(
    ("old", "new", "problem"),
    [
        ("cap_usd = 25", "cap_usd = 250", "at most 100"),
        ("max_hours = 12", "max_hours = 40", "above cap_usd"),
        ('base_licence = "Apache-2.0"', 'base_licence = "Llama-Community"', "CF-06"),
        ("private = true", "private = false", "PRIVATE"),
        ('kind = "export" ', 'kind = "shopify"', "not one of"),
        ("rank = 16", "rank = 512", "rank"),
        ("epochs = 2", "epochs = 9", "epochs"),
        ('quant = "Q4_K_M"', 'quant = "F16"', "quant"),
    ],
)
def test_the_recipe_refuses_what_the_programme_does_not_allow(
    tmp_path: Path, old: str, new: str, problem: str
) -> None:
    path = _copy_recipe(tmp_path, **{old: new})
    problems = rcp.recipe_problems(rcp.load_recipe(path))
    assert any(problem in p for p in problems), problems


@pytest.fixture
def ready(tmp_path: Path) -> Path:
    """A recipe whose synthetic, distilled and corpus sets exist (no export yet) and whose base is pinned."""
    path = _copy_recipe(tmp_path)
    _pin(path)
    data = tmp_path / "training" / "data"
    gen = synth.generate(120, seed=2)
    synth.write_jsonl(gen.rows, data / "synth.jsonl")
    synth.manifest_path(data / "synth.jsonl").write_text(
        json.dumps(synth.build_manifest(gen, data / "synth.jsonl", seed=2, requested=120)), encoding="utf-8"
    )
    distilled = [
        {**r, "target": r["draft"], "teacher": {"model": "t", "licence": "Apache-2.0"}} for r in gen.rows[:40]
    ]
    dgen = synth.Generated(distilled, held_out_sets=gen.held_out_sets)
    synth.write_jsonl(distilled, data / "distilled.jsonl")
    synth.manifest_path(data / "distilled.jsonl").write_text(
        json.dumps(
            synth.build_manifest(dgen, data / "distilled.jsonl", seed=2, requested=40, kind="distilled")
        ),
        encoding="utf-8",
    )
    (tmp_path / "training" / "corpus").mkdir()
    corpus = {
        "id": "team-1",
        "intent": "smalltalk",
        "language": "bn",
        "facts": {},
        "persona": {"name": "Nodi", "shop_name": "Shapla Store"},
        "message": "অনেক ধন্যবাদ আপু, খুব ভালো লাগলো",
        "target": "আপনাকেও ধন্যবাদ! আর কিছু লাগলে জানাবেন।",
        "author": "Sadia",
        "reviewer": "Rumana",
        "reviewed_on": "2027-03-02",
    }
    synth.write_jsonl([corpus], tmp_path / "training" / "corpus" / "team.jsonl")
    return path


def _export(path: Path, records: list[dict], **manifest: object) -> None:
    data = path.parent / "data" / "export.jsonl"
    synth.write_jsonl(records, data)
    body = {"format": "owletly-training-export", "sha256": synth.sha256_file(data), "rejected": 0, **manifest}
    (path.parent / "data" / "export.manifest.json").write_text(json.dumps(body), encoding="utf-8")


def _msg(text: str, **over: object) -> dict:
    rec = {
        "kind": "message",
        "workspace": "ws-1",
        "id": "m-1",
        "group": "c-1",
        "day": "2027-03-01",
        "provenance": "owletly",
        "consent": "granted",
        "fields": {
            "sender": "customer",
            "direction": "in",
            "type": "text",
            "language": "banglish",
            "intent": "price_inquiry",
            "text": text,
        },
    }
    rec.update(over)
    return rec


def test_a_plan_with_its_data_counts_examples_and_estimates_the_run(ready: Path) -> None:
    result = rcp.plan(rcp.load_recipe(ready))
    assert result["problems"] == []
    assert result["blockers"] == ["training/data/export.jsonl is not there yet"]
    _export(
        ready,
        [
            _msg("vai <name> bolchi, ei panjabi ta koto porbe?"),
            _msg("thanks", fields={"direction": "out", "text": "x"}),
        ],
    )
    result = rcp.plan(rcp.load_recipe(ready))
    assert result["ready"], result
    sets = {d["kind"]: d for d in result["datasets"]}
    # per set its listed tasks: the synthetic labels, the distilled phrasing, both from the team's corpus
    assert (
        sets["synth"]["examples"] == 120
        and sets["distilled"]["examples"] == 40
        and sets["corpus"]["examples"] == 2
    )
    assert sets["export"]["rows"] == 2 and sets["export"]["examples"] == 1, (
        "only inbound messages: understanding"
    )
    assert 0 < result["estimate"]["usd"] <= result["estimate"]["cap_usd"]


def test_the_export_must_be_consented_first_party_and_match_its_manifest(ready: Path) -> None:
    _export(ready, [_msg("ei panjabi ta koto?", provenance="shopify", consent="never")])
    assert any("not consented first-party" in p for p in rcp.plan(rcp.load_recipe(ready))["problems"])
    _export(ready, [_msg("apu lal jamdani ta koto?")])  # reply_scenarios rp-006
    assert any("evaluation text" in p for p in rcp.plan(rcp.load_recipe(ready))["problems"])
    _export(ready, [_msg("ei ta koto?")], rejected=2)
    assert any("rejected 2" in p for p in rcp.plan(rcp.load_recipe(ready))["problems"])
    _export(ready, [_msg("ei ta koto?")], format="something-else")
    assert any("not ops' training export" in p for p in rcp.plan(rcp.load_recipe(ready))["problems"])


def test_a_changed_synthetic_file_or_an_evaluation_text_in_it_fails(ready: Path) -> None:
    data = ready.parent / "data" / "synth.jsonl"
    rows = synth.read_jsonl(data)
    rows[0]["message"] = "apu lal jamdani ta koto?"
    synth.write_jsonl(rows, data)
    problems = rcp.plan(rcp.load_recipe(ready))["problems"]
    assert any("SHA-256" in p for p in problems) and any("evaluation set" in p for p in problems)


def test_the_examples_use_the_production_prompts() -> None:
    row = synth.generate(60, seed=4).rows
    reply_row = next(r for r in row if r["intent"] == "price_inquiry")
    ex = rcp.examples([{**reply_row, "target": "T"}], "distilled", {"reply": True, "understand": True})
    reply, und = ex
    assert reply["task"] == "reply" and reply["messages"][0]["content"].startswith(
        "You are the chat assistant"
    )
    assert (
        "<safe_draft>" in reply["messages"][1]["content"]
        and "<customer_message>" not in reply["messages"][1]["content"]
    )
    assert reply["messages"][2]["content"] == "T"
    label = json.loads(und["messages"][2]["content"])
    assert label["intent"] == "price_inquiry" and set(label["entities"]) == set(rcp.ENTITY_KEYS)
    phone_row = next(r for r in row if r["intent"] == "provide_phone")
    label = json.loads(rcp.examples([phone_row], "synth", {"understand": True})[0]["messages"][2]["content"])
    assert label["entities"]["phone"] == "[PHONE_A]"
    exp = rcp.examples([_msg("ami <name>, number <phone>")], "export", {"reply": True, "understand": True})
    assert (
        len(exp) == 1
        and "[CUSTOMER_NAME]" in exp[0]["messages"][1]["content"]
        and "[PHONE_A]" in exp[0]["messages"][1]["content"]
    )


def test_the_gpu_script_plans_without_the_training_stack_and_refuses_an_unready_run(tmp_path: Path) -> None:
    env = {**os.environ, "PYTHONPATH": str(REPO / "services" / "brain" / "src")}
    script = REPO / "training" / "train_lora.py"
    res = subprocess.run(
        [sys.executable, str(script), str(RECIPE), "--plan"],
        capture_output=True,
        text=True,
        env=env,
        timeout=120,
    )
    assert res.returncode == 0, res.stderr
    assert "not ready" in res.stdout and "WAIT" in res.stdout
    out = tmp_path / "out"
    res = subprocess.run(
        [sys.executable, str(script), str(RECIPE), "--out", str(out)],
        capture_output=True,
        text=True,
        env=env,
        timeout=120,
    )
    assert res.returncode == 1 and "not ready: [recipe] base_revision" in res.stderr
    assert not (out / "adapter").exists()
    assert shutil.which("bash")
    res = subprocess.run(
        ["bash", str(REPO / "training" / "release.sh"), str(out)], capture_output=True, text=True, timeout=30
    )
    assert res.returncode == 2 and "run.json" in res.stderr


def test_a_full_size_first_adapter_fits_the_committed_budget() -> None:
    """30k synthetic labels and 30k distilled replies (the plan's size) at the recipe's throughput estimate stay inside
    max_hours, so the cap is not hit before the second epoch ends (extrapolated from 3k rows)."""
    recipe = rcp.load_recipe(RECIPE)
    rows = synth.generate(3000, seed=7).rows
    distilled = [{**r, "target": r["draft"]} for r in rows]
    by_kind = {s.kind: rcp.source_tasks(recipe, s) for s in recipe.data}
    ex = rcp.examples(rows, "synth", by_kind["synth"]) + rcp.examples(
        distilled, "distilled", by_kind["distilled"]
    )
    tokens = sum(rcp._tokens(e) for e in ex) * 10 * recipe.train["epochs"]
    hours = tokens / recipe.budget["tokens_per_second"] / 3600
    assert hours <= recipe.budget["max_hours"], hours


def test_a_data_set_can_only_train_known_tasks(tmp_path: Path) -> None:
    path = _copy_recipe(tmp_path, **{'tasks = ["reply"]    #': 'tasks = ["chat"]    #'})
    assert any("tasks ['chat']" in p for p in rcp.recipe_problems(rcp.load_recipe(path)))


def test_personal_data_the_de_identification_missed_refuses_the_export(ready: Path) -> None:
    """A second check after ops' deid, the one every synthetic row passes (review 2026-12-25)."""
    for text, kind in (
        ("amar number 01712345678, ei panjabi ta koto?", "phone_number"),
        ("house 12 road 5 e pathan, koto porbe?", "address"),
        ("[SECRET] ei ta koto?", "unknown_placeholder"),
    ):
        _export(ready, [_msg(text, id="m-9")])
        problems = rcp.plan(rcp.load_recipe(ready))["problems"]
        assert any("still hold personal data" in p and kind in p and "m-9" in p for p in problems), (
            text,
            problems,
        )
    _export(ready, [_msg("vai <name>, number <phone>, <address> e pathan, koto porbe?")])
    assert rcp.plan(rcp.load_recipe(ready))["problems"] == [], "deid's own placeholders are the brain's"


def test_export_messages_with_placeholders_the_brain_never_shows_are_left_out(ready: Path) -> None:
    _export(
        ready,
        [
            _msg("TrxID <code> pathalam, order confirm koren", id="m-1"),
            _msg("mail korechi <email>", id="m-2"),
            _msg("ei link ta dekhen <url> eta ache?", id="m-3"),
            _msg("vai ei panjabi ta koto porbe?", id="m-4"),
        ],
    )
    result = rcp.plan(rcp.load_recipe(ready))
    assert result["problems"] == [], result["problems"]
    export = next(d for d in result["datasets"] if d["kind"] == "export")
    assert export["rows"] == 4 and export["skipped"] == 3 and export["examples"] == 1
    rows = synth.read_jsonl(ready.parent / "data" / "export.jsonl")
    ex = rcp.examples(rows, "export", {"understand": True})
    assert len(ex) == 1 and "panjabi" in ex[0]["messages"][1]["content"]
