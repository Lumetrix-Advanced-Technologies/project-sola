# owletly-brain developer tasks. Run from services/brain/.
PY      ?= python3
VENV    ?= .venv
BIN     := $(VENV)/bin
PORT    ?= 8090
IMAGE   ?= owletly-brain:dev

.PHONY: venv lint fmt test eval run docker-build clean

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

run: venv
	OWLETLY_BRAIN_PORT=$(PORT) $(BIN)/python -m owletly_brain

docker-build:
	docker build -t $(IMAGE) .

clean:
	rm -rf $(VENV) .pytest_cache .ruff_cache src/*.egg-info
	find . -name __pycache__ -type d -prune -exec rm -rf {} +
