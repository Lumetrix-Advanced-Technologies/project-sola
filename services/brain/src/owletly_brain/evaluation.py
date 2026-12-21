"""Offline evaluation of the deterministic NLU on a labelled JSONL set.

Row format: ``{"id", "lang", "text", "intent", "context"?, "entities"?}``.
Run: ``python -m owletly_brain.evaluation tests/data/eval_utterances.jsonl [more.jsonl ...]``
"""

from __future__ import annotations

import json
import sys
import time
from collections import Counter, defaultdict
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from .intents import INTENTS
from .nlu import understand

ENTITY_KEYS = ("phone", "address", "district", "product_codes", "quantity", "size", "color")


@dataclass
class EvalReport:
    total: int = 0
    correct: int = 0
    by_lang: dict[str, list[int]] = field(default_factory=lambda: defaultdict(lambda: [0, 0]))
    confusion: Counter[tuple[str, str]] = field(default_factory=Counter)
    errors: list[dict[str, Any]] = field(default_factory=list)
    entity_checks: int = 0
    entity_correct: int = 0
    entity_errors: list[dict[str, Any]] = field(default_factory=list)
    confidences: list[tuple[float, bool]] = field(default_factory=list)
    latencies_ms: list[float] = field(default_factory=list)

    @property
    def accuracy(self) -> float:
        return self.correct / self.total if self.total else 0.0

    @property
    def entity_accuracy(self) -> float:
        return self.entity_correct / self.entity_checks if self.entity_checks else 1.0

    def lang_accuracy(self) -> dict[str, float]:
        return {k: (c / t if t else 0.0) for k, (c, t) in sorted(self.by_lang.items())}

    def expected_calibration_error(self, bins: int = 5) -> float:
        if not self.confidences:
            return 0.0
        buckets: dict[int, list[tuple[float, bool]]] = defaultdict(list)
        for conf, ok in self.confidences:
            buckets[min(bins - 1, int(conf * bins))].append((conf, ok))
        ece = 0.0
        for items in buckets.values():
            avg_conf = sum(c for c, _ in items) / len(items)
            acc = sum(1 for _, ok in items if ok) / len(items)
            ece += len(items) / len(self.confidences) * abs(avg_conf - acc)
        return round(ece, 4)

    def p50_latency_ms(self) -> float:
        if not self.latencies_ms:
            return 0.0
        xs = sorted(self.latencies_ms)
        return xs[len(xs) // 2]

    def summary(self) -> str:
        lines = [
            f"intent accuracy: {self.correct}/{self.total} = {self.accuracy:.3f}",
            "per language: " + ", ".join(f"{k}={v:.3f}" for k, v in self.lang_accuracy().items()),
            f"entity accuracy: {self.entity_correct}/{self.entity_checks} = {self.entity_accuracy:.3f}",
            f"expected calibration error (5 bins): {self.expected_calibration_error()}",
            f"pipeline latency p50: {self.p50_latency_ms():.2f} ms",
        ]
        if self.confidences:
            ok = [c for c, k in self.confidences if k]
            bad = [c for c, k in self.confidences if not k]
            lines.append(
                f"mean confidence correct={sum(ok) / max(1, len(ok)):.3f} wrong={sum(bad) / max(1, len(bad)):.3f}"
            )
        confusions = [(k, v) for k, v in self.confusion.items() if k[0] != k[1]]
        if confusions:
            lines.append("confusions (gold -> predicted: count):")
            for (gold, pred), n in sorted(confusions, key=lambda kv: (-kv[1], kv[0])):
                lines.append(f"  {gold:>16} -> {pred:<16} {n}")
        per_intent = []
        for intent in INTENTS:
            tp = self.confusion.get((intent, intent), 0)
            gold = sum(v for (g, _), v in self.confusion.items() if g == intent)
            pred = sum(v for (_, p), v in self.confusion.items() if p == intent)
            if gold or pred:
                prec = tp / pred if pred else 0.0
                rec = tp / gold if gold else 0.0
                per_intent.append(f"  {intent:>16}  P={prec:.2f} R={rec:.2f} n={gold}")
        lines.append("per-intent precision/recall:")
        lines.extend(per_intent)
        for e in self.errors:
            lines.append(
                f"  MISS {e['id']} [{e['lang']}] {e['text']!r}: gold={e['gold']} pred={e['pred']} ({e['conf']})"
            )
        for e in self.entity_errors:
            lines.append(f"  ENTITY {e['id']} {e['key']}: expected={e['expected']!r} got={e['got']!r}")
        return "\n".join(lines)


def load_rows(path: str | Path) -> list[dict[str, Any]]:
    rows = []
    with open(path, encoding="utf-8") as fh:
        for line in fh:
            line = line.strip()
            if line:
                rows.append(json.loads(line))
    return rows


def evaluate(rows: list[dict[str, Any]]) -> EvalReport:
    report = EvalReport()
    for row in rows:
        t0 = time.perf_counter()
        u = understand(row["text"], context=row.get("context"))
        report.latencies_ms.append((time.perf_counter() - t0) * 1000)
        gold, pred = row["intent"], u.intent.intent
        ok = gold == pred
        report.total += 1
        report.correct += ok
        lang_bucket = "banglish+mixed" if row["lang"] in ("banglish", "mixed") else row["lang"]
        report.by_lang[lang_bucket][0] += ok
        report.by_lang[lang_bucket][1] += 1
        report.confusion[(gold, pred)] += 1
        report.confidences.append((u.intent.confidence, ok))
        if not ok:
            report.errors.append(
                {
                    "id": row["id"],
                    "lang": row["lang"],
                    "text": row["text"],
                    "gold": gold,
                    "pred": pred,
                    "conf": u.intent.confidence,
                }
            )
        for key, expected in (row.get("entities") or {}).items():
            got = getattr(u.entities, key)
            report.entity_checks += 1
            if got == expected:
                report.entity_correct += 1
            else:
                report.entity_errors.append({"id": row["id"], "key": key, "expected": expected, "got": got})
    return report


def main(argv: list[str] | None = None) -> int:
    args = argv if argv is not None else sys.argv[1:]
    if not args:
        here = Path(__file__).resolve().parents[2] / "tests" / "data" / "eval_utterances.jsonl"
        args = [str(here)]
    for path in args:
        print(f"== {path}")
        print(evaluate(load_rows(path)).summary())
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
