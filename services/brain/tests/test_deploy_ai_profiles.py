"""deploy/ai: every server profile can hold its model (kb/runbooks/ai-models.md §7.1, scorecard 2026-12-11).

BUG (2026-12-11): compose.ai.yml left llama.cpp's host-RAM prompt cache at its default of 8 GiB, so on the vps-8gb
profile Qwen3.5-2B grew to 2,530 of its 2,560 MB and the kernel had to evict the memory-mapped weights. The cache is now
capped per profile, and each profile must fit its model file, the cache and the KV/compute headroom in its limit.
"""

from __future__ import annotations

import re
from pathlib import Path

import pytest

AI = Path(__file__).resolve().parents[3] / "deploy" / "ai"
PROFILES = sorted((AI / "profiles").glob("*.env"))
HEADROOM_MIB = 512  # KV cache of a few thousand tokens and the compute buffers of a 1-4 B model on CPU


def _env(path: Path) -> dict[str, str]:
    out: dict[str, str] = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if line and not line.startswith("#"):
            key, _, value = line.partition("=")
            out[key] = value
    return out


def _catalog() -> dict[str, int]:
    """fetch-model.sh's pinned catalog: file name → bytes."""
    text = (AI / "fetch-model.sh").read_text(encoding="utf-8")
    block = text.split("CATALOG=$(cat <<'EOF'", 1)[1].split("EOF", 1)[0]
    out = {}
    for line in block.strip().splitlines():
        _name, _repo, _rev, file, size, _sha, _licence = line.split("|")
        out[file] = int(size)
    return out


def _mib(value: str) -> int:
    m = re.fullmatch(r"(\d+)([mg])", value.strip().lower())
    assert m, value
    return int(m.group(1)) * (1024 if m.group(2) == "g" else 1)


def test_there_are_profiles() -> None:
    assert {p.stem for p in PROFILES} >= {"vps-4gb", "vps-8gb", "vps-16gb"}


@pytest.mark.parametrize("profile", PROFILES, ids=lambda p: p.stem)
def test_each_profile_fits_its_model_the_cache_and_the_kv(profile: Path) -> None:
    env = _env(profile)
    catalog = _catalog()
    model = env["OWLETLY_LLM_MODEL_FILE"]
    assert model in catalog, f"{model} is not a pinned download in fetch-model.sh"
    model_mib = catalog[model] // 1_048_576
    cache_mib = int(env["OWLETLY_LLM_CACHE_RAM_MB"])
    limit = _mib(env["OWLETLY_LLM_MEMORY"])
    assert 0 < cache_mib <= 512, "the host-RAM prompt cache must be capped (llama.cpp's default is 8 GiB)"
    assert model_mib + cache_mib + HEADROOM_MIB <= limit, (model, model_mib, cache_mib, limit)
    assert _mib(env["OWLETLY_LLM_MEMORY_RESERVED"]) <= limit
    assert int(env["OWLETLY_LLM_CTX"]) // int(env["OWLETLY_LLM_PARALLEL"]) >= 3072, (
        "a reply prompt needs >= 3k a slot"
    )
    assert 1 <= int(env["OWLETLY_LLM_CTX_CHECKPOINTS"]) <= 8
    assert float(env["OWLETLY_LLM_CPUS"]) >= int(env["OWLETLY_LLM_THREADS"]) - 0.5


def test_compose_caps_the_prompt_cache_and_checkpoints() -> None:
    text = (AI / "compose.ai.yml").read_text(encoding="utf-8")
    assert "LLAMA_ARG_CACHE_RAM: ${OWLETLY_LLM_CACHE_RAM_MB:-" in text
    assert "LLAMA_ARG_CTX_CHECKPOINTS: ${OWLETLY_LLM_CTX_CHECKPOINTS:-" in text
    assert 'LLAMA_ARG_REASONING: "off"' in text


def test_the_upgrade_profile_carries_the_scorecards_choice() -> None:
    """D-1125 (2026-12-11): Gemma 4 E2B on the VPS-4 profile; the small server runs without a model by default."""
    assert _env(AI / "profiles" / "vps-16gb.env")["OWLETLY_LLM_MODEL_FILE"] == "gemma-4-E2B-it-Q4_0.gguf"
    assert "DEFAULT: NO MODEL" in (AI / "profiles" / "vps-8gb.env").read_text(encoding="utf-8")


def test_eval_script_is_executable_and_never_publishes_beyond_loopback() -> None:
    script = AI / "eval-model.sh"
    assert script.stat().st_mode & 0o111
    text = script.read_text(encoding="utf-8")
    assert "127.0.0.1:${port}:8080" in text and "trap " in text and "down --remove-orphans" in text
