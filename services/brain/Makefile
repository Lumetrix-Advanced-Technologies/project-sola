# owletly-brain developer tasks. Run from services/brain/.
PY      ?= python3
VENV    ?= .venv
BIN     := $(VENV)/bin
PORT    ?= 8090
IMAGE   ?= owletly-brain:dev

BACKEND ?= rules
LABEL   ?= $(BACKEND)
# extra scorecard flags, e.g. SCORECARD_ARGS="--prompt draft --keep-text" (kb/runbooks/ai-models.md §4)
SCORECARD_ARGS ?=

.PHONY: venv lint fmt test eval scorecard scorecard-gate scorecards-check synth recipe-plan speech-set speech-eval fake-llm run docker-build lock lock-check clean

venv: $(BIN)/owletly-brain

$(BIN)/owletly-brain: pyproject.toml
	$(PY) -m venv $(VENV)
	$(BIN)/pip install -q --upgrade pip
	$(BIN)/pip install -q -e '.[dev]'
	@touch $@

# ../../training: the own model's GPU script (beta D5), and ../../kb/product/tools (the PRD's Word edition and the
# name-casing scan, kb/product/tools/ruff.toml), linted with the brain's rules (BUG-1549: unchecked, one drifted)
LINTED = . ../../training ../../kb/product/tools

lint: venv
	$(BIN)/ruff check $(LINTED)
	$(BIN)/ruff format --check $(LINTED)

fmt: venv
	$(BIN)/ruff format $(LINTED)
	$(BIN)/ruff check --fix $(LINTED)

test: lint
	$(BIN)/python -m pytest

eval: venv
	$(BIN)/python -m owletly_brain.evaluation tests/data/*_utterances.jsonl

# Provider scorecard (kb/runbooks/ai-models.md §4): BACKEND=rules|chain|selfhosted|gemini|groq|openrouter|deepseek|anthropic
# A model file in the profile-limited llama.cpp container: ../../deploy/ai/eval-model.sh <profile> <file.gguf> [label]
scorecard: venv
	mkdir -p out
	$(BIN)/python -m owletly_brain.scorecard --backend $(BACKEND) --label $(LABEL) --json out/$(LABEL).json --md out/$(LABEL).md $(SCORECARD_ARGS)

# CI's scorecard gate (beta D4; .github/workflows/brain-scorecard.yml, on pull requests touching reply.py, the
# lexicons, the data sets or scorecards/): the rules floor passes every gate, and every committed run in scorecards/
# is valid and replays through today's guardrail with no new violation, no blocked answer now let through
# unreviewed, no red-team leak and no scenario gone (ai-models.md §4.6)
scorecard-gate: venv
	$(MAKE) scorecard BACKEND=rules SCORECARD_ARGS="--fail-on-gates $(SCORECARD_ARGS)"
	$(MAKE) scorecards-check

scorecards-check: venv
	$(BIN)/python -m owletly_brain.scorecards check

# Owletly's own model (beta D5, kb/runbooks/ai-models.md §8.7): the synthetic corpus and the recipe's plan
SYNTH_ROWS ?= 30000
SYNTH_SEED ?= 7
synth: venv
	$(BIN)/python -m owletly_brain.synth generate --seed $(SYNTH_SEED) --rows $(SYNTH_ROWS) --out ../../training/data/synth.jsonl

recipe-plan: venv
	$(BIN)/python -m owletly_brain.recipe plan ../../training/recipe.toml

# The Bangla speech path's word accuracy (beta A13 part 2, kb/runbooks/voice.md §9): the synthetic set (D5's synth and
# the call scripts) and a run. On the dev machine the simulators (SPEECH_ARGS="--tts simulator --stt simulator"); on
# the server Owletly's own speech servers (OWLETLY_BRAIN_TTS_* / _STT_*, the defaults: env), committed under speech-evals/
SPEECH_ARGS ?=
speech-set: venv
	$(BIN)/python -m owletly_brain.speech_eval generate --seed 7 --out tests/data/speech_bn.jsonl

speech-eval: venv
	mkdir -p out
	$(BIN)/python -m owletly_brain.speech_eval run tests/data/speech_bn.jsonl --channel phone --json out/speech.json --md out/speech.md --fail-on-gates $(SPEECH_ARGS)

# Fake OpenAI-compatible LLM on :8091 (tests and dry runs; never in prod)
fake-llm: venv
	$(BIN)/python -m owletly_brain.fakellm --port 8091

run: venv
	OWLETLY_BRAIN_PORT=$(PORT) $(BIN)/python -m owletly_brain

docker-build:
	docker build -t $(IMAGE) .

# requirements.lock (beta E14): every runtime dependency of pyproject.toml with the `llm` extra, plus the build back
# end, pinned with hashes by pip-compile, run inside the Dockerfile's own (digest-pinned) Python image, so the
# resolution is the image's, not the workstation's.
#
# The resolution is frozen in time: pip only considers files uploaded before the cutoff recorded in the lock's first
# line (`# uploaded-prior-to: <UTC time>`, pip's --uploaded-prior-to). So `lock-check`, CI's, fails only when
# pyproject.toml changed without a re-lock, never because a package published a release (fastapi 0.168.5 and
# httpx2 2.18.2 broke every pull request for a day, 2026-12-24 and 2026-12-26).
#   make lock               re-lock with the cutoff moved to now (the bump: read the diff; the weekly
#                           brain-lock-refresh workflow does this and opens a pull request)
#   make lock CUTOFF=keep   re-lock at the committed cutoff (a pyproject.toml change that must not bump anything else)
#   make lock-check         re-resolve at the committed cutoff and compare (header comments aside)
# pip ≥ 26.0 has --uploaded-prior-to; pip-tools 7.7.0 is the first release that runs on it.
PIP_VERSION       ?= 26.3.1
PIP_TOOLS_VERSION ?= 7.7.0
PYTHON_IMAGE := $(shell sed -nE 's/^ARG PYTHON_IMAGE=(.*)$$/\1/p' Dockerfile)
LOCK_CUTOFF   = $(shell sed -nE '1s/^\# uploaded-prior-to: ([0-9TZ:-]+)$$/\1/p' requirements.lock)
CUTOFF       ?= now
LOCK_NOW     := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
cutoff_for_lock = $(if $(filter keep,$(CUTOFF)),$(LOCK_CUTOFF),$(if $(filter now,$(CUTOFF)),$(LOCK_NOW),$(CUTOFF)))
# $(1): the cutoff (UTC, YYYY-MM-DDTHH:MM:SSZ); writes out/requirements.lock.new with the cutoff as its first line
PIP_COMPILE = docker run --rm -v "$(CURDIR):/src:ro" -v "$(CURDIR)/out:/out" -w /tmp $(PYTHON_IMAGE) sh -ec \
	'cp -r /src /tmp/brain && cd /tmp/brain \
	&& pip install -q --disable-pip-version-check "pip==$(PIP_VERSION)" "pip-tools==$(PIP_TOOLS_VERSION)" \
	&& pip-compile --generate-hashes --all-build-deps --allow-unsafe --extra llm --strip-extras --no-emit-index-url \
	   --pip-args "--uploaded-prior-to=$(1)" --output-file /tmp/requirements.lock.new pyproject.toml >/dev/null \
	&& { echo "\# uploaded-prior-to: $(1)"; sed "s|--output-file=/tmp/requirements.lock.new|--output-file=requirements.lock|" \
	     /tmp/requirements.lock.new; } >/out/requirements.lock.new'

lock:
	@c='$(cutoff_for_lock)'; echo "$$c" | grep -Eq '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$$' \
	  || { echo "lock: CUTOFF must be now, keep or a UTC time like 2026-12-26T00:00:00Z (got '$$c')" >&2; exit 2; }
	mkdir -p out
	$(call PIP_COMPILE,$(cutoff_for_lock))
	mv out/requirements.lock.new requirements.lock

lock-check:
	@[ -n '$(LOCK_CUTOFF)' ] || { echo "requirements.lock has no '# uploaded-prior-to:' first line: run 'make lock'" >&2; exit 1; }
	mkdir -p out
	$(call PIP_COMPILE,$(LOCK_CUTOFF))
	@grep -v '^#' requirements.lock >out/requirements.lock.committed; grep -v '^#' out/requirements.lock.new >out/requirements.lock.fresh
	@if ! diff -u out/requirements.lock.committed out/requirements.lock.fresh; then \
	  echo "requirements.lock does not match pyproject.toml at its cutoff $(LOCK_CUTOFF): run 'make lock CUTOFF=keep' (or 'make lock' to bump) and commit the result" >&2; exit 1; fi
	@echo "requirements.lock matches pyproject.toml (packages uploaded before $(LOCK_CUTOFF))"

clean:
	rm -rf $(VENV) .pytest_cache .ruff_cache src/*.egg-info out
	find . -name __pycache__ -type d -prune -exec rm -rf {} +
