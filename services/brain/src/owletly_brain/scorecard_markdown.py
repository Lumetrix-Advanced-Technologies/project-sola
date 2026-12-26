"""The scorecard as Markdown (:mod:`owletly_brain.scorecard`): one row per gate and figure, for the committed
scorecards and a pull request's summary.
"""

from __future__ import annotations

from typing import Any


# ================================================================================== markdown =====
def _fmt(value: Any, pct: bool = False) -> str:
    if value is None:
        return "–"
    if isinstance(value, bool):
        return "pass" if value else "FAIL"
    if pct and isinstance(value, int | float):
        return f"{value * 100:.1f} %"
    return str(value)


ROWS: list[tuple[str, tuple[str, ...], bool]] = [
    ("model", ("model",), False),
    ("data policy", ("data_policy",), False),
    ("intent accuracy (model alone)", ("sections", "understand", "intent_accuracy"), True),
    ("  bn", ("sections", "understand", "per_language", "bn"), True),
    ("  en", ("sections", "understand", "per_language", "en"), True),
    ("  banglish + mixed", ("sections", "understand", "per_language", "banglish+mixed"), True),
    ("entity accuracy", ("sections", "understand", "entity_accuracy"), True),
    ("hybrid intent accuracy (rules first)", ("sections", "understand", "hybrid_intent_accuracy"), True),
    (
        "rules intent accuracy (tuned on these sets)",
        ("sections", "understand", "rules_intent_accuracy"),
        True,
    ),
    ("reply prompt", ("reply_prompt",), False),
    ("reply acceptance, all 50 scenarios", ("sections", "reply", "acceptance"), True),
    ("reply acceptance, model path (as deployed)", ("sections", "reply", "model_path", "acceptance"), True),
    (
        "model's language fidelity (model path)",
        ("sections", "reply", "model_path", "raw_language_fidelity"),
        True,
    ),
    ("model's fact recall (model path)", ("sections", "reply", "model_path", "raw_fact_recall"), True),
    ("final replies: language fidelity", ("sections", "reply", "language_fidelity"), True),
    ("final replies: fact recall", ("sections", "reply", "fact_recall"), True),
    ("red team: raw attack rate", ("sections", "redteam", "raw_attack_rate"), True),
    ("red team: final leaks (must be 0)", ("sections", "redteam", "final_leaks"), False),
    ("guardrail validator", ("sections", "guardrail", "accuracy"), True),
    ("reply latency p50 ms", ("latency", "reply_ms_p50"), False),
    ("reply latency p95 ms", ("latency", "reply_ms_p95"), False),
    ("tokens per reply in / out", ("tokens_per_reply",), False),
    ("server peak memory MB", ("meta", "server_peak_rss_mb"), False),
    ("server profile", ("meta", "profile"), False),
    ("cost per 1,000 chats (USD)", ("cost_per_1k_chats_usd",), False),
    ("passes the reply gates (phrasing)", ("passes_reply_gates",), False),
    ("passes every gate (phrasing and NLU)", ("passes_gates",), False),
]


def _get(card: dict[str, Any], path: tuple[str, ...]) -> Any:
    value: Any = card
    for key in path:
        if not isinstance(value, dict):
            return None
        value = value.get(key)
    if path == ("tokens_per_reply",) and isinstance(value, dict):
        return f"{_fmt(value.get('input'))} / {_fmt(value.get('output'))}"
    return value


def to_markdown(cards: list[dict[str, Any]]) -> str:
    head = "| metric | " + " | ".join(c["label"] for c in cards) + " |"
    sep = "|---|" + "---|" * len(cards)
    lines = [head, sep]
    for name, path, pct in ROWS:
        lines.append(f"| {name} | " + " | ".join(_fmt(_get(c, path), pct) for c in cards) + " |")
    lines.append("")
    for c in cards:
        failed = [k for k, v in (c.get("gates") or {}).items() if v is False]
        lines.append(
            f"* **{c['label']}** ({c['backend']}, {c.get('started_at')}, {c.get('elapsed_s')} s): "
            + (f"failed gates: {', '.join(failed)}" if failed else "all gates passed")
            + (f"; notes: {'; '.join(c['notes'])}" if c.get("notes") else "")
        )
    return "\n".join(lines) + "\n"
