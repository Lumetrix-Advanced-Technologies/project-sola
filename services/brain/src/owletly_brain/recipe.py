"""The LoRA recipe for Owletly's own model: plan, data checks and examples (beta D5 M2; kb/runbooks/ai-models.md §8.3).

The recipe is ``training/recipe.toml``; the GPU run is ``training/train_lora.py`` on a rented GPU (gate G19: a capped
budget under US$100 for the first adapter and a private Hugging Face organisation). This module is the part that runs
anywhere, without a GPU or a model, so it is tested with the brain:

    python -m owletly_brain.recipe plan ../../training/recipe.toml        # what a run would do, and what blocks it

* :func:`load_recipe` / :func:`recipe_problems` — the base is a permissively licensed open-weight model pinned to a
  revision (CF-06); LoRA rank, epochs and the quantisation within the runbook's ranges; the release goes to a
  **private** repository; the GPU budget's estimate stays under its cap and the cap under :data:`MAX_GPU_USD`.
* :func:`check_source` — every data set is one the programme allows (D-1685, D-746): the synthetic rows
  (``owletly_brain.synth`` manifest, regenerated whenever an evaluation set changed), their distilled paraphrases, the
  reviewed team corpus, or ops' de-identified export of consented first-party records (manifest
  ``owletly-training-export``, nothing rejected, every text passing :func:`owletly_brain.synth.pii_problems` again
  once deid's placeholders are the brain's); each file's SHA-256 equals its manifest's, and no row repeats an
  evaluation text (the scorecard never measures the model on what it trained on). An export message holding a
  placeholder the brain never shows a model (``<email>``, ``<url>``, ``<code>``) is left out of the examples.
* :func:`examples` — the chat examples of the two tasks in one adapter: (a) phrasing, the production draft prompt
  (:func:`owletly_brain.prompting.build_user_prompt`, ``prompt="draft"``) answered by the distilled or team-written reply
  (else the template's own draft); (b) understanding, the scorecard's labelling prompt answered with the intent and
  entities as JSON. The export's inbound customer messages give understanding examples only: its replies have no
  facts to check them against, so they never become phrasing targets.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import math
import sys
import tomllib
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from .prompting import build_user_prompt, system_prompt
from .scorecard_understand import UNDERSTAND_SYSTEM_PROMPT, understand_prompt
from .synth import (
    GENERATOR,
    TEACHER_LICENCES,
    check_rows,
    held_out,
    manifest_path,
    manifest_problems,
    pii_problems,
    read_jsonl,
    sha256_file,
    text_key,
)

MAX_GPU_USD = 100.0  # gate G19: the first adapter's GPU budget
SOURCE_KINDS = ("synth", "distilled", "corpus", "export")
EXPORT_FORMAT = "owletly-training-export"
QUANTS = ("Q4_K_M",)
ENTITY_KEYS = ("phone", "district", "product_codes", "quantity", "size", "color")
# ops' export writes these placeholders (core platform/deid); the brain's own are what a model sees at run time
_EXPORT_PLACEHOLDERS = {"<phone>": "[PHONE_A]", "<name>": "[CUSTOMER_NAME]", "<address>": "[ADDRESS_A]"}
# deid's other placeholders stand for what the brain does not mask (an e-mail, a link, a payment or tracking code): a
# model never sees them at run time, so a message holding one teaches nothing it will meet and is left out
_EXPORT_UNUSED = ("<email>", "<url>", "<code>")


TASKS = ("reply", "understand")


@dataclass
class Source:
    kind: str
    path: str
    manifest: str = ""
    tasks: tuple[str, ...] = (
        TASKS  # what this set trains (the recipe's [tasks] still decide what is trained at all)
    )


@dataclass
class Recipe:
    path: Path
    name: str
    base_model: str
    base_revision: str
    base_licence: str
    lora: dict[str, Any]
    train: dict[str, Any]
    tasks: dict[str, bool]
    data: list[Source]
    budget: dict[str, Any]
    release: dict[str, Any]
    raw: dict[str, Any] = field(default_factory=dict, repr=False)

    def resolve(self, ref: str) -> Path:
        """A path of the recipe, relative to the repository root (the recipe's folder's parent)."""
        p = Path(ref)
        return p if p.is_absolute() else (self.path.resolve().parent.parent / p)

    @property
    def sha256(self) -> str:
        return hashlib.sha256(self.path.read_bytes()).hexdigest()


def load_recipe(path: Path) -> Recipe:
    raw = tomllib.loads(path.read_text(encoding="utf-8"))
    r = raw.get("recipe", {})
    return Recipe(
        path=path,
        name=str(r.get("name", "")),
        base_model=str(r.get("base_model", "")),
        base_revision=str(r.get("base_revision", "")),
        base_licence=str(r.get("base_licence", "")),
        lora=dict(raw.get("lora", {})),
        train=dict(raw.get("train", {})),
        tasks={k: bool(v) for k, v in raw.get("tasks", {}).items()},
        data=[
            Source(
                str(d.get("kind", "")),
                str(d.get("path", "")),
                str(d.get("manifest", "")),
                tuple(str(t) for t in d.get("tasks", TASKS)),
            )
            for d in raw.get("data", [])
        ],
        budget=dict(raw.get("budget", {})),
        release=dict(raw.get("release", {})),
        raw=raw,
    )


def _between(value: Any, lo: float, hi: float) -> bool:
    return isinstance(value, int | float) and not isinstance(value, bool) and lo <= value <= hi


def recipe_problems(recipe: Recipe) -> list[str]:
    """What is wrong with the recipe itself (empty: nothing). Blockers of a run (a data set not made yet, the base
    revision not pinned) are :func:`plan`'s."""
    p: list[str] = []
    if not recipe.name or not recipe.base_model:
        p.append("[recipe] needs name and base_model")
    if recipe.base_licence not in TEACHER_LICENCES:
        p.append(f"base licence {recipe.base_licence!r} is not one of {', '.join(TEACHER_LICENCES)} (CF-06)")
    lora, train = recipe.lora, recipe.train
    if not _between(lora.get("rank"), 4, 64):
        p.append("[lora] rank must be 4-64 (the runbook: 16-32)")
    if not _between(lora.get("alpha"), 1, 256) or not _between(lora.get("dropout", 0), 0, 0.5):
        p.append("[lora] alpha must be 1-256 and dropout 0-0.5")
    if not lora.get("target_modules"):
        p.append("[lora] target_modules is empty")
    if not _between(train.get("epochs"), 1, 5):
        p.append("[train] epochs must be 1-5 (the runbook: 2-3)")
    if not _between(train.get("learning_rate"), 1e-6, 1e-3):
        p.append("[train] learning_rate must be 1e-6 to 1e-3")
    if not _between(train.get("max_seq_len"), 256, 4096):
        p.append("[train] max_seq_len must be 256-4096")
    if not any(recipe.tasks.values()):
        p.append("[tasks] trains nothing: enable reply and/or understand")
    if not recipe.data:
        p.append("[[data]] lists no data set")
    for src in recipe.data:
        if src.kind not in SOURCE_KINDS:
            p.append(f"data {src.path!r}: kind {src.kind!r} is not one of {', '.join(SOURCE_KINDS)} (D-1685)")
        if not src.tasks or set(src.tasks) - set(TASKS):
            p.append(f"data {src.path!r}: tasks {list(src.tasks)} must be among {', '.join(TASKS)}")
    b = recipe.budget
    cap = b.get("cap_usd")
    if not _between(cap, 1, MAX_GPU_USD):
        p.append(f"[budget] cap_usd must be at most {MAX_GPU_USD:.0f} (gate G19)")
    if not _between(b.get("usd_per_hour"), 0.01, 50) or not _between(b.get("max_hours"), 0.1, 72):
        p.append("[budget] needs usd_per_hour and max_hours")
    elif _between(cap, 1, MAX_GPU_USD) and b["usd_per_hour"] * b["max_hours"] > cap:
        p.append(
            f"[budget] max_hours × usd_per_hour = {b['usd_per_hour'] * b['max_hours']:.2f} USD is above cap_usd {cap}: "
            "the run stops at max_hours, so they must fit the cap"
        )
    if not _between(b.get("tokens_per_second"), 1, 1e6):
        p.append("[budget] tokens_per_second (the GPU's training throughput estimate) is missing")
    rel = recipe.release
    if rel.get("quant") not in QUANTS:
        p.append(f"[release] quant must be one of {QUANTS}")
    if rel.get("private") is not True or str(rel.get("hf_repo", "")).count("/") != 1:
        p.append("[release] the adapter goes to a PRIVATE Hugging Face repository <org>/<name> (gate G19)")
    return p


# ======================================================================================= data =====
@dataclass
class SourceCheck:
    source: Source
    rows: int = 0
    sha256: str = ""
    problems: list[str] = field(default_factory=list)
    blocked: str = ""  # not made yet (a run waits for it; the recipe is still valid)
    skipped: int = 0  # export records left out of the examples (a placeholder the brain never shows a model)


def check_source(recipe: Recipe, src: Source) -> SourceCheck:
    out = SourceCheck(src)
    data = recipe.resolve(src.path)
    if not data.is_file():
        out.blocked = f"{src.path} is not there yet"
        return out
    out.sha256 = sha256_file(data)
    rows = read_jsonl(data)
    out.rows = len(rows)
    if src.kind == "export":
        mpath = recipe.resolve(src.manifest) if src.manifest else data.with_suffix(".manifest.json")
        if not mpath.is_file():
            out.problems.append(
                f"{src.path}: no export manifest (save the manifest beside the data, ai-models.md §8.6)"
            )
            return out
        manifest = json.loads(mpath.read_text(encoding="utf-8"))
        if manifest.get("format") != EXPORT_FORMAT:
            out.problems.append(f"{src.path}: the manifest is not ops' training export ({EXPORT_FORMAT})")
        if manifest.get("sha256") != out.sha256:
            out.problems.append(f"{src.path}: SHA-256 differs from the export manifest's")
        if manifest.get("rejected"):
            out.problems.append(
                f"{src.path}: the export rejected {manifest['rejected']} record(s): report the defect first"
            )
        bad = [r.get("id") for r in rows if r.get("provenance") != "owletly" or r.get("consent") != "granted"]
        if bad:
            out.problems.append(
                f"{src.path}: {len(bad)} record(s) not consented first-party data (D-746): {bad[:5]}"
            )
        # a second check after ops' de-identification, the one every synthetic row passes: a phone number, a long digit
        # run, an exact address or a placeholder the brain does not use left in the text refuses the whole set
        found: dict[str, list[Any]] = {}
        for r in rows:
            text = str((r.get("fields") or {}).get("text") or "")
            for p in pii_problems({"message": _export_text(text)}) if text else []:
                found.setdefault(p.split(":", 1)[0], []).append(r.get("id"))
        if found:
            ids = sorted({str(i) for v in found.values() for i in v})
            out.problems.append(
                f"{src.path}: {len(ids)} record(s) still hold personal data after de-identification "
                f"({', '.join(sorted(found))}): {ids[:5]}: report the defect (ai-models.md §8.6)"
            )
        out.skipped = sum(_export_unused(r) for r in rows)
        keys, _ = held_out()
        leaked = [r.get("id") for r in rows if text_key(str((r.get("fields") or {}).get("text", ""))) in keys]
        if leaked:
            out.problems.append(
                f"{src.path}: {len(leaked)} record(s) repeat an evaluation text: {leaked[:5]}"
            )
        return out
    if src.kind in ("synth", "distilled"):
        mpath = recipe.resolve(src.manifest) if src.manifest else manifest_path(data)
        if not mpath.is_file():
            out.problems.append(f"{src.path}: no manifest ({GENERATOR})")
        else:
            out.problems += [
                f"{src.path}: {p}"
                for p in manifest_problems(data, json.loads(mpath.read_text(encoding="utf-8")))
            ]
    problems, _ = check_rows(rows, corpus=src.kind == "corpus")
    if src.kind == "distilled":
        problems += [f"{r.get('id')}: no target" for r in rows if not r.get("target")]
    out.problems += [f"{src.path}: {p}" for p in problems[:50]]
    return out


# =================================================================================== examples =====
def _export_text(text: str) -> str:
    for a, b in _EXPORT_PLACEHOLDERS.items():
        text = text.replace(a, b)
    return text


def _export_unused(row: dict[str, Any]) -> bool:
    text = str((row.get("fields") or {}).get("text") or "")
    return any(p in text for p in _EXPORT_UNUSED)


def _label(row: dict[str, Any]) -> dict[str, Any]:
    label = row.get("label") or {"intent": row["intent"], "entities": {}}
    ents = {k: label.get("entities", {}).get(k) for k in ENTITY_KEYS}
    ents["product_codes"] = ents["product_codes"] or []
    ents["phone"] = "[PHONE_A]" if "[PHONE_A]" in row["message"] else None  # copied as written
    return {"intent": label["intent"], "entities": ents}


def examples(rows: list[dict[str, Any]], kind: str, tasks: dict[str, bool]) -> list[dict[str, Any]]:
    """Chat examples ``{"task", "messages": [system, user, assistant]}`` for the rows of one data set."""
    out: list[dict[str, Any]] = []
    for row in rows:
        if kind == "export":
            f = row.get("fields") or {}
            if (
                tasks.get("understand")
                and row.get("kind") == "message"
                and f.get("direction") == "in"  # closer.DirIn: what the customer wrote
                and f.get("intent") not in (None, "", "unknown")
                and f.get("text")
                and not _export_unused(row)
            ):
                msg = _export_text(str(f["text"]))
                label = {
                    "intent": f["intent"],
                    "entities": {k: ([] if k == "product_codes" else None) for k in ENTITY_KEYS},
                }
                out.append(
                    _chat("understand", UNDERSTAND_SYSTEM_PROMPT, understand_prompt({"text": msg}), label)
                )
            continue
        if tasks.get("reply"):
            target = row.get("target") or row.get("draft")
            draft = row.get("draft") or target
            user = build_user_prompt(
                row["intent"],
                row["language"],
                row["facts"],
                row["persona"],
                row["message"],
                draft,
                prompt="draft",
            )
            out.append(_chat("reply", system_prompt("draft"), user, target))
        if tasks.get("understand"):
            out.append(
                _chat(
                    "understand",
                    UNDERSTAND_SYSTEM_PROMPT,
                    understand_prompt({"text": row["message"]}),
                    _label(row),
                )
            )
    return out


def source_tasks(recipe: Recipe, src: Source) -> dict[str, bool]:
    """The tasks one data set trains: those the recipe trains at all and the set is listed for."""
    return {t: bool(recipe.tasks.get(t)) and t in src.tasks for t in TASKS}


def _chat(task: str, system: str, user: str, answer: Any) -> dict[str, Any]:
    text = answer if isinstance(answer, str) else json.dumps(answer, ensure_ascii=False)
    return {
        "task": task,
        "messages": [
            {"role": "system", "content": system},
            {"role": "user", "content": user},
            {"role": "assistant", "content": text},
        ],
    }


def _tokens(example: dict[str, Any]) -> int:
    return max(1, sum(len(m["content"].encode("utf-8")) for m in example["messages"]) // 3)


# ======================================================================================= plan =====
def plan(recipe: Recipe) -> dict[str, Any]:
    """What a run of ``recipe`` would train on and cost, and what blocks it. ``ready`` only when nothing does."""
    problems = recipe_problems(recipe)
    blockers: list[str] = []
    if not recipe.base_revision or len(recipe.base_revision) != 40:
        blockers.append(
            "[recipe] base_revision is not pinned to a 40-character commit of the base model's repository"
        )
    sets, all_examples = [], []
    for src in recipe.data:
        chk = check_source(recipe, src)
        problems += chk.problems
        if chk.blocked:
            blockers.append(chk.blocked)
        rows = read_jsonl(recipe.resolve(src.path)) if chk.rows and not chk.problems else []
        ex = examples(rows, src.kind, source_tasks(recipe, src))
        all_examples += ex
        sets.append(
            {
                "kind": src.kind,
                "path": src.path,
                "rows": chk.rows,
                "examples": len(ex),
                "skipped": chk.skipped,
                "sha256": chk.sha256,
            }
        )
    tokens = sum(_tokens(e) for e in all_examples) * int(recipe.train.get("epochs") or 1)
    b = recipe.budget
    hours = tokens / float(b.get("tokens_per_second") or 1) / 3600
    usd = hours * float(b.get("usd_per_hour") or 0)
    if all_examples and (hours > float(b.get("max_hours") or 0) or usd > float(b.get("cap_usd") or 0)):
        problems.append(
            f"the estimate ({hours:.1f} h, {usd:.2f} USD) is above the budget ({b.get('max_hours')} h, {b.get('cap_usd')} USD)"
        )
    if not all_examples:
        blockers.append("no training example yet (generate the synthetic set first)")
    return {
        "recipe": recipe.name,
        "recipe_sha256": recipe.sha256,
        "base": {
            "model": recipe.base_model,
            "revision": recipe.base_revision or None,
            "licence": recipe.base_licence,
        },
        "datasets": sets,
        "examples": {
            "total": len(all_examples),
            "reply": sum(e["task"] == "reply" for e in all_examples),
            "understand": sum(e["task"] == "understand" for e in all_examples),
        },
        "estimate": {
            "tokens": tokens,
            "gpu_hours": round(hours, 2),
            "usd": round(usd, 2),
            "max_hours": b.get("max_hours"),
            "cap_usd": b.get("cap_usd"),
        },
        "release": {
            "quant": recipe.release.get("quant"),
            "hf_repo": recipe.release.get("hf_repo"),
            "private": recipe.release.get("private"),
        },
        "problems": problems,
        "blockers": blockers,
        "ready": not problems and not blockers,
    }


def stop_after_s(recipe: Recipe) -> float:
    """The wall-clock limit of the GPU run: the budget's max_hours (the trainer stops there, the cap holds)."""
    return math.floor(float(recipe.budget.get("max_hours") or 0) * 3600)


def main(argv: list[str] | None = None) -> int:
    p = argparse.ArgumentParser(description="the LoRA recipe of Owletly's own model (ai-models.md §8.3)")
    sub = p.add_subparsers(dest="cmd", required=True)
    pl = sub.add_parser("plan", help="check the recipe and its data, and estimate the GPU run")
    pl.add_argument("recipe")
    pl.add_argument("--json", action="store_true")
    args = p.parse_args(argv)
    result = plan(load_recipe(Path(args.recipe)))
    if args.json:
        sys.stdout.write(json.dumps(result, ensure_ascii=False, indent=2) + "\n")
    else:
        e = result["estimate"]
        sys.stdout.write(
            f"recipe {result['recipe']}: {result['examples']['total']} examples "
            f"({result['examples']['reply']} reply, {result['examples']['understand']} understand); "
            f"estimate {e['gpu_hours']} GPU h, {e['usd']} USD (cap {e['cap_usd']} USD, stops at {e['max_hours']} h)\n"
        )
        for d in result["datasets"]:
            left_out = f" ({d['skipped']} left out: a placeholder no model sees)" if d.get("skipped") else ""
            sys.stdout.write(
                f"  {d['kind']:9} {d['path']}: {d['rows']} rows, {d['examples']} examples{left_out}\n"
            )
        for x in result["problems"]:
            sys.stdout.write(f"FAIL  {x}\n")
        for x in result["blockers"]:
            sys.stdout.write(f"WAIT  {x}\n")
        sys.stdout.write("ready for the GPU run\n" if result["ready"] else "not ready\n")
    return 1 if result["problems"] else 0


if __name__ == "__main__":
    raise SystemExit(main())
