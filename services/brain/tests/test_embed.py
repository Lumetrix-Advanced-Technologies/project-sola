"""Deterministic 384-dim hashing embeddings: shape, determinism, normalisation, similarity sanity."""

from __future__ import annotations

import math
import subprocess
import sys

import pytest

from owletly_brain.config import Settings
from owletly_brain.embed import DIM, HASH_MODEL_ID, HashingEmbedder, build_embedder, cosine, hash_embed


def test_dimension_and_unit_norm() -> None:
    for text in ("ei dress ta koto taka?", "এই ড্রেসটার দাম কত?", "How much?", "", "😍", "#A12"):
        v = hash_embed(text)
        assert len(v) == DIM == 384
        assert math.isclose(math.sqrt(sum(x * x for x in v)), 1.0, rel_tol=1e-9), text
        assert all(math.isfinite(x) for x in v)


def test_deterministic_within_and_across_processes() -> None:
    text = "apu lal kurti ta XL e ache?"
    assert hash_embed(text) == hash_embed(text)
    # Python's str hash is salted per process; the embedding must not depend on it.
    code = f"from owletly_brain.embed import hash_embed; print(repr(hash_embed({text!r})[:8]))"
    outs = {
        subprocess.run(
            [sys.executable, "-c", code],
            capture_output=True,
            text=True,
            check=True,
            env={"PYTHONHASHSEED": seed},
        ).stdout
        for seed in ("1", "2")
    }
    assert len(outs) == 1
    assert outs.pop().strip() == repr(hash_embed(text)[:8])


def test_normalisation_invariance() -> None:
    a = hash_embed("ei dress ta koto taka?")
    assert cosine(a, hash_embed("  EI DRESS TA KOTO TAKA???  😍")) > 0.95
    # Bangla digits and ASCII digits embed alike
    assert cosine(hash_embed("কোড ৪৫"), hash_embed("কোড 45")) > 0.99


def test_same_meaning_bn_vs_banglish_beats_unrelated() -> None:
    bn = hash_embed("এই ড্রেসটার দাম কত?")
    banglish = hash_embed("ei dress tar dam koto?")
    unrelated = hash_embed("amar order cancel kore den")
    assert cosine(bn, banglish) > cosine(bn, unrelated) + 0.1
    assert cosine(banglish, hash_embed("ei dress ta koto taka")) > cosine(banglish, unrelated)


@pytest.mark.parametrize(
    ("query", "match", "other"),
    [
        ("lal saree", "লাল শাড়ি", "kalo jeans"),
        ("delivery charge koto", "ডেলিভারি চার্জ কত", "size chart ta den"),
        ("cotton kurti XL", "Cotton Kurti (XL size)", "leather wallet"),
    ],
)
def test_product_retrieval_sanity(query: str, match: str, other: str) -> None:
    q = hash_embed(query)
    assert cosine(q, hash_embed(match)) > cosine(q, hash_embed(other))


def test_embedder_interface_and_selection() -> None:
    e = HashingEmbedder()
    vecs = e.embed(["a", "b"], input_type="passage")
    assert len(vecs) == 2 and all(len(v) == DIM for v in vecs)
    assert (e.name, e.model, e.dim) == ("hash", HASH_MODEL_ID, DIM)
    assert isinstance(build_embedder(Settings()), HashingEmbedder)


def test_auto_falls_back_to_hashing_when_e5_unavailable(monkeypatch: pytest.MonkeyPatch) -> None:
    import owletly_brain.embed as embed_mod

    def boom(_name: str) -> None:
        raise OSError("model download blocked")

    monkeypatch.setattr(embed_mod, "E5Embedder", boom)
    assert isinstance(build_embedder(Settings(embed_provider="auto")), HashingEmbedder)
    with pytest.raises(OSError):
        build_embedder(Settings(embed_provider="e5"))
