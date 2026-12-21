"""Text embeddings for RAG / product matching (``POST /v1/embed``) — always 384-dim (pgvector column size).

Two providers behind one interface:

* :class:`HashingEmbedder` (default, offline, deterministic) — feature hashing of
  - word unigrams of the normalised text (weight 1.0),
  - normalised character 3–5-grams (weight 0.5),
  - a *cross-script phonetic channel*: every token is mapped to a folded Latin key (Bengali script
    is transliterated, Banglish/English is phonetically folded: sh→s, bh→b, ee→i, double letters…)
    and its character 3–5-grams are hashed too (weight 0.7). This is what makes
    "লাল শাড়ি" and "lal shari" land near each other — the two scripts share no characters.
  Counts are sub-linear (1 + ln tf), each feature gets a ±1 sign from the hash (reduces collision
  bias), and the vector is L2-normalised. Stable across processes and machines (BLAKE2b, not
  Python's salted ``hash``).
* :class:`E5Embedder` (opt-in) — ``intfloat/multilingual-e5-small`` via sentence-transformers,
  also 384-dim. Selected with ``OWLETLY_BRAIN_EMBED_PROVIDER=e5`` (or ``auto`` = use it if installed).

Vectors from different providers are **not** comparable: the response carries ``model`` so callers
store it next to each vector and re-embed on a model change.
"""

from __future__ import annotations

import hashlib
import logging
import math
import re
import unicodedata
from collections import Counter
from typing import Protocol, runtime_checkable

from .config import Settings
from .normalize import normalize

log = logging.getLogger("owletly_brain.embed")

DIM = 384
HASH_MODEL_ID = "owletly-hash-384-v1"

# ------------------------------------------------------------------ Bengali → Latin (phonetic) --
_BN_INDEPENDENT_VOWELS = {
    "অ": "o",
    "আ": "a",
    "ই": "i",
    "ঈ": "i",
    "উ": "u",
    "ঊ": "u",
    "ঋ": "ri",
    "এ": "e",
    "ঐ": "oi",
    "ও": "o",
    "ঔ": "ou",
}
_BN_VOWEL_SIGNS = {
    "া": "a",
    "ি": "i",
    "ী": "i",
    "ু": "u",
    "ূ": "u",
    "ৃ": "ri",
    "ে": "e",
    "ৈ": "oi",
    "ো": "o",
    "ৌ": "ou",
}
_BN_CONSONANTS = {
    "ক": "k",
    "খ": "kh",
    "গ": "g",
    "ঘ": "gh",
    "ঙ": "ng",
    "চ": "ch",
    "ছ": "ch",
    "জ": "j",
    "ঝ": "jh",
    "ঞ": "n",
    "ট": "t",
    "ঠ": "th",
    "ড": "d",
    "ঢ": "dh",
    "ণ": "n",
    "ত": "t",
    "থ": "th",
    "দ": "d",
    "ধ": "dh",
    "ন": "n",
    "প": "p",
    "ফ": "f",
    "ব": "b",
    "ভ": "bh",
    "ম": "m",
    "য": "j",
    "র": "r",
    "ল": "l",
    "শ": "sh",
    "ষ": "sh",
    "স": "s",
    "হ": "h",
    "\u09dc": "r",
    "\u09dd": "rh",
    "\u09df": "y",
    "ৎ": "t",
}
_BN_SIGNS = {"ং": "ng", "ঃ": "h", "ঁ": "", "\u09bc": ""}
_HASANTA = "্"
# NFC decomposes ড় ঢ় য় into base + nukta (U+09BC); recompose to single keys first.
_NUKTA_FORMS = {"\u09a1\u09bc": "\u09dc", "\u09a2\u09bc": "\u09dd", "\u09af\u09bc": "\u09df"}  # ড় ঢ় য়


def transliterate_bn(word: str) -> str:
    """Rough phonetic romanisation of one Bengali word (inherent ``o`` between consonants)."""
    for decomposed, composed in _NUKTA_FORMS.items():
        word = word.replace(decomposed, composed)
    out: list[str] = []
    chars = list(word)
    for i, ch in enumerate(chars):
        nxt = chars[i + 1] if i + 1 < len(chars) else ""
        if ch in _BN_CONSONANTS:
            out.append(_BN_CONSONANTS[ch])
            # inherent vowel only between consonants (not before a vowel sign / hasanta / word end)
            if nxt in _BN_CONSONANTS:
                out.append("o")
        elif ch in _BN_VOWEL_SIGNS:
            out.append(_BN_VOWEL_SIGNS[ch])
        elif ch in _BN_INDEPENDENT_VOWELS:
            out.append(_BN_INDEPENDENT_VOWELS[ch])
        elif ch in _BN_SIGNS:
            out.append(_BN_SIGNS[ch])
        elif ch == _HASANTA:
            continue
        elif ch.isascii():
            out.append(ch)
    return "".join(out)


_FOLDS = (
    ("sh", "s"),
    ("ch", "c"),
    ("bh", "b"),
    ("dh", "d"),
    ("th", "t"),
    ("kh", "k"),
    ("gh", "g"),
    ("ph", "f"),
    ("jh", "j"),
    ("ee", "i"),
    ("oo", "u"),
    ("ou", "o"),
    ("w", "o"),
    ("v", "b"),
    ("z", "j"),
    ("q", "k"),
    ("x", "ks"),
    ("y", "i"),
)
_DOUBLE_RE = re.compile(r"(.)\1+")


def phonetic_key(token: str) -> str:
    """Fold a Latin (or transliterated Bengali) token to a spelling-insensitive key."""
    t = token.lower()
    for a, b in _FOLDS:
        t = t.replace(a, b)
    t = _DOUBLE_RE.sub(r"\1", t)
    if len(t) > 3 and t.endswith(("a", "o")):
        t = t[:-1]  # final schwa: "koto"/"kot", "taka"/"tak", "shari"/"sari"
    return t


_BN_CHAR_RE = re.compile(r"[ঀ-৿]")
_WORD_RE = re.compile(r"[a-z0-9ঀ-৿#']+")


def _features(text: str) -> Counter[str]:
    norm = normalize(text).normalized
    feats: Counter[str] = Counter()
    words = _WORD_RE.findall(norm)
    if not words:
        feats["w:<empty>"] += 1
        return feats
    for w in words:
        feats[f"w:{w}"] += 1
    padded = f" {norm} "
    for n in (3, 4, 5):
        for i in range(len(padded) - n + 1):
            gram = padded[i : i + n]
            if gram.strip():
                feats[f"c{n}:{gram}"] += 1
    for w in words:
        latin = transliterate_bn(w) if _BN_CHAR_RE.search(w) else w
        key = phonetic_key(unicodedata.normalize("NFKD", latin))
        if not key:
            continue
        feats[f"p:{key}"] += 1
        pk = f"<{key}>"
        for n in (3, 4, 5):
            for i in range(len(pk) - n + 1):
                feats[f"q{n}:{pk[i : i + n]}"] += 1
    return feats


_CHANNEL_WEIGHT = {"w": 1.0, "c": 0.5, "p": 1.0, "q": 0.7}


def _bucket(feature: str) -> tuple[int, float]:
    digest = hashlib.blake2b(feature.encode("utf-8"), digest_size=8).digest()
    value = int.from_bytes(digest, "little")
    return value % DIM, (1.0 if (value >> 63) & 1 else -1.0)


def hash_embed(text: str) -> list[float]:
    vec = [0.0] * DIM
    for feat, tf in _features(text).items():
        idx, sign = _bucket(feat)
        vec[idx] += sign * _CHANNEL_WEIGHT[feat[0]] * (1.0 + math.log(tf))
    norm = math.sqrt(sum(v * v for v in vec))
    if norm == 0.0:  # pathological full cancellation; fall back to a fixed unit vector
        idx, sign = _bucket("w:<empty>")
        vec[idx] = sign
        return vec
    return [v / norm for v in vec]


def cosine(a: list[float], b: list[float]) -> float:
    return sum(x * y for x, y in zip(a, b, strict=True))


# ------------------------------------------------------------------------------ providers -------
@runtime_checkable
class Embedder(Protocol):
    name: str
    model: str
    dim: int

    def embed(self, texts: list[str], *, input_type: str = "query") -> list[list[float]]: ...


class HashingEmbedder:
    name = "hash"
    model = HASH_MODEL_ID
    dim = DIM

    def embed(self, texts: list[str], *, input_type: str = "query") -> list[list[float]]:
        return [hash_embed(t) for t in texts]


class E5Embedder:
    """``intfloat/multilingual-e5-small`` (384-dim). Requires ``pip install 'owletly-brain[e5]'``."""

    name = "e5"
    dim = DIM

    def __init__(self, model_name: str) -> None:
        from sentence_transformers import SentenceTransformer  # heavy optional dependency

        self.model = model_name
        self._model = SentenceTransformer(model_name)
        got = self._model.get_sentence_embedding_dimension()
        if got != DIM:
            raise ValueError(f"{model_name} produces {got}-dim vectors; owletly-brain requires {DIM}")

    def embed(self, texts: list[str], *, input_type: str = "query") -> list[list[float]]:
        prefix = "passage: " if input_type == "passage" else "query: "  # e5 convention
        vectors = self._model.encode([prefix + t for t in texts], normalize_embeddings=True)
        return [[float(x) for x in v] for v in vectors]


def build_embedder(settings: Settings) -> Embedder:
    if settings.embed_provider == "hash":
        return HashingEmbedder()
    try:
        return E5Embedder(settings.embed_model)
    except Exception as exc:  # ImportError (extra not installed) or OSError (model not downloadable offline)
        if settings.embed_provider == "e5":
            raise
        log.warning(
            "e5 embedder unavailable (%s); OWLETLY_BRAIN_EMBED_PROVIDER=auto falls back to hashing",
            type(exc).__name__,
        )
        return HashingEmbedder()
