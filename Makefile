# Owletly monorepo developer tasks. `make help` lists targets.
#
# Go service lives in services/core; the Python AI service in services/brain;
# frontends are npm workspaces (apps/*, packages/*).
# Loads .env if present (copy .env.example), so `make run` uses NATS + Redis.

SHELL := /bin/bash
.DEFAULT_GOAL := help

-include .env
export

CORE      := services/core
BRAIN     := services/brain
GO        ?= go
GOTEST_P  ?= 2
DEV_DB    ?= postgres://owletly:owletly@localhost:55432/owletly?sslmode=disable
TEST_DB   ?= postgres://owletly:owletly@localhost:55432/postgres?sslmode=disable
TEST_NATS ?= nats://localhost:54222
NPM       ?= npm

.PHONY: help up down ps logs psql migrate migrate-status migrate-verify seed run run-api run-worker modules \
        test test-unit test-integration vet fmt tidy build \
        brain-venv brain-run brain-test brain-lint \
        web-install web-dev-console web-dev-ops web-dev-checkout web-build web-typecheck web-test web-lint

help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"; printf "Owletly make targets:\n"} /^[a-zA-Z0-9_-]+:.*##/ { printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

# --- infrastructure -----------------------------------------------------------------
up: ## Start postgres (55432), redis (56379), nats (54222/58222)
	docker compose up -d --wait

down: ## Stop infra (keeps volumes)
	docker compose down

ps: ## Show infra containers
	docker compose ps

logs: ## Tail infra logs
	docker compose logs -f --tail=100

psql: ## Open psql on the dev database
	docker compose exec postgres psql -U owletly -d owletly

# --- owletly-core (Go) -------------------------------------------------------------------
migrate: ## Apply pending migrations (platform, then modules in dependency order)
	cd $(CORE) && OWLETLY_DATABASE_URL=$${OWLETLY_DATABASE_URL:-$(DEV_DB)} $(GO) run ./cmd/owletly migrate up

migrate-status: ## Show migration state
	cd $(CORE) && OWLETLY_DATABASE_URL=$${OWLETLY_DATABASE_URL:-$(DEV_DB)} $(GO) run ./cmd/owletly migrate status

migrate-verify: ## Fail when an applied migration changed on disk or is missing (checksum drift, BUG-0094)
	cd $(CORE) && OWLETLY_DATABASE_URL=$${OWLETLY_DATABASE_URL:-$(DEV_DB)} $(GO) run ./cmd/owletly migrate verify

seed: ## Load idempotent demo data (tenant dhaka-threads; DEV ONLY passwords)
	cd $(CORE) && OWLETLY_DATABASE_URL=$${OWLETLY_DATABASE_URL:-$(DEV_DB)} $(GO) run ./cmd/owletly seed

modules: ## Print module manifests
	cd $(CORE) && $(GO) run ./cmd/owletly modules

run: ## Run owletly-core (api + worker) on :8080
	cd $(CORE) && $(GO) run ./cmd/owletly-core --role=all

run-api: ## Run owletly-core HTTP only
	cd $(CORE) && $(GO) run ./cmd/owletly-core --role=api

run-worker: ## Run owletly-core workers only (relay, jobs, consumers)
	cd $(CORE) && $(GO) run ./cmd/owletly-core --role=worker

build: ## Build owletly-core and owletly binaries into services/core/bin
	cd $(CORE) && $(GO) build -o bin/ ./cmd/...

test: ## Go unit + integration tests (needs `make up`)
	cd $(CORE) && OWLETLY_TEST_DATABASE_URL=$${OWLETLY_TEST_DATABASE_URL:-$(TEST_DB)} OWLETLY_TEST_NATS_URL=$${OWLETLY_TEST_NATS_URL:-$(TEST_NATS)} \
		$(GO) test -p $(GOTEST_P) ./...

test-unit: ## Go unit tests only (integration tests skip without a DB)
	cd $(CORE) && env -u OWLETLY_TEST_DATABASE_URL -u OWLETLY_TEST_NATS_URL $(GO) test -p $(GOTEST_P) ./...

.PHONY: e2e
e2e: ## End-to-end suite against the RUNNING stack (OWLETLY_E2E_BASE_URL, default :8080; E2E_RUN=<regex> picks scenarios)
	cd $(CORE) && OWLETLY_E2E_BASE_URL=$${OWLETLY_E2E_BASE_URL:-http://localhost:8080} \
		$(GO) test -count=1 -timeout 20m -v -run '$(or $(E2E_RUN),.)' ./e2e/

vet: ## go vet
	cd $(CORE) && $(GO) vet ./...

fmt: ## gofmt -w
	cd $(CORE) && gofmt -w .

tidy: ## go mod tidy
	cd $(CORE) && $(GO) mod tidy

# --- owletly-brain (Python) ---------------------------------------------------------------
brain-venv: ## Create services/brain/.venv
	$(MAKE) -C $(BRAIN) venv

brain-run: ## Run owletly-brain on :8090
	$(MAKE) -C $(BRAIN) run

brain-test: ## ruff + pytest
	$(MAKE) -C $(BRAIN) test

brain-lint: ## ruff
	$(MAKE) -C $(BRAIN) lint

# --- web (npm workspaces) ---------------------------------------------------------------
web-install: ## npm install (all workspaces)
	$(NPM) install

web-dev-console: ## Vite dev server for apps/console (:5173)
	$(NPM) run dev:console

web-dev-ops: ## Vite dev server for apps/ops (:5174)
	$(NPM) run dev:ops

web-dev-checkout: ## Vite dev server for apps/checkout (:5175)
	$(NPM) run dev:checkout

web-build: ## Build all apps
	$(NPM) run build

web-typecheck: ## tsc --noEmit in every workspace
	$(NPM) run typecheck

web-test: ## vitest in every workspace
	$(NPM) run test

web-lint: ## eslint
	$(NPM) run lint

# --- production deploy (deploy/prod, kb/runbooks/deploy.md) -----------------------------
PROD        := deploy/prod
PROD_VERSION ?= dev

.PHONY: prod-test prod-validate-web prod-images prod-config rehearse rehearse-up rehearse-check rehearse-walk rehearse-e2e rehearse-down \
        prod-secrets prod-deploy prod-backup prod-restore-test

prod-test: ## deploy/prod tests: scripts, every config with its own tool (needs docker)
	$(PROD)/tests/run.sh

prod-validate-web: ## nginx / Caddy / Envoy reference configs of the web apps (deploy/web/validate.sh)
	deploy/web/validate.sh

prod-images: ## Build the four production images locally, one at a time (PROD_VERSION=dev)
	docker build -f services/core/Dockerfile --build-arg VERSION=$(PROD_VERSION) -t owletly-core:$(PROD_VERSION) .
	docker build --build-arg VERSION=$(PROD_VERSION) -t owletly-brain:$(PROD_VERSION) services/brain
	docker build -f $(PROD)/web.Dockerfile --build-arg VERSION=$(PROD_VERSION) -t owletly-web:$(PROD_VERSION) .
	docker build -t owletly-backup:$(PROD_VERSION) $(PROD)/backup

prod-config: ## Render the production compose file with deploy/prod/.env (server)
	$(PROD)/compose.sh config

rehearse: ## Rehearse the production stack locally (owletly.test on 127.0.0.1:18443): check, walk, e2e, tear down
	$(PROD)/rehearse.sh all

rehearse-up: ## Rehearsal: build and start (leaves it running)
	$(PROD)/rehearse.sh up

rehearse-check: ## Rehearsal: gate accounts, smoke test, backup, restore test, memory
	$(PROD)/rehearse.sh check

rehearse-walk: ## Rehearsal: the alpha walk (operator, tester, demo shop, an order end to end, feedback, mail, SMS, alert)
	$(PROD)/rehearse.sh walk

rehearse-e2e: ## Rehearsal: the E2E suite against this disposable copy (E2E_RUN=<regex>)
	$(PROD)/rehearse.sh e2e

rehearse-down: ## Rehearsal: remove containers, volumes and files
	$(PROD)/rehearse.sh down

prod-secrets: ## SERVER ONLY: create or complete deploy/prod/.env (gen-secrets.sh)
	$(PROD)/gen-secrets.sh

prod-deploy: ## SERVER ONLY: deploy a released version (PROD_VERSION=v1.2.3)
	$(PROD)/deploy.sh $(PROD_VERSION)

prod-backup: ## SERVER ONLY: one backup now
	$(PROD)/compose.sh run --rm backup backup

prod-restore-test: ## SERVER ONLY: restore the latest backup into a throwaway container and check it
	$(PROD)/compose.sh run --rm restore-test
