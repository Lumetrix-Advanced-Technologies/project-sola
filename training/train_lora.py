#!/usr/bin/env python3
"""Train Owletly's own LoRA adapter on a rented GPU (beta D5 M2; kb/runbooks/ai-models.md §8.3 step 3).

    python training/train_lora.py training/recipe.toml --plan     # anywhere: the checks and the estimate, no GPU
    python training/train_lora.py training/recipe.toml            # the GPU machine: refuses unless the plan is ready

The GPU machine needs the brain package (``pip install -e services/brain``) and the training stack
(``pip install torch transformers peft trl datasets``), installed there only: none of it is a dependency of the brain
or of the production server. The run reads only the recipe's data sets, after ``owletly_brain.recipe.plan`` checked
them (allowed kinds, manifests, SHA-256, no evaluation text, no personal data), stops at the budget's ``max_hours``
whatever happens, and writes ``training/out/<name>/`` (git-ignored): the adapter and ``run.json`` (the recipe's
SHA-256, the data sets' SHA-256, the base revision, the settings, the GPU hours). Next: ``training/release.sh``.
Nothing here uploads anything.
"""

from __future__ import annotations

import argparse
import json
import sys
import time
from datetime import UTC, datetime
from pathlib import Path

from owletly_brain.recipe import examples, load_recipe, plan, source_tasks, stop_after_s
from owletly_brain.synth import read_jsonl


def _train(recipe_path: Path, out_dir: Path) -> int:
    recipe = load_recipe(recipe_path)
    result = plan(recipe)
    if not result["ready"]:
        for line in result["problems"] + result["blockers"]:
            sys.stderr.write(f"not ready: {line}\n")
        return 1
    try:  # the GPU machine's stack, never the brain's dependencies
        import torch
        from datasets import Dataset
        from peft import LoraConfig
        from transformers import AutoModelForCausalLM, AutoTokenizer, TrainerCallback
        from trl import SFTConfig, SFTTrainer
    except ImportError as exc:
        sys.stderr.write(
            f"the training stack is not installed here ({exc.name}): pip install torch transformers peft trl datasets\n"
        )
        return 2

    rows = []
    for src in recipe.data:
        rows += examples(read_jsonl(recipe.resolve(src.path)), src.kind, source_tasks(recipe, src))
    deadline = time.monotonic() + stop_after_s(recipe)

    class Budget(TrainerCallback):  # the cap holds: stop at max_hours, save what was learned
        def on_step_end(self, args, state, control, **kwargs):  # transformers calls it with these
            if time.monotonic() >= deadline:
                control.should_training_stop = True
                control.should_save = True
            return control

    tok = AutoTokenizer.from_pretrained(recipe.base_model, revision=recipe.base_revision)
    model = AutoModelForCausalLM.from_pretrained(
        recipe.base_model, revision=recipe.base_revision, torch_dtype=torch.bfloat16
    )
    lora, train = recipe.lora, recipe.train
    peft_config = LoraConfig(
        r=int(lora["rank"]),
        lora_alpha=int(lora["alpha"]),
        lora_dropout=float(lora.get("dropout", 0.05)),
        target_modules=list(lora["target_modules"]),
        task_type="CAUSAL_LM",
    )
    adapter_dir = out_dir / "adapter"
    config = SFTConfig(
        output_dir=str(out_dir / "checkpoints"),
        num_train_epochs=float(train["epochs"]),
        learning_rate=float(train["learning_rate"]),
        per_device_train_batch_size=int(train.get("batch_size", 8)),
        gradient_accumulation_steps=int(train.get("gradient_accumulation", 1)),
        warmup_ratio=float(train.get("warmup_ratio", 0.03)),
        max_length=int(train["max_seq_len"]),
        seed=int(train.get("seed", 7)),
        bf16=True,
        logging_steps=20,
        save_strategy="epoch",
        report_to=[],
        assistant_only_loss=True,  # learn the answers, not the prompts
    )
    started = datetime.now(UTC)
    t0 = time.monotonic()
    trainer = SFTTrainer(
        model=model,
        args=config,
        train_dataset=Dataset.from_list([{"messages": r["messages"]} for r in rows]),
        processing_class=tok,
        peft_config=peft_config,
        callbacks=[Budget()],
    )
    trainer.train()
    trainer.model.save_pretrained(str(adapter_dir))
    tok.save_pretrained(str(adapter_dir))
    hours = (time.monotonic() - t0) / 3600
    run = {
        "recipe": recipe.name,
        "recipe_sha256": result["recipe_sha256"],
        "base": result["base"],
        "datasets": result["datasets"],
        "examples": result["examples"],
        "lora": recipe.lora,
        "train": recipe.train,
        "started_at": started.isoformat(timespec="seconds"),
        "gpu_hours": round(hours, 2),
        "estimated_usd": round(hours * float(recipe.budget["usd_per_hour"]), 2),
        "stopped_by_budget": time.monotonic() >= deadline,
    }
    (out_dir / "run.json").write_text(json.dumps(run, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    sys.stdout.write(
        f"adapter: {adapter_dir} ({run['gpu_hours']} GPU h); next: training/release.sh {out_dir}\n"
    )
    return 0


def main(argv: list[str] | None = None) -> int:
    p = argparse.ArgumentParser(
        description="train Owletly's own LoRA adapter (kb/runbooks/ai-models.md §8.3)"
    )
    p.add_argument("recipe")
    p.add_argument(
        "--plan", action="store_true", help="only check the recipe and its data and estimate the run"
    )
    p.add_argument("--out", default=None, help="default: training/out/<recipe name>")
    args = p.parse_args(argv)
    recipe_path = Path(args.recipe)
    if args.plan:
        from owletly_brain.recipe import main as plan_main

        return plan_main(["plan", str(recipe_path)])
    recipe = load_recipe(recipe_path)
    out_dir = Path(args.out) if args.out else recipe_path.resolve().parent / "out" / recipe.name
    out_dir.mkdir(parents=True, exist_ok=True)
    return _train(recipe_path, out_dir)


if __name__ == "__main__":
    raise SystemExit(main())
