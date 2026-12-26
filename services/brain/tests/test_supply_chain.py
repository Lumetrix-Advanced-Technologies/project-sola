"""The supply-chain pins of the brain image (beta E14, kb/runbooks/deploy.md §2 and §8).

requirements.lock is what the image installs: every runtime dependency of pyproject.toml (with the ``llm`` extra the
image carries) and the build back end are in it, each with at least one ``--hash=sha256:``; the Dockerfile installs
only from it with ``--require-hashes`` and builds the project without resolving anything; its base image is pinned by
digest. Whether the lock is *current* (pip-compile would write the same file) needs the network: ``make lock-check``
in CI. That check resolves at the cutoff the lock records on its first line (pip's ``--uploaded-prior-to``), so a
package's new release never fails it; the weekly brain-lock-refresh workflow moves the cutoff and opens a pull request.
"""

from __future__ import annotations

import re
import tomllib
from datetime import UTC, datetime
from pathlib import Path

BRAIN = Path(__file__).resolve().parents[1]
LOCK = BRAIN / "requirements.lock"
DOCKERFILE = BRAIN / "Dockerfile"
PYPROJECT = BRAIN / "pyproject.toml"
MAKEFILE = BRAIN / "Makefile"
REFRESH = BRAIN.parents[1] / ".github" / "workflows" / "brain-lock-refresh.yml"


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


def test_the_lock_records_the_cutoff_it_was_resolved_at():
    first = LOCK.read_text(encoding="utf-8").splitlines()[0]
    m = re.fullmatch(r"# uploaded-prior-to: (\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z)", first)
    assert m, f"the lock's first line is not its cutoff: {first!r} (make lock)"
    cutoff = datetime.strptime(m.group(1), "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=UTC)
    assert cutoff <= datetime.now(UTC), f"a cutoff in the future ({m.group(1)}) would let new releases in"


def test_lock_check_resolves_at_the_recorded_cutoff_not_today():
    text = MAKEFILE.read_text(encoding="utf-8")
    assert '--pip-args "--uploaded-prior-to=$(1)"' in text, "pip-compile is not frozen at a cutoff"
    check = text[text.index("lock-check:") :]
    check = check[: check.index("\n\n")]
    assert "$(call PIP_COMPILE,$(LOCK_CUTOFF))" in check, "lock-check must resolve at the committed cutoff"
    assert "LOCK_NOW" not in check and "cutoff_for_lock" not in check, "lock-check must never move the cutoff"
    pip = re.search(r"^PIP_VERSION\s*\?=\s*(\d+)\.", text, re.M)
    assert pip and int(pip.group(1)) >= 26, "pip < 26 has no --uploaded-prior-to"


def test_a_weekly_job_moves_the_cutoff_and_opens_a_pull_request():
    text = REFRESH.read_text(encoding="utf-8")
    assert re.search(r"schedule:\s*\n\s*- cron:", text), "the refresh is not scheduled"
    assert "run: make lock\n" in text, "the refresh does not re-lock at a new cutoff"
    assert "--require-hashes -r requirements.lock" in text, "the refresh does not test the new lock"
    assert "gh pr create --base dev" in text
