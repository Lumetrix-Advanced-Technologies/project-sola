"""The speech evaluation set of :mod:`owletly_brain.speech_eval`: the word normalisation and word accuracy, and the
synthetic Bangla set (messages, replies and call scripts read aloud) with its manifest.
"""

from __future__ import annotations

import hashlib
import json
import random
import re
import unicodedata
from collections import Counter
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from . import __version__
from .normalize import bn_digits_to_ascii
from .numerals import bengali_words
from .providers.tts import spoken_text
from .voice import build_call_script

CATEGORIES = ("message", "reply", "script")


DEFAULT_PER_CATEGORY = 60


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
    from .synth_world import CATALOGUE

    for product in CATALOGUE:
        text = text.replace(product.en, product.bn)
    return re.sub(r"[ \t]{2,}", " ", _CODE_RE.sub("", text)).strip()


def _key(text: str) -> str:
    return " ".join(speech_words(text))


def generate_set(seed: int = 7, per_category: int = DEFAULT_PER_CATEGORY) -> list[dict[str, Any]]:
    """``per_category`` rows of each kind (fewer when synth has no more distinct ones), deterministic for ``seed``."""
    from . import synth, synth_world  # lazy: the generator is only needed here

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
        w = synth_world._draw_world(rng)
        shop = rng.choice(synth_world.SHOPS)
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
