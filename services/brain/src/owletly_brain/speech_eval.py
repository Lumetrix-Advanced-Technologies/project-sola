"""Word accuracy of the Bangla speech path (beta A13 part 2; kb/runbooks/voice.md §9, ADR-0032).

The set is synthetic, made on the dev machine by :mod:`owletly_brain.synth` (D5's generator: made-up shops, customers,
products and addresses, no personal data) and the call scripts of :mod:`owletly_brain.voice`:

    python -m owletly_brain.speech_eval generate --seed 7 --out tests/data/speech_bn.jsonl     # + .manifest.json
    python -m owletly_brain.speech_eval check tests/data/speech_bn.jsonl
    python -m owletly_brain.speech_eval run tests/data/speech_bn.jsonl --tts selfhosted --stt selfhosted \\
        --channel phone --label bn-voice+whisper --json out/speech.json --md out/speech.md
    python -m owletly_brain.speech_eval transcribe call.wav --reference transcript.json      # one recorded call
    python -m owletly_brain.speech_eval check-reports                                         # speech-evals/

Three kinds of row, Bengali script only: ``message`` (what customers say: synth's Bangla messages), ``reply`` (synth's
template replies, product names in their Bengali form) and ``script`` (the confirmation call's turns, from the SSML, numbers already words). ``run`` speaks
each row with the TTS provider, passes it through the phone line when ``--channel phone`` (8 kHz G.711 µ-law, what a
customer's handset gets), recognises it with the STT provider and scores the transcript against the row's text:

* both sides are normalised alike (:func:`speech_words`): NFC without zero-width joiners, lower case, punctuation and
  the danda out, every number (Bangla or ASCII digits, grouped or not) as Bengali words, so "১,৫০০" and
  "এক হাজার পাঁচশো" agree;
* the word error rate is (substitutions + deletions + insertions) / reference words over the whole set, and the
  word accuracy is 1 - WER (at least 0); the character error rate is reported beside it;
* the gates: word accuracy at least :data:`MIN_WORD_ACCURACY` over the set and :data:`MIN_CATEGORY_WORD_ACCURACY` in
  every kind of row. A voice or recogniser below them does not speak or listen to customers.

The round trip measures the pair: a voice the recogniser cannot follow fails as surely as a recogniser that cannot
hear Bangla. The run with Owletly's own servers is a server step (no model weights on the dev machine): its report is
committed under ``services/brain/speech-evals/`` and checked by ``check-reports``. The simulators score 1.0 by
construction (the TTS simulator writes its text into the audio); ``--sim-error-rate`` makes the STT simulator err, which
is how the scoring and the gates are tested.
"""

from __future__ import annotations

import argparse
import asyncio
import hashlib
import json
import random
import re
import sys
import unicodedata
from collections import Counter
from dataclasses import dataclass, field
from datetime import date
from pathlib import Path
from typing import Any

from . import __version__
from .audio import AudioError, decode_wav, encode_wav, telephone_channel
from .normalize import bn_digits_to_ascii
from .numerals import bengali_words
from .providers.stt import SimulatedSTT, SpeechToText
from .providers.tts import SpeechError, TextToSpeech, spoken_text
from .voice import build_call_script

KIND = "owletly-speech-eval"
VERSION = 1
CATEGORIES = ("message", "reply", "script")
MIN_WORD_ACCURACY = 0.85
MIN_CATEGORY_WORD_ACCURACY = 0.80
DEFAULT_PER_CATEGORY = 60
DEFAULT_SET = Path(__file__).resolve().parents[2] / "tests" / "data" / "speech_bn.jsonl"
REPORTS_DIR = Path(__file__).resolve().parents[2] / "speech-evals"
MAX_REPORT_BYTES = 2 << 20
# The committed evaluation sets a report may be scored on, by SHA-256 → their row count (BUG-1515): only a run on a
# whole listed set decides anything, never one on an easier, partial or home-made file of 100 rows. Today the set is
# tests/data/speech_bn.jsonl as its manifest records it; a regenerated set adds its digest here
# (test_the_committed_set_is_a_listed_set). The image carries no tests/, so the digests live in the code.
SETS: dict[str, int] = {"4cda08edf5f4e48ea5fadcb3262bfe8f4ec0be9c3c9b81627bc16edb7b667973": 180}

# ======================================================================================= scoring =====
_ZERO_WIDTH = dict.fromkeys(map(ord, "​‌‍⁠﻿"))
_NUMBER_RE = re.compile(r"\d+")
_GROUPED_RE = re.compile(r"(?<=\d)[,\u066c](?=\d)")  # 1,25,000 and ১,৩১০: one number


def _punct_to_space(text: str) -> str:
    # letters, combining marks (Bengali vowel signs, virama, nukta) and digits stay; the rest is a word boundary
    return "".join(ch if unicodedata.category(ch)[0] in "LMN" else " " for ch in text)


def speech_words(text: str) -> list[str]:
    """The words a transcript is scored on (see the module docstring)."""
    s = unicodedata.normalize("NFC", text).translate(_ZERO_WIDTH).lower()
    s = _punct_to_space(_GROUPED_RE.sub("", bn_digits_to_ascii(s)))
    s = _NUMBER_RE.sub(lambda m: f" {bengali_words(int(m.group()))} ", s)
    return s.split()


def _edits(ref: list[Any], hyp: list[Any]) -> tuple[int, int, int]:
    """(substitutions, deletions, insertions) of a minimum edit alignment of ``hyp`` to ``ref``."""
    n, m = len(ref), len(hyp)
    # cost, subs, dels, ins per cell; one row at a time
    prev = [(j, 0, 0, j) for j in range(m + 1)]
    for i in range(1, n + 1):
        cur = [(i, 0, i, 0)]
        for j in range(1, m + 1):
            if ref[i - 1] == hyp[j - 1]:
                best = prev[j - 1]
            else:
                c_sub, c_del, c_ins = prev[j - 1], prev[j], cur[j - 1]
                best = min(
                    (c_sub[0] + 1, c_sub[1] + 1, c_sub[2], c_sub[3]),
                    (c_del[0] + 1, c_del[1], c_del[2] + 1, c_del[3]),
                    (c_ins[0] + 1, c_ins[1], c_ins[2], c_ins[3] + 1),
                )
            cur.append(best)
        prev = cur
    _, s, d, ins = prev[m]
    return s, d, ins


@dataclass(slots=True)
class Score:
    words: int = 0
    substitutions: int = 0
    deletions: int = 0
    insertions: int = 0
    chars: int = 0
    char_errors: int = 0

    @property
    def word_errors(self) -> int:
        return self.substitutions + self.deletions + self.insertions

    @property
    def wer(self) -> float:
        return self.word_errors / self.words if self.words else 0.0

    @property
    def word_accuracy(self) -> float:
        return max(0.0, 1.0 - self.wer)

    @property
    def cer(self) -> float:
        return self.char_errors / self.chars if self.chars else 0.0

    def add(self, other: Score) -> None:
        self.words += other.words
        self.substitutions += other.substitutions
        self.deletions += other.deletions
        self.insertions += other.insertions
        self.chars += other.chars
        self.char_errors += other.char_errors

    def as_dict(self) -> dict[str, Any]:
        return {
            "words": self.words,
            "substitutions": self.substitutions,
            "deletions": self.deletions,
            "insertions": self.insertions,
            "wer": round(self.wer, 4),
            "word_accuracy": round(self.word_accuracy, 4),
            "chars": self.chars,
            "cer": round(self.cer, 4),
        }


def score(reference: str, hypothesis: str) -> Score:
    ref, hyp = speech_words(reference), speech_words(hypothesis)
    s, d, i = _edits(ref, hyp)
    ref_chars, hyp_chars = list(" ".join(ref)), list(" ".join(hyp))
    return Score(len(ref), s, d, i, len(ref_chars), sum(_edits(ref_chars, hyp_chars)))


# ===================================================================================== the set =====
# Bengali spellings of synth's made-up shops and customers (the set is read aloud: Bengali script only)
SHOP_BN = {
    "Shapla Store": "শাপলা স্টোর",
    "Nodi Boutique": "নদী বুটিক",
    "Megh Collection": "মেঘ কালেকশন",
    "Kashful Crafts": "কাশফুল ক্রাফটস",
    "Bokul Bazar": "বকুল বাজার",
    "Jhinuk Shop": "ঝিনুক শপ",
    "Palki Fashion": "পালকি ফ্যাশন",
    "Doel House": "দোয়েল হাউস",
    "Shimul Outlet": "শিমুল আউটলেট",
    "Ilish Mart": "ইলিশ মার্ট",
}
CUSTOMER_BN = {
    "Rokeya Banu": "রোকেয়া বানু",
    "Kamrul Hasan": "কামরুল হাসান",
    "Shathi Akter": "সাথী আক্তার",
    "Habibur Rahman": "হাবিবুর রহমান",
    "Nasrin Sultana": "নাসরিন সুলতানা",
    "Faruk Mia": "ফারুক মিয়া",
    "Lovely Begum": "লাভলী বেগম",
    "Sohel Rana": "সোহেল রানা",
    "Mitali Das": "মিতালী দাস",
    "Arif Hossain": "আরিফ হোসেন",
}
_LATIN_RE = re.compile(r"[A-Za-z]")
_SPEAKABLE_RE = re.compile(r"[ঀ-৿0-9\s,.;:!?।()'\"\-–—]+")
_BN_LETTER_RE = re.compile(r"[ঀ-৿]")


def speakable(text: str) -> bool:
    """A row the set may hold: Bengali script (digits and punctuation allowed), at least two words, no placeholder."""
    return (
        bool(text.strip())
        and "[" not in text
        and not _LATIN_RE.search(text)
        and bool(_SPEAKABLE_RE.fullmatch(text))
        and len(speech_words(text)) >= 2
        and bool(_BN_LETTER_RE.search(text))
    )


_CODE_RE = re.compile(r"\s*\((?:[A-Z]{2}-?\d+)\)|\b[A-Z]{2}-?\d+\b")


def _bangla(text: str) -> str:
    """A synth text as a Bangla shop says it: the catalogue's English product names in their Bengali form, product and
    order codes left out (a code is read letter by letter, which the set does not score)."""
    from .synth import CATALOGUE

    for product in CATALOGUE:
        text = text.replace(product.en, product.bn)
    return re.sub(r"[ \t]{2,}", " ", _CODE_RE.sub("", text)).strip()


def _key(text: str) -> str:
    return " ".join(speech_words(text))


def generate_set(seed: int = 7, per_category: int = DEFAULT_PER_CATEGORY) -> list[dict[str, Any]]:
    """``per_category`` rows of each kind (fewer when synth has no more distinct ones), deterministic for ``seed``."""
    from . import synth  # lazy: the generator is only needed here

    if not 1 <= per_category <= 500:
        raise ValueError("per_category must be in [1, 500]")
    gen = synth.generate(rows=min(synth.MAX_ROWS, max(600, per_category * 40)), seed=seed)
    seen: set[str] = set()
    picked: dict[str, list[dict[str, Any]]] = {c: [] for c in CATEGORIES}
    for row in gen.rows:
        if row["language"] != "bn":
            continue
        for category, raw in (("message", row["message"]), ("reply", row["draft"])):
            text = _bangla(raw)
            if len(picked[category]) >= per_category or not speakable(text) or _key(text) in seen:
                continue
            seen.add(_key(text))
            picked[category].append(
                {"category": category, "intent": row["intent"], "source": row["id"], "text": text}
            )
    rng = random.Random(seed)
    order = 0
    while len(picked["script"]) < per_category and order < per_category * 4:
        order += 1
        w = synth._draw_world(rng)
        shop = rng.choice(synth.SHOPS)
        script = build_call_script(
            {
                "shop_name": SHOP_BN[shop],
                "customer_name": CUSTOMER_BN[w.customer],
                "items": [{"name": w.product.bn, "quantity": w.qty}],
                "cod_amount_minor": w.price * w.qty * 100,
                "delivery_charge_minor": rng.choice((60, 80, 120)) * 100,
                "currency": "BDT",
                "payment_method": "cod",
                "address": w.address_bn,
            },
            "bn",
        )
        for turn in script.turns:
            text = spoken_text(ssml=turn.ssml, language="bn")
            if len(picked["script"]) >= per_category or not speakable(text) or _key(text) in seen:
                continue
            seen.add(_key(text))
            picked["script"].append(
                {
                    "category": "script",
                    "intent": turn.id,
                    "source": f"script:{order}:{turn.id}",
                    "text": text,
                    "ssml": turn.ssml,
                }
            )
    rows = [r for c in CATEGORIES for r in picked[c]]
    return [{"id": f"sp-{seed}-{i + 1:04d}", **r} for i, r in enumerate(rows)]


def check_set(rows: list[dict[str, Any]]) -> list[str]:
    problems: list[str] = []
    ids: set[str] = set()
    keys: set[str] = set()
    for n, row in enumerate(rows, 1):
        rid = row.get("id")
        if not isinstance(rid, str) or rid in ids:
            problems.append(f"row {n}: missing or duplicate id")
            continue
        ids.add(rid)
        if row.get("category") not in CATEGORIES:
            problems.append(f"{rid}: category must be one of {CATEGORIES}")
        text = row.get("text")
        if not isinstance(text, str) or not speakable(text):
            problems.append(f"{rid}: text must be Bengali script, two words or more, no placeholder or Latin")
            continue
        if _key(text) in keys:
            problems.append(f"{rid}: duplicate text")
        keys.add(_key(text))
        ssml = row.get("ssml")
        if ssml is not None and (not isinstance(ssml, str) or _key(spoken_text(ssml=ssml)) != _key(text)):
            problems.append(f"{rid}: its SSML does not say its text")
    return problems


def sha256_bytes(raw: bytes) -> str:
    return hashlib.sha256(raw).hexdigest()


def manifest_path(data: Path) -> Path:
    return data.with_name(data.name.removesuffix(".jsonl") + ".manifest.json")


def write_set(rows: list[dict[str, Any]], out: Path, *, seed: int, per_category: int) -> dict[str, Any]:
    from . import synth

    out.parent.mkdir(parents=True, exist_ok=True)
    raw = "".join(json.dumps(r, ensure_ascii=False, sort_keys=True) + "\n" for r in rows).encode()
    out.write_bytes(raw)
    manifest = {
        "kind": "owletly-speech-set",
        "generator": "owletly_brain.speech_eval",
        "synth": {"generator": synth.GENERATOR, "version": synth.GENERATOR_VERSION},
        "brain_version": __version__,
        "seed": seed,
        "per_category": per_category,
        "rows": len(rows),
        "by_category": dict(Counter(r["category"] for r in rows)),
        "words": sum(len(speech_words(r["text"])) for r in rows),
        "sha256": sha256_bytes(raw),
    }
    manifest_path(out).write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return manifest


def read_set(path: Path) -> list[dict[str, Any]]:
    return [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines() if line.strip()]


def manifest_problems(data: Path) -> list[str]:
    mpath = manifest_path(data)
    if not mpath.is_file():
        return [f"no manifest {mpath.name} beside the set"]
    manifest = json.loads(mpath.read_text(encoding="utf-8"))
    rows = read_set(data)
    problems = []
    if manifest.get("sha256") != sha256_bytes(data.read_bytes()):
        problems.append("the set's SHA-256 is not the manifest's (regenerate it with `speech_eval generate`)")
    if manifest.get("rows") != len(rows):
        problems.append(f"the manifest counts {manifest.get('rows')} rows, the set has {len(rows)}")
    return problems


# ======================================================================================= the run =====
@dataclass
class Report:
    label: str
    tts: dict[str, Any]
    stt: dict[str, Any]
    channel: str
    set_path: str
    set_sha256: str
    total: Score = field(default_factory=Score)
    by_category: dict[str, Score] = field(default_factory=dict)
    rows: list[dict[str, Any]] = field(default_factory=list)
    errors: Counter[str] = field(default_factory=Counter)

    def gates(
        self, min_word_accuracy: float = MIN_WORD_ACCURACY, min_category: float = MIN_CATEGORY_WORD_ACCURACY
    ) -> dict[str, Any]:
        failures = []
        if self.total.words == 0:
            failures.append("no row was scored")
        if self.total.word_accuracy < min_word_accuracy:
            failures.append(f"word accuracy {self.total.word_accuracy:.3f} < {min_word_accuracy}")
        for cat, sc in sorted(self.by_category.items()):
            if sc.word_accuracy < min_category:
                failures.append(f"{cat}: word accuracy {sc.word_accuracy:.3f} < {min_category}")
        if self.errors:
            failures.append(f"{sum(self.errors.values())} row(s) failed: {dict(self.errors)}")
        return {
            "min_word_accuracy": min_word_accuracy,
            "min_category_word_accuracy": min_category,
            "passed": not failures,
            "failures": failures,
        }

    def as_dict(self, *, keep_text: bool = False, **gate_args: float) -> dict[str, Any]:
        rows = (
            self.rows if keep_text else [{k: v for k, v in r.items() if k != "hypothesis"} for r in self.rows]
        )
        return {
            "kind": KIND,
            "version": VERSION,
            "label": self.label,
            "date": date.today().isoformat(),
            "brain_version": __version__,
            "providers": {"tts": self.tts, "stt": self.stt},
            "channel": self.channel,
            "set": {"path": self.set_path, "sha256": self.set_sha256, "rows": len(self.rows)},
            "totals": self.total.as_dict(),
            "by_category": {c: s.as_dict() for c, s in sorted(self.by_category.items())},
            "gates": self.gates(**gate_args),
            "errors": dict(self.errors),
            "rows": rows,
        }


def _provider_info(p: Any) -> dict[str, Any]:
    return {"name": p.name, "model": getattr(p, "model", None)}


async def run_eval(
    rows: list[dict[str, Any]],
    tts: TextToSpeech,
    stt: SpeechToText,
    *,
    channel: str = "phone",
    label: str = "",
    set_path: str = "",
    set_sha256: str = "",
    concurrency: int = 2,
) -> Report:
    if channel not in ("phone", "clean"):
        raise ValueError("channel must be phone or clean")
    report = Report(
        label or f"{tts.name}+{stt.name}",
        _provider_info(tts),
        _provider_info(stt),
        channel,
        set_path,
        set_sha256,
    )
    sem = asyncio.Semaphore(max(1, concurrency))

    async def one(row: dict[str, Any]) -> dict[str, Any]:
        async with sem:
            try:
                spoken = await tts.synthesize(
                    text=None if row.get("ssml") else row["text"],
                    ssml=row.get("ssml"),
                    language="bn",
                    voice=None,
                )
                audio = spoken.audio
                if channel == "phone":
                    decoded = decode_wav(audio)
                    line = telephone_channel(decoded)
                    audio = encode_wav(line.samples, line.rate, chunks=decoded.chunks)
                heard = await stt.transcribe(audio, content_type="audio/wav", language="bn")
            except (SpeechError, AudioError) as exc:
                reason = getattr(exc, "reason", "bad_audio")
                return {"id": row["id"], "category": row["category"], "error": reason}
        sc = score(row["text"], heard.text)
        return {"id": row["id"], "category": row["category"], "hypothesis": heard.text, "score": sc}

    for r in await asyncio.gather(*(one(row) for row in rows)):
        if "error" in r:
            report.errors[r["error"]] += 1
            report.rows.append(r)
            continue
        sc: Score = r.pop("score")
        report.total.add(sc)
        report.by_category.setdefault(r["category"], Score()).add(sc)
        report.rows.append(
            {
                **r,
                "words": sc.words,
                "word_errors": sc.word_errors,
                "word_accuracy": round(sc.word_accuracy, 4),
            }
        )
    return report


def markdown(card: dict[str, Any]) -> str:
    g = card["gates"]
    lines = [
        f"# Speech evaluation: {card['label']}",
        "",
        f"{card['date']} · TTS `{card['providers']['tts']['name']}` ({card['providers']['tts'].get('model') or '-'}) · "
        f"STT `{card['providers']['stt']['name']}` ({card['providers']['stt'].get('model') or '-'}) · channel "
        f"`{card['channel']}` · set `{card['set']['path']}` ({card['set']['rows']} rows)",
        "",
        "| Rows | Words | Word accuracy | WER | CER |",
        "|---|---|---|---|---|",
        f"| all | {card['totals']['words']} | {card['totals']['word_accuracy']:.3f} | {card['totals']['wer']:.3f} | "
        f"{card['totals']['cer']:.3f} |",
    ]
    for cat, s in card["by_category"].items():
        lines.append(f"| {cat} | {s['words']} | {s['word_accuracy']:.3f} | {s['wer']:.3f} | {s['cer']:.3f} |")
    verdict = "passed" if g["passed"] else "FAILED: " + "; ".join(g["failures"])
    lines += [
        "",
        f"Gates (word accuracy ≥ {g['min_word_accuracy']}, every kind ≥ "
        f"{g['min_category_word_accuracy']}): **{verdict}**",
        "",
    ]
    return "\n".join(lines)


def report_problems(card: dict[str, Any]) -> list[str]:
    """A committed report is one ``run`` wrote, its gates recomputed from its totals, and it says it passed only if
    it did (a server run decides whether a voice speaks to customers)."""
    problems = []
    if card.get("kind") != KIND:
        return [f"not a {KIND} report"]
    for key in ("label", "providers", "channel", "set", "totals", "by_category", "gates", "rows"):
        if key not in card:
            problems.append(f"missing {key}")
    if problems:
        return problems
    if (
        card["providers"].get("tts", {}).get("name") == "simulator"
        or card["providers"].get("stt", {}).get("name") == "simulator"
    ):
        problems.append("a simulator run decides nothing: only runs of real providers are committed")
    if card["channel"] != "phone":
        problems.append("a committed run goes through the phone channel (--channel phone)")
    g = card["gates"]
    wa = card["totals"].get("word_accuracy", 0.0)
    worst = min((s.get("word_accuracy", 0.0) for s in card["by_category"].values()), default=0.0)
    passes = (
        wa >= g.get("min_word_accuracy", 1)
        and worst >= g.get("min_category_word_accuracy", 1)
        and not card.get("errors")
    )
    if g.get("min_word_accuracy", 0) < MIN_WORD_ACCURACY or g.get("min_category_word_accuracy", 0) < (
        MIN_CATEGORY_WORD_ACCURACY
    ):
        problems.append("the gates were lowered below the module's thresholds")
    if bool(g.get("passed")) != passes:
        problems.append("its 'passed' does not follow from its totals")
    if card["set"].get("rows", 0) < 100:
        problems.append("a run of fewer than 100 rows (--limit) decides nothing")
    listed = SETS.get(str(card["set"].get("sha256") or ""))
    if listed is None:
        problems.append(
            "the run was not scored on a committed evaluation set (set.sha256 is not one of speech_eval.SETS: "
            "tests/data/speech_bn.jsonl as its manifest records it)"
        )
    elif card["set"].get("rows") != listed:
        problems.append(
            f"the run scored {card['set'].get('rows')} of the set's {listed} rows: score the whole set"
        )
    missing = [c for c in CATEGORIES if c not in card["by_category"]]
    if missing:
        problems.append(f"the run has no word accuracy for every kind of row ({', '.join(missing)} missing)")
    return problems


def serving_problems(kind: str, provider: str, model: str, root: Path = REPORTS_DIR) -> list[str]:
    """Why ``provider``/``model`` may not speak to (TTS) or listen to (STT) customers in production (empty: it may;
    ADR-0032, kb/runbooks/voice.md §9.3, BUG-1514): the newest committed report that ran it in that role must be a
    valid one (:func:`report_problems`) that passed its gates. ``kind`` is ``tts`` or ``stt``."""
    key = kind.lower()
    found: list[tuple[str, str, dict[str, Any]]] = []
    files = sorted(root.rglob("*.json")) if root.is_dir() else []
    for f in files:
        try:
            if f.stat().st_size > MAX_REPORT_BYTES:
                continue
            card = json.loads(f.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            continue
        if not isinstance(card, dict):
            continue
        p = (card.get("providers") or {}).get(key) or {}
        if card.get("kind") == KIND and p.get("name") == provider and (p.get("model") or "") == model:
            found.append((str(card.get("date") or ""), str(f.relative_to(root)), card))
    if not found:
        return [
            f"no committed speech evaluation ran {key.upper()} {provider} {model!r} "
            f"({root}; kb/runbooks/voice.md §9: a server run must pass before customers hear or are heard by it)"
        ]
    _, rel, card = max(found, key=lambda x: (x[0], x[1]))
    problems = [f"{rel}: {p}" for p in report_problems(card)]
    if not problems and not (card.get("gates") or {}).get("passed"):
        problems.append(f"{rel}: the newest run of it failed its gates")
    return problems


def check_reports(root: Path = REPORTS_DIR) -> list[str]:
    problems = []
    for f in sorted(root.rglob("*")):
        if f.is_dir() or f.name.startswith("."):
            continue
        rel = f.relative_to(root)
        if f.suffix == ".md":
            continue
        if f.suffix != ".json":
            problems.append(f"{rel}: only speech-eval JSON reports and Markdown notes belong here")
            continue
        if f.stat().st_size > MAX_REPORT_BYTES:
            problems.append(f"{rel}: larger than {MAX_REPORT_BYTES} bytes")
            continue
        try:
            card = json.loads(f.read_text(encoding="utf-8"))
        except ValueError as exc:
            problems.append(f"{rel}: not JSON: {exc}")
            continue
        problems += [f"{rel}: {p}" for p in report_problems(card)]
    return problems


# ===================================================================================== providers =====
def _providers(args: argparse.Namespace) -> tuple[TextToSpeech, SpeechToText]:
    """The providers ``--tts`` / ``--stt`` name: ``env`` as the brain is configured, ``selfhosted`` with the command's
    URL and model over the environment's, ``simulator``; the brain's own validation applies (no vendor URL)."""
    from dataclasses import replace

    from .config import Settings
    from .providers import build_stt_provider, build_tts_provider

    settings = Settings.from_env()
    changes: dict[str, Any] = {}
    for kind in ("tts", "stt"):
        choice = getattr(args, kind)
        if choice == "env":
            continue
        changes[f"{kind}_provider"] = choice
        if choice == "selfhosted":
            changes[f"{kind}_url"] = (
                getattr(args, f"{kind}_url") or getattr(settings, f"{kind}_url")
            ).rstrip("/")
            changes[f"{kind}_model"] = getattr(args, f"{kind}_model") or getattr(settings, f"{kind}_model")
    if getattr(args, "tts_voice", ""):
        changes["tts_voice"] = args.tts_voice
    settings = replace(settings, **changes)
    settings.validate()
    stt: SpeechToText = (
        SimulatedSTT(args.sim_error_rate)
        if settings.stt_provider == "simulator"
        else build_stt_provider(settings)
    )
    return build_tts_provider(settings), stt


# =========================================================================================== CLI =====
def _cmd_generate(args: argparse.Namespace) -> int:
    rows = generate_set(args.seed, args.per_category)
    out = Path(args.out)
    manifest = write_set(rows, out, seed=args.seed, per_category=args.per_category)
    sys.stdout.write(
        f"{out}: {manifest['rows']} rows {manifest['by_category']}, sha256 {manifest['sha256']}\n"
    )
    return 0


def _cmd_check(args: argparse.Namespace) -> int:
    path = Path(args.file)
    problems = check_set(read_set(path)) + manifest_problems(path)
    for p in problems:
        sys.stdout.write(f"FAIL  {p}\n")
    sys.stdout.write(f"{path}: {len(problems)} problem(s)\n")
    return 1 if problems else 0


def _cmd_run(args: argparse.Namespace) -> int:
    path = Path(args.file)
    rows = read_set(path)
    if args.limit:
        rows = rows[: args.limit]
    tts, stt = _providers(args)
    if not tts.configured or not stt.configured:
        sys.stderr.write(
            "both a TTS and an STT provider are needed (--tts/--stt or OWLETLY_BRAIN_*_PROVIDER)\n"
        )
        return 2

    async def go() -> Report:
        try:
            return await run_eval(
                rows,
                tts,
                stt,
                channel=args.channel,
                label=args.label,
                set_path=path.name,
                set_sha256=sha256_bytes(path.read_bytes()),
                concurrency=args.concurrency,
            )
        finally:
            for p in (tts, stt):
                closer = getattr(p, "aclose", None)
                if closer is not None:
                    await closer()

    report = asyncio.run(go())
    card = report.as_dict(
        keep_text=args.keep_text,
        min_word_accuracy=args.min_word_accuracy,
        min_category=args.min_category_word_accuracy,
    )
    if args.json:
        Path(args.json).parent.mkdir(parents=True, exist_ok=True)
        Path(args.json).write_text(json.dumps(card, ensure_ascii=False, indent=1) + "\n", encoding="utf-8")
    md = markdown(card)
    if args.md:
        Path(args.md).write_text(md, encoding="utf-8")
    sys.stdout.write(md)
    return 0 if card["gates"]["passed"] or not args.fail_on_gates else 1


def reference_of(transcript: dict[str, Any]) -> str:
    """What Owletly said on a recorded call: its turns' text in order (the recorded-call fixture's transcript)."""
    return " ".join(
        t["text"] for t in transcript.get("turns", []) if t.get("speaker") == "owletly" and t.get("text")
    )


def _cmd_transcribe(args: argparse.Namespace) -> int:
    from .config import Settings
    from .providers import build_stt_provider

    stt = SimulatedSTT() if args.stt == "simulator" else build_stt_provider(Settings.from_env())
    if not stt.configured:
        sys.stderr.write("no STT provider (OWLETLY_BRAIN_STT_PROVIDER)\n")
        return 2
    audio = Path(args.audio).read_bytes()
    heard = asyncio.run(stt.transcribe(audio, content_type="audio/wav", language="bn"))
    ref = Path(args.reference)
    reference = (
        reference_of(json.loads(ref.read_text(encoding="utf-8")))
        if ref.suffix == ".json"
        else ref.read_text(encoding="utf-8")
    )
    sc = score(reference, heard.text)
    sys.stdout.write(
        json.dumps(
            {"provider": stt.name, "model": getattr(stt, "model", None), "text": heard.text, **sc.as_dict()},
            ensure_ascii=False,
            indent=1,
        )
        + "\n"
    )
    return 0 if sc.word_accuracy >= args.min_word_accuracy else 1


def _cmd_check_reports(args: argparse.Namespace) -> int:
    problems = check_reports(Path(args.root))
    for p in problems:
        sys.stdout.write(f"FAIL  {p}\n")
    sys.stdout.write(f"{args.root}: {len(problems)} problem(s)\n")
    return 1 if problems else 0


def main(argv: list[str] | None = None) -> int:
    p = argparse.ArgumentParser(
        description="word accuracy of the Bangla speech path (kb/runbooks/voice.md §9)"
    )
    sub = p.add_subparsers(dest="cmd", required=True)
    g = sub.add_parser("generate", help="make the synthetic Bangla set and its manifest")
    g.add_argument("--seed", type=int, default=7)
    g.add_argument("--per-category", type=int, default=DEFAULT_PER_CATEGORY)
    g.add_argument("--out", default=str(DEFAULT_SET))
    c = sub.add_parser("check", help="check a set and its manifest")
    c.add_argument("file", nargs="?", default=str(DEFAULT_SET))
    r = sub.add_parser("run", help="speak, (phone line,) recognise and score every row")
    r.add_argument("file", nargs="?", default=str(DEFAULT_SET))
    for kind in ("tts", "stt"):
        r.add_argument(
            f"--{kind}",
            choices=("env", "selfhosted", "simulator"),
            default="env",
            help=f"env = OWLETLY_BRAIN_{kind.upper()}_PROVIDER and its settings",
        )
        r.add_argument(f"--{kind}-url", default="")
        r.add_argument(f"--{kind}-model", default="")
    r.add_argument("--tts-voice", default="")
    r.add_argument("--channel", choices=("phone", "clean"), default="phone")
    r.add_argument(
        "--sim-error-rate", type=float, default=0.0, help="the STT simulator's word error rate (tests)"
    )
    r.add_argument("--label", default="")
    r.add_argument("--json", default="")
    r.add_argument("--md", default="")
    r.add_argument(
        "--keep-text", action="store_true", help="keep each transcript in the JSON (synthetic data only)"
    )
    r.add_argument("--limit", type=int, default=0)
    r.add_argument("--concurrency", type=int, default=2)
    r.add_argument("--min-word-accuracy", type=float, default=MIN_WORD_ACCURACY)
    r.add_argument("--min-category-word-accuracy", type=float, default=MIN_CATEGORY_WORD_ACCURACY)
    r.add_argument("--fail-on-gates", action="store_true")
    t = sub.add_parser("transcribe", help="recognise one recorded call and score it against its transcript")
    t.add_argument("audio")
    t.add_argument("--reference", required=True, help="the call's transcript.json, or a text file")
    t.add_argument("--stt", choices=("env", "simulator"), default="env")
    t.add_argument("--min-word-accuracy", type=float, default=0.0)
    k = sub.add_parser("check-reports", help="check the committed server runs (speech-evals/)")
    k.add_argument("root", nargs="?", default=str(REPORTS_DIR))
    args = p.parse_args(argv)
    if args.cmd == "run" and not 0.0 <= args.sim_error_rate <= 1.0:
        p.error("--sim-error-rate must be in [0, 1]")
    return {
        "generate": _cmd_generate,
        "check": _cmd_check,
        "run": _cmd_run,
        "transcribe": _cmd_transcribe,
        "check-reports": _cmd_check_reports,
    }[args.cmd](args)


if __name__ == "__main__":
    raise SystemExit(main())
