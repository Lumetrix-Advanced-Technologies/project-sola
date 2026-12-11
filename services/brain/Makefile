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

.PHONY: venv lint fmt test eval scorecard fake-llm run docker-build clean

venv: $(BIN)/owletly-brain

$(BIN)/owletly-brain: pyproject.toml
	$(PY) -m venv $(VENV)
	$(BIN)/pip install -q --upgrade pip
	$(BIN)/pip install -q -e '.[dev]'
	@touch $@

lint: venv
	$(BIN)/ruff check .
	$(BIN)/ruff format --check .

fmt: venv
	$(BIN)/ruff format .
	$(BIN)/ruff check --fix .

test: lint
	$(BIN)/python -m pytest

eval: venv
	$(BIN)/python -m owletly_brain.evaluation tests/data/*_utterances.jsonl

# Provider scorecard (kb/runbooks/ai-models.md §4): BACKEND=rules|chain|selfhosted|gemini|groq|openrouter|deepseek|anthropic
# A model file in the profile-limited llama.cpp container: ../../deploy/ai/eval-model.sh <profile> <file.gguf> [label]
scorecard: venv
	mkdir -p out
	$(BIN)/python -m owletly_brain.scorecard --backend $(BACKEND) --label $(LABEL) --json out/$(LABEL).json --md out/$(LABEL).md $(SCORECARD_ARGS)

# Fake OpenAI-compatible LLM on :8091 (tests and dry runs; never in prod)
fake-llm: venv
	$(BIN)/python -m owletly_brain.fakellm --port 8091

run: venv
	OWLETLY_BRAIN_PORT=$(PORT) $(BIN)/python -m owletly_brain

docker-build:
	docker build -t $(IMAGE) .

clean:
	rm -rf $(VENV) .pytest_cache .ruff_cache src/*.egg-info out
	find . -name __pycache__ -type d -prune -exec rm -rf {} +
