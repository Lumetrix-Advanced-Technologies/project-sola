"""The supply-chain pins of the brain image (beta E14, kb/runbooks/deploy.md §2 and §8).

requirements.lock is what the image installs: every runtime dependency of pyproject.toml (with the ``llm`` extra the
image carries) and the build back end are in it, each with at least one ``--hash=sha256:``; the Dockerfile installs
only from it with ``--require-hashes`` and builds the project without resolving anything; its base image is pinned by
digest. Whether the lock is *current* (pip-compile would write the same file) needs the network: ``make lock-check``
in CI.
"""

from __future__ import annotations

import re
import tomllib
from pathlib import Path

BRAIN = Path(__file__).resolve().parents[1]
LOCK = BRAIN / "requirements.lock"
DOCKERFILE = BRAIN / "Dockerfile"
PYPROJECT = BRAIN / "pyproject.toml"


def _name(requirement: str) -> str:
    return re.split(r"[\[<>=!~; ]", requirement, maxsplit=1)[0].lower().replace("_", "-")


def _locked() -> dict[str, list[str]]:
    """package -> hashes, from the lock's ``name==version \\`` / ``--hash=sha256:…`` blocks."""
    locked: dict[str, list[str]] = {}
    current = None
    for line in LOCK.read_text().splitlines():
        if line.startswith("#") or not line.strip():
            continue
        m = re.match(r"^([A-Za-z0-9][A-Za-z0-9._-]*)==", line)
        if m:
            current = m.group(1).lower().replace("_", "-")
            locked[current] = []
        for h in re.findall(r"--hash=sha256:([0-9a-f]{64})", line):
            assert current is not None, line
            locked[current].append(h)
    return locked


def test_every_dependency_is_in_the_lock_with_hashes():
    project = tomllib.loads(PYPROJECT.read_text())
    wanted = {_name(d) for d in project["project"]["dependencies"]}
    wanted |= {_name(d) for d in project["project"]["optional-dependencies"]["llm"]}
    wanted |= {_name(d) for d in project["build-system"]["requires"]}
    locked = _locked()
    missing = sorted(wanted - set(locked))
    assert not missing, f"not in requirements.lock: {missing} (make lock)"
    unhashed = sorted(name for name, hashes in locked.items() if not hashes)
    assert not unhashed, f"locked without a hash: {unhashed}"
    # the heavy extra stays out of the image on purpose
    assert "sentence-transformers" not in locked and "torch" not in locked


def test_dockerfile_installs_only_the_lock_and_pins_its_base_image():
    text = DOCKERFILE.read_text()
    assert "COPY requirements.lock" in text
    assert re.search(r"pip install --require-hashes --no-deps -r requirements\.lock", text)
    # the project itself: no resolution, no index, the locked build back end
    assert re.search(r"pip install --no-deps --no-build-isolation --no-index \.", text)
    assert not re.search(r"pip install\s+(\"?\.\[|-e\b)", text), (
        "an extras install would resolve outside the lock"
    )
    base = re.search(r"^ARG PYTHON_IMAGE=(\S+)$", text, re.M)
    assert base, "the base image is one ARG, pinned"
    assert re.fullmatch(r"python:3\.12\.\d+-slim@sha256:[0-9a-f]{64}", base.group(1)), base.group(1)
    assert text.count("FROM ${PYTHON_IMAGE}") == 2, "both stages use the pinned base image"
